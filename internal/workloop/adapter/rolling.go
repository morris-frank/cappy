package adapter

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The supervisor's adapters: the ledger of lanes a refill started, the
// one-lane wave each is, the fresh binary the supervisor runs its passes and
// refills through, and the image it may re-exec onto.

// FlightFile is the ledger, one line per flight — pid, epoch seconds, branch,
// lane — under the loop's log directory beside the supervisor's pid file, so it
// still reads with cat.
type FlightFile struct{ Dir string }

func (f FlightFile) path() string { return filepath.Join(f.Dir, "running", "flights") }

// Flights reads the ledger, asking the kernel whether each pid still runs. An
// absent ledger is no flights; a line it cannot read is an error, because a
// flight dropped is a running agent a refill would start again.
func (f FlightFile) Flights(ctx context.Context) ([]domain.Flight, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(f.path())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workloop: flights: %w", err)
	}
	var flights []domain.Flight
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 4 {
			return nil, fmt.Errorf("workloop: flights: %q is not pid, time, branch and lane", scanner.Text())
		}
		pid, perr := strconv.Atoi(fields[0])
		at, terr := strconv.ParseInt(fields[1], 10, 64)
		if perr != nil || terr != nil {
			return nil, fmt.Errorf("workloop: flights: %q is not pid, time, branch and lane", scanner.Text())
		}
		flights = append(flights, domain.Flight{
			PID: pid, At: time.Unix(at, 0), Branch: fields[2], Lane: fields[3], Live: alive(pid),
		})
	}
	return flights, scanner.Err()
}

// Replace writes the ledger whole.
func (f FlightFile) Replace(_ context.Context, flights []domain.Flight) error {
	var b strings.Builder
	for _, fl := range flights {
		fmt.Fprintf(&b, "%d %d %s %s\n", fl.PID, fl.At.Unix(), fl.Branch, fl.Lane)
	}
	if err := os.MkdirAll(filepath.Dir(f.path()), 0o755); err != nil {
		return fmt.Errorf("workloop: flights: %w", err)
	}
	if err := atomicfile.Replace(f.path(), []byte(b.String()), 0o644); err != nil {
		return fmt.Errorf("workloop: flights: %w", err)
	}
	return nil
}

// LaneStarter detaches the one-lane wave a refill hands an item to: Argv, the
// binary first, with `--only <branch>` appended. It blocks on its agent, so
// the launch still writes its one run; like the supervisor, it is this
// binary's own argv and the operation itself.
type LaneStarter struct {
	Argv   []string
	Dir    string
	LogDir string
}

// Detach starts the lane in a session of its own, its output appended to the
// wave's log, and returns its pid without waiting.
func (l LaneStarter) Detach(ctx context.Context, item domain.Item) (int, error) {
	if len(l.Argv) == 0 {
		return 0, errors.New("workloop: no lane to detach")
	}
	ctx = context.WithoutCancel(ctx)
	argv := append(append([]string{}, l.Argv[1:]...), "--only", item.Branch)
	cmd := exec.CommandContext(ctx, l.Argv[0], argv...) //nolint:gosec // this binary's own argv
	cmd.Dir = l.Dir
	if err := os.MkdirAll(l.LogDir, 0o755); err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", item.Branch, err)
	}
	out, err := os.OpenFile(filepath.Join(l.LogDir, "wave.log"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", item.Branch, err)
	}
	defer func() { _ = out.Close() }()
	cmd.Stdout, cmd.Stderr = out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, fmt.Errorf("workloop: %s: %w", item.Branch, err)
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
}

// Pass runs one pass on the installed binary, which the last merge into
// cappy-worker upgraded — the door the chained steps use, and chaining nothing
// after.
func (s LoopSteps) Pass(ctx context.Context, agent string) error {
	return s.roll(ctx, "step", agent, "--project", s.Project, "--trigger", string(domain.TriggerSupervisor))
}

// Start is Pass without waiting: its end is sent once, on a channel that
// holds it until it is read.
func (s LoopSteps) Start(ctx context.Context, agent string) <-chan error {
	done := make(chan error, 1)
	go func() { done <- s.Pass(ctx, agent) }()
	return done
}

// Refill is Service.Refill in the installed binary, through the same door,
// with `--waiting <lane>` for each lane whose exit waits for integration.
func (s LoopSteps) Refill(ctx context.Context, waiting []string) error {
	args := slices.Clone(s.RefillArgs)
	for _, lane := range waiting {
		args = append(args, "--waiting", lane)
	}
	return s.roll(ctx, args...)
}

func (s LoopSteps) roll(ctx context.Context, args ...string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	cmd := s.command(ctx, append([]string{"loop"}, args...)...)
	cmd.Stdout, cmd.Stderr = s.Stdout, s.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("workloop: loop %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// Image is the binary the supervisor runs, at Self, and the digest it had
// when this process started. A digest and not a modification time, because
// the bytes are what changed or did not.
type Image struct {
	Self  string
	Built string
}

// NewImage digests self now, which is the build this process is; unread, it
// is empty, and Digests then says so rather than calling every file new.
func NewImage(self string) Image {
	built, _ := digest(self)
	return Image{Self: self, Built: built}
}

// Digests answers the build this process is and the one at its path now.
func (i Image) Digests(context.Context) (string, string, error) {
	if i.Built == "" {
		return "", "", fmt.Errorf("workloop: image: %s was not read at start", i.Self)
	}
	onDisk, err := digest(i.Self)
	if err != nil {
		return "", "", fmt.Errorf("workloop: image: %w", err)
	}
	return i.Built, onDisk, nil
}

// digest is the first twelve hex digits of path's SHA-256, what the log says.
func digest(path string) (string, error) {
	f, err := os.Open(path) //nolint:gosec // this binary's own path
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil))[:12], nil
}

// Exec replaces this process with the build at Self, same argv and
// environment, keeping the pid the wave's record names: `upgrade`'s handover,
// and not a second execve.
func (i Image) Exec() error {
	return handover.Exec{}.Exec(i.Self, os.Args)
}

// originMain is the commit origin/main names in r, the ref `cappy-worker upgrade`
// builds when nothing is staged.
func originMain(r *git.Repository) (plumbing.Hash, error) {
	ref, err := r.Reference(plumbing.NewRemoteReferenceName("origin", "main"), true)
	if err != nil {
		return plumbing.ZeroHash, fmt.Errorf("origin/main: %w", err)
	}
	return ref.Hash(), nil
}

// Build is the installed cappy-worker and the checkout its upgrades are built
// from: origin/main's tip and what moved between two tips, read through
// go-git, and `cappy-worker upgrade`, which is the operation and so not a
// shell-out exception.
type Build struct {
	Project string
	// Binary is the installed cappy-worker the upgrade replaces.
	Binary string
	// Stdout and Stderr are where the upgrade says what it installed.
	Stdout, Stderr io.Writer
}

// Tip is origin/main's commit.
func (b Build) Tip(context.Context) (string, error) {
	r, err := git.PlainOpen(b.Project)
	if err != nil {
		return "", fmt.Errorf("workloop: build: %w", err)
	}
	tip, err := originMain(r)
	if err != nil {
		return "", fmt.Errorf("workloop: build: %w", err)
	}
	return tip.String(), nil
}

// Changed is every path added, removed or modified between two commits.
func (b Build) Changed(_ context.Context, from, to string) ([]string, error) {
	r, err := git.PlainOpen(b.Project)
	if err != nil {
		return nil, fmt.Errorf("workloop: build: %w", err)
	}
	tree := func(hash string) (*object.Tree, error) {
		commit, err := r.CommitObject(plumbing.NewHash(hash))
		if err != nil {
			return nil, err
		}
		return commit.Tree()
	}
	before, err := tree(from)
	if err != nil {
		return nil, fmt.Errorf("workloop: build: %s: %w", from, err)
	}
	after, err := tree(to)
	if err != nil {
		return nil, fmt.Errorf("workloop: build: %s: %w", to, err)
	}
	changes, err := object.DiffTree(before, after)
	if err != nil {
		return nil, fmt.Errorf("workloop: build: %w", err)
	}
	paths := make([]string, 0, len(changes))
	for _, change := range changes {
		if change.To.Name != "" {
			paths = append(paths, change.To.Name)
		}
		if change.From.Name != "" && change.From.Name != change.To.Name {
			paths = append(paths, change.From.Name)
		}
	}
	return paths, nil
}

// Upgrade runs `cappy-worker upgrade` and waits for it.
func (b Build) Upgrade(ctx context.Context) error {
	cmd := exec.CommandContext(ctx, b.Binary, "upgrade") //nolint:gosec // the installed cappy-worker's own verb
	cmd.Dir = b.Project
	cmd.Stdout, cmd.Stderr = b.Stdout, b.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("workloop: upgrade: %w", err)
	}
	return nil
}

// Refilled writes the refill's decision whole, as domain.RefillFile beside the
// ledger's directory: JSON, so it still reads with cat.
func (f FlightFile) Refilled(_ context.Context, r domain.Refilled) error {
	return writeJSON(filepath.Join(f.Dir, domain.RefillFile), r)
}

// LastRefill reads it; absent is the zero record, nothing refilled.
func (f FlightFile) LastRefill(ctx context.Context) (domain.Refilled, error) {
	var r domain.Refilled
	return r, readJSON(ctx, filepath.Join(f.Dir, domain.RefillFile), &r)
}

// SlotFile is the supervisor's reading of its slots, domain.SlotsFile under
// the loop's log directory, replaced whole on every tick.
type SlotFile struct{ Dir string }

// RecordSlots writes s.
func (f SlotFile) RecordSlots(_ context.Context, s domain.Slots) error {
	return writeJSON(filepath.Join(f.Dir, domain.SlotsFile), s)
}

// Slots reads it; absent is the zero reading, which is unknown.
func (f SlotFile) Slots(ctx context.Context) (domain.Slots, error) {
	var s domain.Slots
	return s, readJSON(ctx, filepath.Join(f.Dir, domain.SlotsFile), &s)
}

func writeJSON(path string, v any) error {
	data, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("workloop: %s: %w", filepath.Base(path), err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return fmt.Errorf("workloop: %s: %w", filepath.Base(path), err)
	}
	if err := atomicfile.Replace(path, append(data, '\n'), 0o644); err != nil {
		return fmt.Errorf("workloop: %s: %w", filepath.Base(path), err)
	}
	return nil
}

func readJSON(ctx context.Context, path string, v any) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err == nil {
		err = json.Unmarshal(data, v)
	}
	if err != nil {
		return fmt.Errorf("workloop: %s: %w", filepath.Base(path), err)
	}
	return nil
}

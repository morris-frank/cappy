// Package selfupdate installs a candidate binary over a live one, atomically
// and reversibly.
//
// Three steps, kept separate because the first two can fail usefully and the
// third cannot fail at all: a candidate is vouched for and checked, installed
// over the live path, and only then does anything hand a process over to it.
// After the third step there is nothing left to reply to — execve does not
// return — which is why a surface reports what it is about to do rather than
// what it did.
//
// # Why this is three packages
//
// depguard matches by import-path prefix and by nothing else, so "the install
// half is one binary's and the handover half is another's" is a sentence no
// rule in this repository could hold while both halves sat in one package. The
// split is therefore physical, and prefix matching then covers all three from
// one deny where a root may link none of it:
//
//   - here: Service, Prepare, the digest, the check, the rename with rollback.
//     Every root that may replace itself links this and only this.
//   - selfupdate/handover: the execve, the pid file, the signal. Only a daemon
//     has a process to hand over, and syscall.Exec and syscall.Kill do not
//     exist on Windows.
//   - selfupdate/build: SourceBuilder, which shells to git and go. A binary
//     that links it can compile arbitrary source and install it as itself.
//
// The whole of it is denied to cappy-corpus: installing a binary and exec'ing
// it is the largest write there is, and a binary that can do it defeats every
// other boundary by replacing the artifact the boundary is a property of.
// cappy links this and handover and not build: it installs only a release
// whose signed manifest names its bytes (release.go), and never compiles
// itself.
//
// What holds the ordering is a test that Prepare refuses a candidate that is
// not the published bytes and asserts the checker was never reached, so it
// fails on the order and not only the outcome; a test that a failed check
// leaves the live binary untouched.
//
// # The live path is a field, not a constant
//
// It was $HOME/bin/cappy-worker, computed here. That was one binary's fact living
// in shared machinery, and it stopped being true the moment a second binary
// could install itself. Service.Live is what a root passes in;
// cmd/cappy-worker/upgrade.go still resolves $HOME/bin/cappy-worker,
// one caller away from here.
//
// Rejected: a bounded context of its own under internal/selfupdate. There is no
// business rule here and no domain to hold one — what this knows is how a
// process is replaced, which is what platform is for and what console and fence
// are already here for. A second surface offering it moves nothing.
package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// The refusals a caller distinguishes. Everything else is a filesystem error
// and reads as one.
var (
	// ErrNoCandidate says nothing is staged, or what is staged is not a
	// runnable file. It is not a failure of the upgrade: it is the normal
	// answer on a machine where nobody has built one.
	ErrNoCandidate = errors.New("selfupdate: no staged binary")
	// ErrUnusable says the candidate exists and does not run. The live
	// binary is untouched when this is returned, which is the whole reason
	// the check happens before the install rather than after it.
	ErrUnusable = errors.New("selfupdate: staged binary does not run")
	// ErrBusy says an agent run is still claimed. A handover replaces the
	// process that launched it, so the run would die with no outcome
	// recorded — one launch writes one run, and a killed daemon writes none.
	ErrBusy = errors.New("selfupdate: agent runs are still claimed")
	// ErrWrongDigest says the candidate is not the bytes the caller was
	// promised. Nothing has been run and nothing has been moved: it is the
	// one refusal that must arrive before the candidate executes.
	ErrWrongDigest = errors.New("selfupdate: staged binary is not the published one")
)

// Checker runs a candidate binary far enough to know it works on this machine.
// `--help` is enough to prove three things at once: the file executes on this
// kernel and architecture, it links, and its command tree builds — which is
// where a catalogue that no longer matches its routing panics.
type Checker interface {
	Check(ctx context.Context, path string) error
}

// Handover replaces the running process image with the binary at path. It
// returns only when the replacement failed; a successful one never comes back.
type Handover interface {
	Exec(path string, argv []string) error
}

// Busy reports how many agent runs are claimed and unfinished.
type Busy interface {
	Running(ctx context.Context) (int, error)
}

// Builder produces a candidate binary at dest and reports where it came from.
// The port is declared beside its consumer; the one implementation is
// selfupdate/build.SourceBuilder.
type Builder interface {
	Build(ctx context.Context, dest string) (source string, err error)
}

// Service installs a staged binary over the live one and, where a root has a
// process to hand over, hands it over.
type Service struct {
	// Live is the binary the entrypoint prefers, and the one Complete
	// execs. Its directory is where Staged and Previous sit, so the install
	// is a rename within one directory and therefore atomic.
	Live string
	// Check proves a candidate runs before it becomes the live binary.
	Check Checker
	// Handover performs the process replacement.
	Handover Handover
	// Busy gates the handover on nothing being in flight. Nil skips the
	// gate — a workstation has no queue to ask.
	Busy Busy
	// Build produces a candidate when none is staged. Nil means an upgrade
	// installs only what somebody put there, which is what a machine with
	// no source checkout can honestly offer.
	Build Builder
	// Digest is the full hex sha256 the candidate must hash to. Empty
	// means the caller has nothing to compare against and the bytes are
	// trusted for another reason — cappy-worker builds its own candidate from a
	// named ref, so there is no second source to disagree with.
	//
	// When it is set it is checked before Check runs, because Check runs
	// the candidate. A digest computed after the binary has executed
	// vouches for nothing.
	Digest string
}

// Staged is where a build writes a candidate: `go build -o $(cappy-worker upgrade
// --path).new ./cmd/cappy-worker`, or on the machine, straight into the agent's own
// worktree checkout.
func (s Service) Staged() string { return s.Live + ".new" }

// Previous is the binary the last install replaced, kept for a rollback that
// needs no network: move it back and restart.
func (s Service) Previous() string { return s.Live + ".prev" }

// Prepare checks the staged candidate and installs it at Live, keeping what it
// replaced at Previous. With nothing staged and a Builder configured it builds
// one first, from a named ref rather than from a working tree.
//
// It returns the installed binary's short content digest, and where it came
// from when this binary built it — a locally built cappy-worker carries no version
// stamp, and the bytes are the only honest identity it has.
//
// Nothing is moved until the digest and the check both pass, so a candidate
// that is not the published bytes, or that does not run, leaves a working
// binary exactly as it was.
func (s Service) Prepare(ctx context.Context) (string, error) {
	if s.Live == "" {
		return "", errors.New("selfupdate: no live binary path")
	}
	// Before the build rather than after it: a refusal that arrives a
	// minute late has spent a minute of somebody's machine to say no.
	if err := s.refuseIfBusy(ctx); err != nil {
		return "", err
	}
	staged := s.Staged()
	source, err := s.buildIfAbsent(ctx, staged)
	if err != nil {
		return "", err
	}
	if err := requireCandidate(staged); err != nil {
		return "", err
	}
	short, err := s.vouchFor(ctx, staged)
	if err != nil {
		return "", err
	}
	if err := s.install(staged); err != nil {
		return "", err
	}
	if source != "" {
		return short + " (" + source + ")", nil
	}
	return short, nil
}

// refuseIfBusy returns ErrBusy while an agent run is claimed. A nil Busy has
// no queue to ask and never refuses.
func (s Service) refuseIfBusy(ctx context.Context) error {
	if s.Busy == nil {
		return nil
	}
	running, err := s.Busy.Running(ctx)
	if err != nil {
		return err
	}
	if running > 0 {
		return fmt.Errorf("%w (%d)", ErrBusy, running)
	}
	return nil
}

// buildIfAbsent builds a candidate at staged when nothing is there and a
// Builder is configured, and reports where it came from; otherwise it reports
// no source and leaves staged alone.
func (s Service) buildIfAbsent(ctx context.Context, staged string) (string, error) {
	if _, err := os.Stat(staged); !errors.Is(err, fs.ErrNotExist) || s.Build == nil {
		return "", nil
	}
	// A candidate somebody staged deliberately outranks one cappy-worker
	// would build for itself, which is why this only runs when there
	// is nothing there: staging is how you say "this one, not main".
	return s.Build.Build(ctx, staged)
}

// requireCandidate returns ErrNoCandidate unless staged is an executable file.
func requireCandidate(staged string) error {
	info, err := os.Stat(staged)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return fmt.Errorf("%w at %s", ErrNoCandidate, staged)
	case err != nil:
		return err
	case info.IsDir(), !executable(info):
		return fmt.Errorf("%w: %s is not an executable file", ErrNoCandidate, staged)
	}
	return nil
}

// vouchFor compares the candidate's digest with Digest, then runs Check, and
// returns the short digest.
//
// The digest first, and Check second. This used to be the other way round
// with nothing comparing the digest to anything: Prepare hashed the
// candidate, returned the hash for a human to read, and the only gate on the
// bytes was Check — which runs them. Verifying after execution is not
// verification.
func (s Service) vouchFor(ctx context.Context, staged string) (string, error) {
	digest, err := digestOf(staged)
	if err != nil {
		return "", err
	}
	if s.Digest != "" && !strings.EqualFold(digest, s.Digest) {
		return "", fmt.Errorf("%w: %s hashes to %s, not %s", ErrWrongDigest, staged, digest, s.Digest)
	}
	if err := s.Check.Check(ctx, staged); err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnusable, err)
	}
	return digest[:12], nil
}

// install renames staged over Live, keeping what it replaced at Previous and
// moving that back if the second rename fails.
func (s Service) install(staged string) error {
	if err := os.MkdirAll(filepath.Dir(s.Live), 0o755); err != nil {
		return err
	}
	replaced := false
	if _, err := os.Stat(s.Live); err == nil {
		if err := os.Rename(s.Live, s.Previous()); err != nil {
			return err
		}
		replaced = true
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.Rename(staged, s.Live); err != nil {
		if replaced {
			// The window is a rename within one directory, so this is
			// close to unreachable — but leaving no live binary at all
			// would turn a failed upgrade into a machine that boots
			// into nothing, and that is worth four lines.
			_ = os.Rename(s.Previous(), s.Live)
		}
		return err
	}
	return nil
}

// Complete replaces this process with the installed binary, running it under
// argv. It returns only on failure.
func (s Service) Complete(argv []string) error {
	if s.Handover == nil {
		return errors.New("selfupdate: no handover configured")
	}
	return s.Handover.Exec(s.Live, argv)
}

// executable reports whether a candidate could be run.
//
// The permission bits, except on Windows, which has none: os.Stat there reports
// 0666 for a writable file and 0444 for a read-only one whatever the file
// contains, so `Perm()&0o111` is zero for every regular file on the platform
// and this check would refuse every candidate. Windows decides executability by
// extension at CreateProcess time, which is not a property of the file this can
// read — so the check there is that it is a file, and Check is what finds out
// whether it runs.
//
// Nothing found this on the machines that had it: cappy-worker is the only caller,
// and it does not build for Windows — selfupdate/handover uses syscall.Exec
// and syscall.Kill, which the platform does not have. It was reachable for
// three days, from a retired binary's `update` on the one artifact installed on machines
// nobody here controls, and that binary is gone — and CI's windows job went
// with it, so nothing tests this now. The branch stays anyway: it is
// three correct lines, and deleting the fix would restore the defect for
// whoever needs Windows next.
func executable(info fs.FileInfo) bool {
	if runtime.GOOS == "windows" {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

// digestOf is the full hex sha256. Prepare compares the whole of it and
// reports the first twelve characters: a truncated digest is fine to read out
// over a call and is not something to compare against a published one.
func digestOf(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = file.Close() }()

	sum := sha256.New()
	if _, err := io.Copy(sum, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

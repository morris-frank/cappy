package selfupdate_test

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/selfupdate"
)

type checker struct {
	err     error
	checked string
}

func (c *checker) Check(_ context.Context, path string) error {
	c.checked = path
	return c.err
}

type handover struct {
	path string
	argv []string
}

func (h *handover) Exec(path string, argv []string) error {
	h.path, h.argv = path, argv
	return nil
}

type busy int

func (b busy) Running(context.Context) (int, error) { return int(b), nil }

func service(t *testing.T, check *checker) selfupdate.Service {
	t.Helper()
	return selfupdate.Service{
		Live:     filepath.Join(t.TempDir(), "bin", "cappy-worker"),
		Check:    check,
		Handover: &handover{},
	}
}

func stage(t *testing.T, svc selfupdate.Service, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(svc.Staged()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Staged(), []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func write(t *testing.T, path, content string) {
	if t != nil {
		t.Helper()
	}
	err := os.MkdirAll(filepath.Dir(path), 0o755)
	if err == nil {
		err = os.WriteFile(path, []byte(content), 0o755)
	}
	if err != nil && t != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func TestPrepareInstallsTheCandidateAndKeepsWhatItReplaced(t *testing.T) {
	svc := service(t, &checker{})
	write(t, svc.Live, "old")
	stage(t, svc, "new")

	digest, err := svc.Prepare(context.Background())
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if digest == "" {
		t.Error("Prepare returned no digest; the bytes are the only identity a local build has")
	}
	if got := read(t, svc.Live); got != "new" {
		t.Errorf("live binary = %q, want %q", got, "new")
	}
	if got := read(t, svc.Previous()); got != "old" {
		t.Errorf("previous binary = %q, want %q — a rollback needs the binary it replaced", got, "old")
	}
	if _, err := os.Stat(svc.Staged()); !errors.Is(err, os.ErrNotExist) {
		t.Error("the candidate is still staged; a second Prepare would install it again")
	}
}

func TestPrepareInstallsWhereNothingIsLiveYet(t *testing.T) {
	svc := service(t, &checker{})
	stage(t, svc, "first")

	if _, err := svc.Prepare(context.Background()); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got := read(t, svc.Live); got != "first" {
		t.Errorf("live binary = %q, want %q", got, "first")
	}
	if _, err := os.Stat(svc.Previous()); !errors.Is(err, os.ErrNotExist) {
		t.Error("a first install invented a previous binary to roll back to")
	}
}

func TestPrepareWithNothingStagedIsNotAFailedUpgrade(t *testing.T) {
	svc := service(t, &checker{})
	write(t, svc.Live, "old")

	_, err := svc.Prepare(context.Background())
	if !errors.Is(err, selfupdate.ErrNoCandidate) {
		t.Fatalf("Prepare error = %v, want ErrNoCandidate", err)
	}
	if got := read(t, svc.Live); got != "old" {
		t.Errorf("live binary = %q, want it untouched", got)
	}
}

// A file with no executable bit, and the answer is the platform's rather than
// this package's.
//
// Everywhere but Windows the bit is real and a candidate without it is refused
// before anything runs it. Windows has no such bit — os.Stat reports 0666 for
// every writable regular file whatever it contains — so a check on the
// permission bits there refuses every candidate that could ever be staged, and
// a retired binary's `update` would be a command that never installs anything on the one
// platform cappy ships to machines nobody here controls. So the gate defers to
// Check, and the assertion below is that it reached it.
//
// Both halves are asserted from one test rather than two build-tagged ones,
// because what is worth writing down is that the two readings are deliberate
// and are of the same line.
func TestWhetherACandidateWithNoExecutableBitIsACandidate(t *testing.T) {
	check := &checker{}
	svc := service(t, check)
	if err := os.MkdirAll(filepath.Dir(svc.Staged()), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(svc.Staged(), []byte("not a binary"), 0o644); err != nil {
		t.Fatal(err)
	}

	_, err := svc.Prepare(context.Background())
	if runtime.GOOS == "windows" {
		if err != nil {
			t.Fatalf("Prepare error = %v, want the file gate to defer to Check on Windows", err)
		}
		if check.checked != svc.Staged() {
			t.Errorf("Check was not reached, so no candidate can ever be installed on this platform")
		}
		return
	}
	if !errors.Is(err, selfupdate.ErrNoCandidate) {
		t.Fatalf("Prepare error = %v, want ErrNoCandidate", err)
	}
	if check.checked != "" {
		t.Errorf("Check ran %s, and a file with no executable bit must be refused before anything runs it", check.checked)
	}
}

// The one that matters: a candidate that does not run must leave a working
// daemon exactly as it was, because the alternative is a machine that boots
// into a binary nothing can start and an operator reaching for a rollback over
// a connection to a host that is rebooting.
func TestPrepareLeavesTheLiveBinaryAloneWhenTheCandidateDoesNotRun(t *testing.T) {
	check := &checker{err: errors.New("exit status 2")}
	svc := service(t, check)
	write(t, svc.Live, "old")
	stage(t, svc, "broken")

	_, err := svc.Prepare(context.Background())
	if !errors.Is(err, selfupdate.ErrUnusable) {
		t.Fatalf("Prepare error = %v, want ErrUnusable", err)
	}
	if check.checked != svc.Staged() {
		t.Errorf("checked %q, want the staged candidate %q", check.checked, svc.Staged())
	}
	if got := read(t, svc.Live); got != "old" {
		t.Errorf("live binary = %q, want %q — a failed check must not install", got, "old")
	}
	if got := read(t, svc.Staged()); got != "broken" {
		t.Errorf("staged binary = %q, want it left where it was for inspection", got)
	}
}

func TestPrepareRefusesWhileAgentRunsAreClaimed(t *testing.T) {
	svc := service(t, &checker{})
	svc.Busy = busy(2)
	write(t, svc.Live, "old")
	stage(t, svc, "new")

	_, err := svc.Prepare(context.Background())
	if !errors.Is(err, selfupdate.ErrBusy) {
		t.Fatalf("Prepare error = %v, want ErrBusy", err)
	}
	if got := read(t, svc.Live); got != "old" {
		t.Errorf("live binary = %q, want it untouched", got)
	}
}

func TestCompleteHandsOverToTheInstalledBinary(t *testing.T) {
	exec := &handover{}
	svc := service(t, &checker{})
	svc.Handover = exec

	argv := []string{"cappy-worker", "serve", "telegram"}
	if err := svc.Complete(argv); err != nil {
		t.Fatalf("Complete: %v", err)
	}
	if exec.path != svc.Live {
		t.Errorf("handed over to %q, want the live path %q", exec.path, svc.Live)
	}
	if len(exec.argv) != len(argv) || exec.argv[2] != "telegram" {
		t.Errorf("handed over as %v, want the argv it was already running %v", exec.argv, argv)
	}
}

type builder struct {
	source string
	err    error
	calls  int
}

func (b *builder) Build(_ context.Context, dest string) (string, error) {
	b.calls++
	if b.err != nil {
		return "", b.err
	}
	write(nil, dest, "built") //nolint:staticcheck // write only uses t for Fatal, which this path does not reach
	return b.source, nil
}

func TestPrepareBuildsWhenNothingIsStagedAndSaysWhereItCameFrom(t *testing.T) {
	svc := service(t, &checker{})
	svc.Build = &builder{source: "origin/main 82f99bf"}
	write(t, svc.Live, "old")

	label, err := svc.Prepare(context.Background())
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if !strings.Contains(label, "origin/main 82f99bf") {
		t.Errorf("label = %q, want the ref and commit it was built from", label)
	}
	if got := read(t, svc.Live); got != "built" {
		t.Errorf("live binary = %q, want the built candidate", got)
	}
}

// Staging is how an operator says "this one, not main": a candidate somebody
// put there deliberately must not be silently replaced by a build.
func TestPrepareDoesNotBuildOverACandidateSomebodyStaged(t *testing.T) {
	svc := service(t, &checker{})
	build := &builder{source: "origin/main 82f99bf"}
	svc.Build = build
	stage(t, svc, "staged by hand")

	if _, err := svc.Prepare(context.Background()); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if build.calls != 0 {
		t.Errorf("builder ran %d times, want 0", build.calls)
	}
	if got := read(t, svc.Live); got != "staged by hand" {
		t.Errorf("live binary = %q, want the hand-staged candidate", got)
	}
}

// The gate comes first, so a refusal does not cost a minute of somebody's
// machine before it says no.
func TestPrepareRefusesBusyWithoutBuilding(t *testing.T) {
	svc := service(t, &checker{})
	build := &builder{}
	svc.Build, svc.Busy = build, busy(1)

	if _, err := svc.Prepare(context.Background()); !errors.Is(err, selfupdate.ErrBusy) {
		t.Fatalf("Prepare error = %v, want ErrBusy", err)
	}
	if build.calls != 0 {
		t.Errorf("builder ran %d times before the busy gate, want 0", build.calls)
	}
}

// The two halves of the digest gate, and the second is the one that matters:
// a wrong candidate must be refused *before* anything runs it. Prepare used to
// compute a digest, return it for a human to read, and gate the bytes on
// Check — which executes them. This asserts the order, not just the outcome,
// by looking at whether the checker was reached at all.
func TestPrepareRefusesACandidateThatIsNotThePublishedBytes(t *testing.T) {
	check := &checker{}
	svc := service(t, check)
	svc.Digest = "00" + strings.Repeat("11", 31)
	stage(t, svc, "somebody else's binary")

	_, err := svc.Prepare(context.Background())
	if !errors.Is(err, selfupdate.ErrWrongDigest) {
		t.Fatalf("Prepare = %v, want ErrWrongDigest", err)
	}
	if check.checked != "" {
		t.Fatalf("the candidate was run at %s before its digest was compared", check.checked)
	}
	if _, err := os.Stat(svc.Live); !errors.Is(err, os.ErrNotExist) {
		t.Error("a refused candidate was installed anyway")
	}
	if _, err := os.Stat(svc.Staged()); err != nil {
		t.Error("the refused candidate was consumed rather than left where it was")
	}
}

func TestPrepareInstallsACandidateWhoseDigestMatches(t *testing.T) {
	svc := service(t, &checker{})
	stage(t, svc, "the published binary")
	// sha256 of the staged bytes, computed the way anything publishing a
	// digest would: over the file, not over the name of the file.
	svc.Digest = sha256Hex(t, svc.Staged())

	digest, err := svc.Prepare(context.Background())
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if len(digest) != 12 || !strings.HasPrefix(svc.Digest, digest) {
		t.Errorf("Prepare reported %q, want the first twelve characters of %s", digest, svc.Digest)
	}
	if got := read(t, svc.Live); got != "the published binary" {
		t.Errorf("live binary = %q", got)
	}
}

// An empty Digest is a caller with nothing to compare against — cappy-worker,
// which builds its own candidate from a named ref — and must stay installable.
func TestPrepareStillInstallsWhenNoDigestWasPromised(t *testing.T) {
	svc := service(t, &checker{})
	stage(t, svc, "locally built")

	if _, err := svc.Prepare(context.Background()); err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if got := read(t, svc.Live); got != "locally built" {
		t.Errorf("live binary = %q", got)
	}
}

func sha256Hex(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path) //nolint:gosec // a path this test just wrote
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(content)
	return hex.EncodeToString(sum[:])
}

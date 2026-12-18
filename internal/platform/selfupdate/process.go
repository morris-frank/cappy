package selfupdate

import (
	"context"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// checkTimeout bounds the candidate's smoke test. `--help` is a print and an
// exit; a candidate that has not answered in this long is one that hangs, and a
// hanging binary is exactly as unusable as one that crashes.
const checkTimeout = 20 * time.Second

// CommandChecker runs the candidate as a subprocess.
//
// It runs a file this process did not write, so nothing may reach it until the
// bytes have been vouched for: Prepare hashes the candidate and compares it to
// Service.Digest *before* calling this. Getting that order wrong is the whole
// of the failure it guards — a checker that runs an unverified binary has
// already lost whatever the digest was going to prove.
//
// Running the candidate is not a shell-out exception: a process that is the
// operation has nothing in-process that could stand in for it.
type CommandChecker struct{}

// Check runs `<path> --help` and reports what it printed when it fails, which
// is the difference between "exit status 1" and knowing what broke.
func (CommandChecker) Check(ctx context.Context, path string) error {
	ctx, cancel := context.WithTimeout(ctx, checkTimeout)
	defer cancel()

	out, err := exec.CommandContext(ctx, path, "--help").CombinedOutput()
	if err == nil {
		return nil
	}
	if trimmed := strings.TrimSpace(string(out)); trimmed != "" {
		return fmt.Errorf("%w: %s", err, lastLine(trimmed))
	}
	return err
}

func lastLine(s string) string {
	lines := strings.Split(s, "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

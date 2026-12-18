// Package handover is the half of a self-update that replaces a running
// process: the execve, the pid file a daemon writes so another invocation can
// reach it, and the signal that asks it to replace itself.
//
// It is a subpackage rather than a sibling because depguard matches by
// import-path prefix and by nothing else, so denying internal/platform/selfupdate
// still denies this with no second entry — while a root that may install a
// binary and may not hand a process over can name the child.
//
// Two reasons it is that root's alone, and only one of them is a policy:
//
//   - Only a daemon has a process worth handing over. A binary spawned per
//     invocation installs and exits; there is nothing to exec into.
//   - syscall.Exec and syscall.Kill do not exist on Windows. Keeping them here
//     is what lets the parent package — and therefore a binary that links only
//     the install half — cross-compile for windows/amd64 at all.
package handover

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

// Exec replaces the process image in place: same pid, same open volume, no
// supervisor involved and nothing for a container host to notice.
type Exec struct{}

// Exec never returns on success.
func (Exec) Exec(path string, argv []string) error {
	if len(argv) == 0 {
		return errors.New("selfupdate: no argv to hand over with")
	}
	return syscall.Exec(path, argv, os.Environ())
}

// WritePID records this process's id so another invocation can reach it, and
// returns the func that removes it again. A daemon is the only process worth
// signalling and the only one that writes this.
func WritePID(path string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644); err != nil {
		return nil, err
	}
	return func() { _ = os.Remove(path) }, nil
}

// ErrNoDaemon says nothing is listening for a handover: no pid file, or a pid
// file naming a process that has gone. It is not an error in the upgrade —
// the binary is installed either way, and the next start will run it.
var ErrNoDaemon = errors.New("selfupdate: no running daemon to hand over")

// Signal asks the daemon named by the pid file to replace itself. The signal
// is SIGHUP because it is the one a long-lived process conventionally reads as
// "re-read yourself", and because SIGTERM already means the opposite here:
// stop, and let the supervisor decide.
func Signal(pidFile string) (int, error) {
	pid, err := PID(pidFile)
	if err != nil {
		return 0, err
	}
	if err := syscall.Kill(pid, syscall.SIGHUP); err != nil {
		return 0, err
	}
	return pid, nil
}

// PID is the live process the pid file names, or ErrNoDaemon.
func PID(pidFile string) (int, error) {
	raw, err := os.ReadFile(pidFile)
	if err != nil {
		return 0, fmt.Errorf("%w: %w", ErrNoDaemon, err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil || pid <= 0 {
		return 0, fmt.Errorf("%w: %s holds %q", ErrNoDaemon, pidFile, strings.TrimSpace(string(raw)))
	}
	// Signal 0 asks the kernel whether the process exists without touching
	// it: a pid file outliving its daemon is ordinary — a SIGKILLed process
	// removes nothing — and reporting a handover to a dead pid would be a
	// lie the operator only discovers later.
	if err := syscall.Kill(pid, 0); err != nil {
		return 0, fmt.Errorf("%w: pid %d is gone", ErrNoDaemon, pid)
	}
	return pid, nil
}

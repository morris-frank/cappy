package agentsession_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/adapter/agentsession"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// codexLockFile creates the writer lock codex keeps for a thread, unlocked.
func codexLockFile(t *testing.T, codexHome, id string) string {
	t.Helper()
	dir := filepath.Join(codexHome, "thread-writer-locks")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(dir, id+".lock")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	return path
}

func codexLive(t *testing.T, home, repo string) domain.Liveness {
	t.Helper()
	return only(t, sessions(t, home, repo)[repo]).Live
}

// A lock the writer holds is a running session: the test process holds a
// real flock on it, as codex does for the life of the session.
func TestSessions_ACodexSessionWhoseWriterLockIsHeldIsRunning(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	codexSession(t, home, repo, "01a0d884", time.Minute)

	lock, err := os.Open(codexLockFile(t, filepath.Join(home, ".codex"), "01a0d884"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("Flock: %v", err)
	}

	if got := codexLive(t, home, repo); got != domain.LivenessRunning {
		t.Errorf("Live = %v, want running while the writer lock is held", got.Label())
	}
}

// A lock file nobody holds is what a crashed writer leaves behind, and it is
// ended exactly as a removed one is.
func TestSessions_ACodexSessionWhoseWriterLockIsFreeOrAbsentIsEnded(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	codexSession(t, home, repo, "stale", time.Minute)
	codexLockFile(t, filepath.Join(home, ".codex"), "stale")

	if got := codexLive(t, home, repo); got != domain.LivenessDead {
		t.Errorf("stale lock: Live = %v, want ended", got.Label())
	}

	if err := os.Remove(filepath.Join(home, ".codex", "thread-writer-locks", "stale.lock")); err != nil {
		t.Fatalf("Remove: %v", err)
	}
	if got := codexLive(t, home, repo); got != domain.LivenessDead {
		t.Errorf("absent lock: Live = %v, want ended", got.Label())
	}
}

// A lock directory that could not be read measured nothing.
func TestSessions_ACodexSessionWhoseLockDirectoryCannotBeReadIsUnknown(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads a directory whatever its mode")
	}
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	codexSession(t, home, repo, "hidden", time.Minute)
	codexLockFile(t, filepath.Join(home, ".codex"), "hidden")

	dir := filepath.Join(home, ".codex", "thread-writer-locks")
	if err := os.Chmod(dir, 0); err != nil {
		t.Fatalf("Chmod: %v", err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })

	if got := codexLive(t, home, repo); got != domain.LivenessUnknown {
		t.Errorf("Live = %v, want unknown for an unreadable lock directory", got.Label())
	}
}

// CODEX_HOME moves the locks with the transcripts.
func TestSessions_ACodexHomeIsWhereTheWriterLocksAreRead(t *testing.T) {
	home, codexHome := t.TempDir(), t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	sessionsDir := filepath.Join(codexHome, "sessions", "2026", "09", "25")
	if err := os.MkdirAll(sessionsDir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	body := `{"type":"session_meta","payload":{"id":"moved","cwd":"` + repo + `"}}` + "\n"
	if err := os.WriteFile(filepath.Join(sessionsDir, "rollout-2026-09-25T00-00-00-moved.jsonl"), []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	lock, err := os.Open(codexLockFile(t, codexHome, "moved"))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer func() { _ = lock.Close() }()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("Flock: %v", err)
	}

	got, err := agentsession.New(home, agentsession.WithCodexHome(codexHome)).Sessions(t.Context(), []string{repo})
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	if live := only(t, got[repo]).Live; live != domain.LivenessRunning {
		t.Errorf("Live = %v, want running from CODEX_HOME's lock", live.Label())
	}
}

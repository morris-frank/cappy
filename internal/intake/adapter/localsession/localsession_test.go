package localsession_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/localsession"
)

const (
	claudeID = "65fa8c5d-da20-4175-82f0-898cd615a22d"
	codexID  = "01a0d8f2-f170-7611-b4be-89f4d54cd500"
)

func copyFixture(t *testing.T, fixture, to string) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "agentsession", fixture, "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	write(t, to, string(raw))
}

func write(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

// deadPID is a process that has exited and been reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "true")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.Process.Pid
}

func registry(t *testing.T, profile, id string, pid int) {
	write(t, filepath.Join(profile, "sessions", fmt.Sprintf("%d.json", pid)), fmt.Sprintf(`{"pid":%d,"sessionId":%q,"status":"idle"}`, pid, id))
}

func TestLivenessReadsEachHarnessesOwnRecords(t *testing.T) {
	profile, unregistered, home := t.TempDir(), t.TempDir(), t.TempDir()
	for _, id := range []string{claudeID, "running", "exited"} {
		copyFixture(t, "claude-code", filepath.Join(profile, "projects", "-Users-operator-code", id+".jsonl"))
	}
	registry(t, profile, "running", os.Getpid())
	registry(t, profile, "exited", deadPID(t))
	copyFixture(t, "claude-code", filepath.Join(unregistered, "projects", "p", claudeID+".jsonl"))
	for _, id := range []string{codexID, "01a0d8f2-0000-7000-8000-000000000001", "01a0d8f2-0000-7000-8000-000000000002"} {
		copyFixture(t, "codex-newest", filepath.Join(home, "sessions", "2026", "09", "25", "rollout-2026-09-25T14-23-15-"+id+".jsonl"))
	}
	locks := filepath.Join(home, "thread-writer-locks")
	write(t, filepath.Join(locks, "01a0d8f2-0000-7000-8000-000000000002.lock"), "")
	write(t, filepath.Join(locks, "01a0d8f2-0000-7000-8000-000000000001.lock"), "")
	held, err := os.Open(filepath.Join(locks, "01a0d8f2-0000-7000-8000-000000000001.lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := syscall.Flock(int(held.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatal(err)
	}

	files, err := localsession.Find([]string{profile, unregistered}, []string{home})
	if err != nil {
		t.Fatal(err)
	}
	live := localsession.NewProbe()
	got := map[string]string{}
	for _, f := range files {
		verdict := live.Liveness(f)
		key := filepath.Base(f.ProfileDir) + "/" + f.ID
		switch {
		case verdict.Ended:
			got[key] = "ended"
		case verdict.Reason == "":
			t.Errorf("%s: not ended, and no reason", key)
		default:
			got[key] = strings.SplitN(verdict.Reason, ":", 2)[0]
		}
	}
	want := map[string]string{
		filepath.Base(profile) + "/" + claudeID:                       "ended",
		filepath.Base(profile) + "/running":                           "running",
		filepath.Base(profile) + "/exited":                            "ended",
		filepath.Base(unregistered) + "/" + claudeID:                  "unmeasured",
		filepath.Base(home) + "/" + codexID:                           "ended",
		filepath.Base(home) + "/01a0d8f2-0000-7000-8000-000000000001": "running",
		filepath.Base(home) + "/01a0d8f2-0000-7000-8000-000000000002": "ended",
	}
	if len(got) != len(want) {
		t.Errorf("measured %v, want %v", got, want)
	}
	for key, verdict := range want {
		if got[key] != verdict {
			t.Errorf("%s = %q, want %q", key, got[key], verdict)
		}
	}
}

func TestLivenessOfACodexHomeWritingNoLocksIsUnmeasured(t *testing.T) {
	home := t.TempDir()
	copyFixture(t, "codex-newest", filepath.Join(home, "sessions", "2026", "09", "25", "rollout-2026-09-25T14-23-15-"+codexID+".jsonl"))
	files, err := localsession.Find(nil, []string{home})
	if err != nil || len(files) != 1 {
		t.Fatalf("Find = %v, %v", files, err)
	}
	if verdict := localsession.NewProbe().Liveness(files[0]); verdict.Ended || !strings.HasPrefix(verdict.Reason, "unmeasured") {
		t.Errorf("Liveness = %+v, want unmeasured", verdict)
	}
}

// Read answers the bytes as written to their last whole line, a running
// harness's half-written one left for the next read.
func TestReadSessionReturnsTheWholeLinesAsWrittenAndSaysWhatIsNotASession(t *testing.T) {
	profile := t.TempDir()
	path := filepath.Join(profile, "projects", "p", claudeID+".jsonl")
	copyFixture(t, "claude-code", path)
	want, _ := os.ReadFile(path)
	write(t, path, string(want)+`{"type":"user","mess`)
	write(t, filepath.Join(profile, "projects", "p", "bookkeeping.jsonl"), `{"type":"summary","summary":"x"}`+"\n")
	files, err := localsession.Find([]string{profile}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range files {
		sent, err := localsession.Read(context.Background(), f)
		if f.Path != path {
			if !errors.Is(err, localsession.ErrNotASession) {
				t.Errorf("%s: err = %v, want ErrNotASession", f.Path, err)
			}
			continue
		}
		if err != nil || string(sent.Raw) != string(want) || sent.Sidecar.SessionId != claudeID || sent.Sidecar.Capture.LocalFile.ProfileDir != profile {
			t.Errorf("Read = %d bytes, %+v, %v", len(sent.Raw), sent.Sidecar, err)
		}
	}
}

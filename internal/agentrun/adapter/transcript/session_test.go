package transcript_test

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter/transcript"
	"github.com/morris-frank/cappy/internal/platform/claudeproj"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// writeSession puts a transcript where Claude Code would, for a session that
// ran in workDir and last wrote at at.
func writeSession(t *testing.T, root, workDir, name string, at time.Time, lines ...string) string {
	t.Helper()
	dir := filepath.Join(root, "projects", claudeproj.Dir(workDir))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+".jsonl")
	body := ""
	for _, line := range lines {
		body += line + "\n"
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, at, at); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLocateFindsTheSessionThatRanInTheLaunchsDirectoryAndWindow(t *testing.T) {
	root := t.TempDir()
	work := "/code/mario/.worktrees/lane-b"
	started := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)

	want := writeSession(t, root, work, "in-window", started.Add(20*time.Minute))
	writeSession(t, root, work, "long-before", started.Add(-6*time.Hour))
	writeSession(t, root, "/code/other", "elsewhere", started.Add(20*time.Minute))

	got, ok := transcript.New(root).Locate(agentlog.Identity{}, work, started, started.Add(30*time.Minute))
	if !ok {
		t.Fatal("Locate found nothing")
	}
	if got != want {
		t.Errorf("Locate = %q, want %q", got, want)
	}
}

// A launch whose transcript the vendor has pruned, or whose directory is gone,
// has none — which must read as "no transcript" and never as a failure.
func TestALaunchWithNoTranscriptIsReportedAsHavingNoneRatherThanFailing(t *testing.T) {
	root := t.TempDir()
	started := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	if path, ok := transcript.New(root).Locate(agentlog.Identity{}, "/code/gone", started, started.Add(time.Minute)); ok {
		t.Errorf("Locate = %q, want nothing", path)
	}
}

func TestTheNewestCandidateInTheWindowWins(t *testing.T) {
	root := t.TempDir()
	work := "/code/mario"
	started := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)

	writeSession(t, root, work, "earlier", started.Add(time.Minute))
	want := writeSession(t, root, work, "later", started.Add(9*time.Minute))

	got, ok := transcript.New(root).Locate(agentlog.Identity{}, work, started, started.Add(10*time.Minute))
	if !ok || got != want {
		t.Errorf("Locate = %q, %v; want %q", got, ok, want)
	}
}

// Two agents in one directory inside one window are two candidates to the
// inference, and the newest would win. A run that recorded its session is not
// asked to infer: the older one is its transcript, and that is the answer.
func TestARunsSessionLocatesItsTranscriptExactlyWhereTheWindowWouldGuess(t *testing.T) {
	root := t.TempDir()
	work := "/code/mario"
	started := time.Date(2026, 10, 4, 10, 42, 0, 0, time.UTC)

	want := writeSession(t, root, work, "2b88b8fa-700e-43b0-846d-9be4e2afefd5", started.Add(5*time.Minute))
	writeSession(t, root, work, "d6d4da75-832d-436a-9ebc-19f9b5fa2489", started.Add(9*time.Minute))

	session := agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "2b88b8fa-700e-43b0-846d-9be4e2afefd5"}
	got, ok := transcript.New(root).Locate(session, work, started, started.Add(10*time.Minute))
	if !ok || got != want {
		t.Errorf("Locate = %q, %v; want %q", got, ok, want)
	}
	if got, _ := transcript.New(root).Locate(agentlog.Identity{}, work, started, started.Add(10*time.Minute)); got == want {
		t.Error("the inference picked the older session; this test no longer separates the two joins")
	}
}

// A recorded session whose transcript is gone has none, and the window is not
// asked for a stand-in: whatever it found would be another session's. Nor is a
// Codex session's transcript a Claude Code file.
func TestARecordedSessionWithNoTranscriptIsNotGuessedAt(t *testing.T) {
	root := t.TempDir()
	work := "/code/mario"
	started := time.Date(2026, 10, 4, 10, 42, 0, 0, time.UTC)
	writeSession(t, root, work, "someone-else", started.Add(5*time.Minute))

	for _, session := range []agentlog.Identity{
		{Harness: agentlog.HarnessClaudeCode, SessionID: "pruned"},
		{Harness: agentlog.HarnessCodex, SessionID: "someone-else"},
	} {
		if path, ok := transcript.New(root).Locate(session, work, started, started.Add(10*time.Minute)); ok {
			t.Errorf("Locate(%+v) = %q, want nothing", session, path)
		}
	}
}

func TestTailKeepsTheEndOfTheSessionAndNamesAToolWithoutItsArguments(t *testing.T) {
	root := t.TempDir()
	work := "/code/mario"
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)

	path := writeSession(t, root, work, "session", at,
		`{"type":"user","message":{"role":"user","content":"first"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"second"}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","name":"Edit","input":{"file":"/secret/path.go"}}]}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"last"}]}}`,
	)

	turns, err := transcript.Tail(path, 3)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 3 {
		t.Fatalf("got %d turns, want the last 3", len(turns))
	}
	if turns[0].Brief() != "second" {
		t.Errorf("first kept turn = %q, want the second line; the tail dropped the wrong end", turns[0].Brief())
	}
	if turns[1].Brief() != "› Edit" {
		t.Errorf("tool turn = %q, want the tool's name alone", turns[1].Brief())
	}
	if turns[2].Role != "assistant" || turns[2].Brief() != "last" {
		t.Errorf("last turn = %+v", turns[2])
	}
}

func TestAHalfWrittenLineIsSkippedAndTheRestIsStillRead(t *testing.T) {
	root := t.TempDir()
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	path := writeSession(t, root, "/code/mario", "session", at,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"text","text":"whole"}]}}`,
		`{"type":"assistant","message":{"role":"assist`,
	)

	turns, err := transcript.Tail(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 1 || turns[0].Brief() != "whole" {
		t.Errorf("turns = %+v, want the one whole line", turns)
	}
}

// A session cappy chose the id of is its file under the directory it ran in,
// in whichever profile ran it, and an id that would leave that directory
// names nothing.
func TestNamedFindsTheSessionsOwnFileUnderAnyProfile(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	work := "/code/mario"
	want := writeSession(t, second, work, "0199-session", time.Now())

	reader := transcript.New(first, second)
	if got, ok := reader.Named(work, "0199-session"); !ok || got != want {
		t.Errorf("Named = %q, %v; want %q", got, ok, want)
	}
	for _, id := range []string{"", "missing", "../0199-session", ".."} {
		if got, ok := reader.Named(work, id); ok {
			t.Errorf("Named(%q) = %q, want nothing", id, got)
		}
	}
}

// A turn carries the time its record was written, and a result the vendor
// marked an error is named after the call it answers; a successful one is
// not drawn at all.
func TestTailStampsATurnAndNamesAFailedCall(t *testing.T) {
	at := time.Date(2026, 9, 22, 10, 0, 0, 0, time.UTC)
	path := writeSession(t, t.TempDir(), "/code/mario", "session", at,
		`{"type":"user","timestamp":"2026-09-22T09:58:01Z","message":{"role":"user","content":"go"}}`,
		`{"type":"assistant","message":{"role":"assistant","content":[{"type":"tool_use","id":"t1","name":"Bash"},{"type":"tool_use","id":"t2","name":"Read"}]}}`,
		`{"type":"user","message":{"role":"user","content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"exit 1"},{"type":"tool_result","tool_use_id":"t2","content":"ok"}]}}`,
	)
	turns, err := transcript.Tail(path, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(turns) != 3 {
		t.Fatalf("got %d turns, want 3: %+v", len(turns), turns)
	}
	if want := time.Date(2026, 9, 22, 9, 58, 1, 0, time.UTC); !turns[0].Timestamp.Equal(want) || !turns[1].Timestamp.IsZero() {
		t.Errorf("stamps = %v, %v; want %v and none", turns[0].Timestamp, turns[1].Timestamp, want)
	}
	if turns[2].Brief() != "✕ Bash" {
		t.Errorf("failed result = %q, want the failed call's name", turns[2].Brief())
	}
}

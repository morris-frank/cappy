package codexrollout_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	_ "modernc.org/sqlite"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/codexrollout"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

const (
	agentSessions = "../../../../testdata/agentsession"
	threadsSQL    = "../../../../testdata/codex-rollout/threads.sql"
)

// Each fixture is one of this machine's rollouts, the oldest and the newest,
// beside its normalised form, and where Codex keeps it: the oldest live under
// sessions/, the newest archived. The titles are threads.sql's.
var fixtures = []struct {
	name, rel, title, originator string
}{
	{"codex-oldest", "sessions/2026/06/19/rollout-2026-06-19T17-42-10-019ee08b-f861-7d11-82a3-585189dd594f.jsonl", "Add git-go env detection", "Codex Desktop"},
	{"codex-newest", "archived_sessions/rollout-2026-09-25T16-23-15-01a0d8f2-f170-7611-b4be-89f4d54cd500.jsonl", "Run the shell command 'sleep 25' then reply done", "codex_exec"},
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// plant lays the fixtures out under a CODEX_HOME, with a state_5.sqlite built
// from threads.sql where withState says, and answers the home.
func plant(t *testing.T, withState bool) string {
	t.Helper()
	home := t.TempDir()
	for _, f := range fixtures {
		path := filepath.Join(home, f.rel)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, mustRead(t, filepath.Join(agentSessions, f.name, "session.jsonl")), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// A file beside the rollouts that is not one.
	if err := os.WriteFile(filepath.Join(home, "sessions", "2026", "06", "19", "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if withState {
		exec(t, home, string(mustRead(t, threadsSQL)))
	}
	return home
}

func exec(t *testing.T, home, statements string) {
	t.Helper()
	db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = db.Close() }()
	if _, err := db.ExecContext(context.Background(), statements); err != nil {
		t.Fatal(err)
	}
}

// decode reads JSON as values, every timestamp as the instant it names.
func decode(t *testing.T, data []byte) any {
	t.Helper()
	var v any
	if err := json.Unmarshal(data, &v); err != nil {
		t.Fatalf("decode %s: %v", data, err)
	}
	return instants(v)
}

func instants(v any) any {
	switch v := v.(type) {
	case string:
		if at, err := time.Parse(time.RFC3339Nano, v); err == nil {
			return at.UTC().Format(time.RFC3339Nano)
		}
	case []any:
		for i, x := range v {
			v[i] = instants(x)
		}
	case map[string]any:
		for k, x := range v {
			v[k] = instants(x)
		}
	}
	return v
}

func lines(t *testing.T, path string) []any {
	t.Helper()
	var out []any
	for _, line := range strings.Split(strings.TrimSpace(string(mustRead(t, path))), "\n") {
		out = append(out, decode(t, []byte(line)))
	}
	return out
}

func asValues(t *testing.T, v any) []any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return decode(t, data).([]any)
}

// wantSidecar is a fixture's sidecar as read under home: contentHash and
// redaction describe bytes as held, and nothing is held.
func wantSidecar(t *testing.T, name, home string) agentsessionsidecar.AgentSessionSidecar {
	t.Helper()
	var s agentsessionsidecar.AgentSessionSidecar
	if err := json.Unmarshal(mustRead(t, filepath.Join(agentSessions, name, "sidecar.json")), &s); err != nil {
		t.Fatal(err)
	}
	s.Capture.LocalFile.ProfileDir, s.Capture.LocalFile.ContentHash, s.Capture.LocalFile.Redaction = home, "", agentsessionsidecar.Redaction{}
	return s
}

func read(t *testing.T, home string) map[string]codexrollout.Session {
	t.Helper()
	found, err := codexrollout.Find([]string{home, filepath.Join(t.TempDir(), "unused")})
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != len(fixtures) {
		t.Fatalf("found %d rollouts, want %d: %+v", len(found), len(fixtures), found)
	}
	out := map[string]codexrollout.Session{}
	for _, f := range found {
		if f.ProfileDir != home {
			t.Errorf("profile = %s, want %s", f.ProfileDir, home)
		}
		rel, _ := filepath.Rel(home, f.Path)
		s, err := codexrollout.Read(t.Context(), f)
		if err != nil {
			t.Fatal(err)
		}
		out[filepath.ToSlash(rel)] = s
	}
	return out
}

func TestEveryRolloutLiveOrArchivedReadsAsItsNormalisedForm(t *testing.T) {
	home := plant(t, true)
	sessions := read(t, home)
	for _, f := range fixtures {
		t.Run(f.name, func(t *testing.T) {
			s, ok := sessions[f.rel]
			if !ok {
				t.Fatalf("%s was not found", f.rel)
			}
			if got, want := asValues(t, []any{s.Sidecar}), asValues(t, []any{wantSidecar(t, f.name, home)}); !reflect.DeepEqual(got, want) {
				t.Errorf("sidecar:\ngot  %v\nwant %v", got, want)
			}
			if got, want := asValues(t, contract.ToAgentSessionTurns(s.Turns)), lines(t, filepath.Join(agentSessions, f.name, "turns.jsonl")); !reflect.DeepEqual(got, want) {
				t.Errorf("turns:\ngot  %v\nwant %v", got, want)
			}
			if s.Originator != f.originator || s.Title != f.title || s.Threads != nil || len(s.Unparsed) != 0 {
				t.Errorf("originator %q title %q threads %v unparsed %v, want %q %q and nothing said", s.Originator, s.Title, s.Threads, s.Unparsed, f.originator, f.title)
			}
		})
	}
}

// The rollout is the authority: the threads table fills a git field the
// rollout did not record, and never overrides one it did.
func TestTheThreadsTableFillsGitOnlyWhereTheRolloutSaidNothing(t *testing.T) {
	home := plant(t, true)
	exec(t, home, `UPDATE threads SET git_branch = 'elsewhere' WHERE id = '019ee08b-f861-7d11-82a3-585189dd594f';
		UPDATE threads SET git_sha = '0123456789abcdef0123456789abcdef01234567', git_branch = 'main', git_origin_url = 'https://github.com/example-owner/scratch' WHERE id = '01a0d8f2-f170-7611-b4be-89f4d54cd500';`)
	sessions := read(t, home)
	if got := *sessions[fixtures[0].rel].Sidecar.Capture.LocalFile.Git.Branch; got != "main" {
		t.Errorf("the oldest's branch = %s, want the rollout's main", got)
	}
	git := sessions[fixtures[1].rel].Sidecar.Capture.LocalFile.Git
	if git == nil || *git.Commit != "0123456789abcdef0123456789abcdef01234567" || *git.Branch != "main" || *git.Origin != "https://github.com/example-owner/scratch" {
		t.Errorf("the newest's git = %+v, want the threads row's", git)
	}
}

// A database missing, locked or without the session's row costs the rollout
// nothing: it is read whole, and why nothing was added is said.
func TestAStateDatabaseThatCannotAnswerIsSaidAndNeverFatal(t *testing.T) {
	cases := map[string]struct {
		prepare func(t *testing.T, home string) func()
		is      error
	}{
		"missing": {prepare: func(*testing.T, string) func() { return func() {} }, is: os.ErrNotExist},
		"no row": {prepare: func(t *testing.T, home string) func() {
			exec(t, home, string(mustRead(t, threadsSQL))+"DELETE FROM threads;")
			return func() {}
		}, is: codexrollout.ErrNoThread},
		"locked": {prepare: func(t *testing.T, home string) func() {
			exec(t, home, string(mustRead(t, threadsSQL)))
			db, err := sql.Open("sqlite", filepath.Join(home, "state_5.sqlite"))
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.Conn(context.Background())
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(context.Background(), "BEGIN EXCLUSIVE"); err != nil {
				t.Fatal(err)
			}
			return func() { _ = conn.Close(); _ = db.Close() }
		}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			home := plant(t, false)
			defer c.prepare(t, home)()
			for _, f := range fixtures {
				s := read(t, home)[f.rel]
				if s.Threads == nil || (c.is != nil && !errors.Is(s.Threads, c.is)) {
					t.Errorf("%s: threads = %v, want an error that is %v", f.name, s.Threads, c.is)
				}
				if s.Title != "" {
					t.Errorf("%s: title = %q from a database that answered nothing", f.name, s.Title)
				}
				if got, want := asValues(t, []any{s.Sidecar}), asValues(t, []any{wantSidecar(t, f.name, home)}); !reflect.DeepEqual(got, want) {
					t.Errorf("%s: sidecar:\ngot  %v\nwant %v", f.name, got, want)
				}
				if len(s.Turns) != wantSidecar(t, f.name, home).Capture.TurnCount {
					t.Errorf("%s: %d turns", f.name, len(s.Turns))
				}
			}
		})
	}
}

// The last line of a rollout still being written is routinely half a record.
func TestAnUnparsableLineIsReportedAndCostsNothingElse(t *testing.T) {
	home := plant(t, true)
	path := filepath.Join(home, fixtures[1].rel)
	whole := mustRead(t, path)
	if err := os.WriteFile(path, append(whole, `{"timestamp":"2026-09-25T14:23:49.000Z","type":"respo`...), 0o644); err != nil {
		t.Fatal(err)
	}
	s := read(t, home)[fixtures[1].rel]
	n := strings.Count(string(whole), "\n") + 1
	if len(s.Unparsed) != 1 || s.Unparsed[0].Line != n || s.Unparsed[0].Path != path || s.Unparsed[0].Err == nil {
		t.Errorf("unparsed = %+v, want line %d of %s", s.Unparsed, n, path)
	}
	if got, want := asValues(t, contract.ToAgentSessionTurns(s.Turns)), lines(t, filepath.Join(agentSessions, fixtures[1].name, "turns.jsonl")); !reflect.DeepEqual(got, want) {
		t.Errorf("turns:\ngot  %v\nwant %v", got, want)
	}
}

func TestAFileWithNoSessionMetaIsRefused(t *testing.T) {
	home := t.TempDir()
	path := filepath.Join(home, "sessions", "2026", "09", "25", "rollout-2026-09-25T16-23-15-x.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(`{"timestamp":"2026-09-25T14:23:15.694Z","type":"event_msg","payload":{"type":"task_started"}}`+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := codexrollout.Read(t.Context(), codexrollout.Found{ProfileDir: home, Path: path}); !errors.Is(err, codexrollout.ErrNoSessionMeta) {
		t.Errorf("err = %v, want ErrNoSessionMeta", err)
	}
}

func TestAToolResultIsCutAtTheStatedLimit(t *testing.T) {
	home := plant(t, true)
	path := filepath.Join(home, fixtures[0].rel)
	data := strings.Replace(string(mustRead(t, path)), `Original token count: 0\nOutput:\n`, strings.Repeat("x", 3*agentlog.ToolResultLimit), 1)
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
	text := []rune(*read(t, home)[fixtures[0].rel].Turns[3].Text)
	if len(text) != agentlog.ToolResultLimit || text[len(text)-1] != '…' {
		t.Errorf("tool result is %d characters ending %q, want %d ending in an ellipsis", len(text), string(text[len(text)-8:]), agentlog.ToolResultLimit)
	}
}

// A thread Codex spawned from another records its source as an object keyed
// subagent, Codex's SessionSource::SubAgent; a source of any other shape is
// recorded as nothing, never coerced into a string.
func TestASpawnedThreadIsRecordedAsASubagent(t *testing.T) {
	jsonl := string(mustRead(t, filepath.Join(agentSessions, "codex-newest", "session.jsonl")))
	if !strings.Contains(jsonl, `"source":"exec"`) {
		t.Fatal(`fixture has no "source":"exec" to replace`)
	}
	for _, c := range []struct {
		source   string
		subagent bool
	}{
		{`{"subagent":{"thread_spawn":{"parent_thread_id":"01a0d8f2-f170-7611-b4be-89f4d54cd500","depth":1}}}`, true},
		{`{"subagent":"review"}`, true},
		{`{"elsewhere":true}`, false},
	} {
		s, err := codexrollout.Parse(codexrollout.Found{ProfileDir: "/h", Path: "/h/r.jsonl"}, []byte(strings.Replace(jsonl, `"source":"exec"`, `"source":`+c.source, 1)))
		if err != nil {
			t.Fatal(err)
		}
		got := s.Sidecar.Capture.LocalFile.Client
		if got == nil || got.Originator == nil || *got.Originator != "codex_exec" || got.Source != nil {
			t.Fatalf("source %s: client = %+v, want codex_exec's and no source string", c.source, got)
		}
		if (got.Subagent != nil && *got.Subagent) != c.subagent {
			t.Errorf("source %s: subagent = %v, want %t", c.source, got.Subagent, c.subagent)
		}
	}
}

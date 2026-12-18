package claudesession_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/go-git/go-git/v6"
	gitconfig "github.com/go-git/go-git/v6/config"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/claudesession"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// Each fixture is a real session file beside its normalised form, from the
// vendor default profile, a rotation profile, a resumed session, one that
// started a subagent, and one whose last line is half a record.
var fixtures = []string{"claude-code", "claude-code-rotation", "claude-code-resumed", "claude-code-subagent", "claude-code-truncated", "claude-code-both"}

const fixtureDir = "../../../../testdata/agentsession"

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// plant lays every fixture out as Claude Code does — each under the profile its
// sidecar names, at projects/<dir>/<session>.jsonl with its subagents beside —
// and answers the profile directories and each fixture's expected sidecar.
func plant(t *testing.T) (profiles []string, want map[string]agentsessionsidecar.AgentSessionSidecar) {
	t.Helper()
	root := t.TempDir()
	want = map[string]agentsessionsidecar.AgentSessionSidecar{}
	seen := map[string]bool{}
	for _, name := range fixtures {
		var sidecar agentsessionsidecar.AgentSessionSidecar
		if err := json.Unmarshal(mustRead(t, filepath.Join(fixtureDir, name, "sidecar.json")), &sidecar); err != nil {
			t.Fatal(err)
		}
		profile := filepath.Join(root, filepath.Base(sidecar.Capture.LocalFile.ProfileDir))
		if !seen[profile] {
			seen[profile] = true
			profiles = append(profiles, profile)
		}
		sidecar.Capture.LocalFile.ProfileDir = profile
		dir := filepath.Join(profile, "projects", "-Users-operator-"+name)
		session := filepath.Join(dir, sidecar.SessionId+".jsonl")
		copyTree(t, filepath.Join(fixtureDir, name, "session.jsonl"), session)
		if _, err := os.Stat(filepath.Join(fixtureDir, name, "subagents")); err == nil {
			copyTree(t, filepath.Join(fixtureDir, name, "subagents"), filepath.Join(dir, sidecar.SessionId, "subagents"))
		}
		want[session] = sidecar
	}
	// A profile nothing has run under yet holds no projects directory.
	return append(profiles, filepath.Join(root, "unused")), want
}

func copyTree(t *testing.T, from, to string) {
	t.Helper()
	err := filepath.WalkDir(from, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(from, path)
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(to, rel), 0o755)
		}
		if err := os.MkdirAll(filepath.Dir(filepath.Join(to, rel)), 0o755); err != nil {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(to, rel), data, 0o644)
	})
	if err != nil {
		t.Fatal(err)
	}
}

// decode reads JSON as values, every timestamp as the instant it names:
// time.Time drops the trailing zeros a harness writes and that is not a change.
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
	var out []any
	out = append(out, decode(t, data).([]any)...)
	return out
}

func TestEverySessionUnderEveryProfileReadsAsItsNormalisedForm(t *testing.T) {
	profiles, want := plant(t)
	found, err := claudesession.Find(profiles)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != len(fixtures) {
		t.Fatalf("found %d sessions, want %d: %+v", len(found), len(fixtures), found)
	}
	for _, f := range found {
		sidecar := want[f.Path]
		name := strings.TrimPrefix(filepath.Base(filepath.Dir(f.Path)), "-Users-operator-")
		t.Run(name, func(t *testing.T) {
			if f.ProfileDir != sidecar.Capture.LocalFile.ProfileDir {
				t.Errorf("profile = %s, want %s", f.ProfileDir, sidecar.Capture.LocalFile.ProfileDir)
			}
			s, err := claudesession.Read(f)
			if err != nil {
				t.Fatal(err)
			}

			// contentHash and redaction describe bytes as held, and nothing
			// is held.
			held, file := sidecar, *sidecar.Capture.LocalFile
			file.ContentHash, file.Redaction = "", agentsessionsidecar.Redaction{}
			held.Capture.LocalFile = &file
			if got, want := asValues(t, []any{s.Sidecar}), asValues(t, []any{held}); !reflect.DeepEqual(got, want) {
				t.Errorf("sidecar:\ngot  %v\nwant %v", got, want)
			}
			if got, want := asValues(t, contract.ToAgentSessionTurns(s.Turns)), lines(t, filepath.Join(fixtureDir, name, "turns.jsonl")); !reflect.DeepEqual(got, want) {
				t.Errorf("turns:\ngot  %v\nwant %v", got, want)
			}

			subagents, _ := filepath.Glob(filepath.Join(fixtureDir, name, "subagents", "agent-*.turns.jsonl"))
			if len(s.Sidechains) != len(subagents) {
				t.Fatalf("sidechains = %d, want %d", len(s.Sidechains), len(subagents))
			}
			for i, path := range subagents {
				chain := s.Sidechains[i]
				id := strings.TrimSuffix(strings.TrimPrefix(filepath.Base(path), "agent-"), ".turns.jsonl")
				var meta struct{ AgentType, Description, ToolUseID string }
				if err := json.Unmarshal(mustRead(t, strings.TrimSuffix(path, ".turns.jsonl")+".meta.json"), &meta); err != nil {
					t.Fatal(err)
				}
				if chain.AgentID != id || chain.AgentType != meta.AgentType || chain.Description != meta.Description || chain.ToolUseID != meta.ToolUseID {
					t.Errorf("sidechain = %s %s %q %s, want %s and its meta %+v", chain.AgentID, chain.AgentType, chain.Description, chain.ToolUseID, id, meta)
				}
				if got, want := asValues(t, contract.ToAgentSessionTurns(chain.Turns)), lines(t, path); !reflect.DeepEqual(got, want) {
					t.Errorf("sidechain turns:\ngot  %v\nwant %v", got, want)
				}
			}
		})
	}
}

// The subagent's turns are its own: the parent carries the call that started
// it and the call's result, and none of what the subagent did.
func TestASubagentIsNeverMergedIntoItsParent(t *testing.T) {
	profiles, _ := plant(t)
	found, _ := claudesession.Find(profiles)
	for _, f := range found {
		if !strings.Contains(f.Path, "claude-code-subagent") {
			continue
		}
		s, err := claudesession.Read(f)
		if err != nil {
			t.Fatal(err)
		}
		parent := map[string]bool{}
		for _, turn := range s.Turns {
			for _, call := range turn.ToolCalls {
				parent[call.ID] = true
			}
		}
		for _, turn := range s.Sidechains[0].Turns {
			for _, call := range turn.ToolCalls {
				if parent[call.ID] {
					t.Errorf("the parent carries the subagent's call %s", call.ID)
				}
			}
		}
		if !parent[s.Sidechains[0].ToolUseID] {
			t.Errorf("the parent does not carry the call %s that started its subagent", s.Sidechains[0].ToolUseID)
		}
		return
	}
	t.Fatal("no subagent fixture found")
}

func TestAnUnparsableLineIsReportedAndCostsNothingElse(t *testing.T) {
	profiles, _ := plant(t)
	found, _ := claudesession.Find(profiles)
	for _, f := range found {
		s, err := claudesession.Read(f)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(f.Path, "claude-code-truncated") {
			if len(s.Unparsed) != 0 {
				t.Errorf("%s reports %v", f.Path, s.Unparsed)
			}
			continue
		}
		// Its turns and sidecar are asserted whole above; here, that the half
		// record was said and not dropped.
		if len(s.Unparsed) != 1 || s.Unparsed[0].Line != 6 || s.Unparsed[0].Path != f.Path || s.Unparsed[0].Err == nil {
			t.Errorf("unparsed = %+v, want line 6 of %s", s.Unparsed, f.Path)
		}
	}
}

func TestAToolResultIsCutAtTheStatedLimit(t *testing.T) {
	profiles, _ := plant(t)
	found, _ := claudesession.Find(profiles)
	for _, f := range found {
		if !strings.Contains(f.Path, "claude-code-rotation") {
			continue
		}
		// The rotation fixture's first tool result, as long as a file's worth
		// of output.
		data := strings.Replace(string(mustRead(t, f.Path)), `"content":"(Bash completed with no output)"`,
			`"content":"`+strings.Repeat("x", 3*agentlog.ToolResultLimit)+`"`, 1)
		if err := os.WriteFile(f.Path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
		s, err := claudesession.Read(f)
		if err != nil {
			t.Fatal(err)
		}
		text := *s.Turns[2].Text
		if utf8.RuneCountInString(text) != agentlog.ToolResultLimit || !strings.HasSuffix(text, "…") {
			t.Errorf("tool result is %d characters ending %q, want %d ending in an ellipsis", utf8.RuneCountInString(text), text[len(text)-8:], agentlog.ToolResultLimit)
		}
		return
	}
	t.Fatal("no rotation fixture found")
}

// Parse reads bytes already in hand into what Read reads from the file, and
// takes the operator's custom-title over Claude Code's own, as the records
// measured 2026-09-26 write them.
func TestParseReadsHeldBytesAndTheTitleTheSessionRecorded(t *testing.T) {
	raw := mustRead(t, filepath.Join(fixtureDir, "claude-code", "session.jsonl"))
	found := claudesession.Found{Path: "/held/65fa8c5d-da20-4175-82f0-898cd615a22d.jsonl"}
	plain, err := claudesession.Parse(found, raw)
	if err != nil {
		t.Fatal(err)
	}
	if plain.Title != "" || plain.Sidecar.Capture.TurnCount != 2 || len(plain.Turns) != 2 {
		t.Fatalf("parsed = %+v, want the fixture's two turns and no title", plain)
	}
	titled := string(raw) +
		`{"type":"ai-title","aiTitle":"Import exported session","sessionId":"65fa8c5d-da20-4175-82f0-898cd615a22d"}` + "\n" +
		`{"type":"custom-title","customTitle":"Session import script","sessionId":"65fa8c5d-da20-4175-82f0-898cd615a22d"}` + "\n"
	s, err := claudesession.Parse(found, []byte(titled))
	if err != nil || s.Title != "Session import script" {
		t.Errorf("title = %q, %v; want the custom title", s.Title, err)
	}
}

// Claude Code records no origin, so Read takes it from the repository the
// session ran in, where that is still on disk: verbatim, less any userinfo a
// token could hide in, and none at all outside a repository.
func TestReadTakesTheOriginOfTheRepositoryTheSessionRanIn(t *testing.T) {
	raw := mustRead(t, filepath.Join(fixtureDir, "claude-code", "session.jsonl"))
	for _, c := range []struct{ name, remote, want string }{
		{"ssh", "git@github.com:acme-org/cappy.git", "git@github.com:acme-org/cappy.git"},
		{"https", "https://x-access-token:secret@github.com/morris-frank/cappy.git", "https://github.com/morris-frank/cappy.git"},
		{"none", "", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			cwd := t.TempDir()
			if c.remote != "" {
				repo, err := git.PlainInit(cwd, false)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := repo.CreateRemote(&gitconfig.RemoteConfig{Name: "origin", URLs: []string{c.remote}}); err != nil {
					t.Fatal(err)
				}
			}
			path := filepath.Join(t.TempDir(), "s.jsonl")
			if err := os.WriteFile(path, []byte(strings.ReplaceAll(string(raw), "/Users/operator/code/acme-org/cappy", cwd)), 0o600); err != nil {
				t.Fatal(err)
			}
			s, err := claudesession.Read(claudesession.Found{ProfileDir: t.TempDir(), Path: path})
			if err != nil {
				t.Fatal(err)
			}
			var got string
			if g := s.Sidecar.Capture.LocalFile.Git; g != nil && g.Origin != nil {
				got = *g.Origin
			}
			if got != c.want {
				t.Errorf("origin = %q, want %q", got, c.want)
			}
		})
	}
}

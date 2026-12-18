package schemas_test

// These tests pin the mapping a reader reproduces — Claude Code's is
// internal/intake/adapter/claudesession, Codex has none yet: each fixture under
// testdata/agentsession is a real session file beside its normalised form, and
// every normalised value is checked against the records it was read from.

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionturn"
)

// claude-code-truncated is left out: its last line is half a record on purpose,
// and internal/intake/adapter/claudesession is what reads it.
var agentSessionFixtures = []string{"claude-code", "claude-code-rotation", "claude-code-resumed", "claude-code-subagent", "claude-code-both", "codex-oldest", "codex-newest"}

type agentSessionFixture struct {
	raw     []byte
	records []map[string]any
	sidecar agentsessionsidecar.AgentSessionSidecar
	turns   []agentsessionturn.AgentSessionTurn
}

func readJSONL(t *testing.T, path string) [][]byte {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	var lines [][]byte
	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(nil, 1<<20)
	for scanner.Scan() {
		lines = append(lines, append([]byte(nil), scanner.Bytes()...))
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}
	return lines
}

func loadAgentSession(t *testing.T, name string) agentSessionFixture {
	t.Helper()
	dir := filepath.Join("..", "testdata", "agentsession", name)
	var f agentSessionFixture
	var err error
	if f.raw, err = os.ReadFile(filepath.Join(dir, "session.jsonl")); err != nil {
		t.Fatalf("read session: %v", err)
	}
	for _, line := range readJSONL(t, filepath.Join(dir, "session.jsonl")) {
		var record map[string]any
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("session record: %v", err)
		}
		f.records = append(f.records, record)
	}
	data, err := os.ReadFile(filepath.Join(dir, "sidecar.json"))
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	if err := json.Unmarshal(data, &f.sidecar); err != nil {
		t.Fatalf("decode sidecar: %v", err)
	}
	for _, line := range readJSONL(t, filepath.Join(dir, "turns.jsonl")) {
		var turn agentsessionturn.AgentSessionTurn
		if err := json.Unmarshal(line, &turn); err != nil {
			t.Fatalf("decode turn %s: %v", line, err)
		}
		f.turns = append(f.turns, turn)
	}
	return f
}

// path walks a decoded record by keys, answering nil where any step is absent.
func path(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

func count(v any) int {
	n, _ := v.(float64)
	return int(n)
}

// A generated type drops what it has no field for, so decoding alone would
// accept a fixture the schema's additionalProperties refuses. Round-tripping
// through the type and comparing is what proves every field has a home.
func TestEveryAgentSessionFixtureRoundTripsThroughTheGeneratedTypes(t *testing.T) {
	for _, name := range agentSessionFixtures {
		dir := filepath.Join("..", "testdata", "agentsession", name)
		sidecar, err := os.ReadFile(filepath.Join(dir, "sidecar.json"))
		if err != nil {
			t.Fatal(err)
		}
		lines := append([][]byte{sidecar}, readJSONL(t, filepath.Join(dir, "turns.jsonl"))...)
		for i, line := range lines {
			var typed any = &agentsessionturn.AgentSessionTurn{}
			if i == 0 {
				typed = &agentsessionsidecar.AgentSessionSidecar{}
			}
			if err := json.Unmarshal(line, typed); err != nil {
				t.Fatalf("%s line %d: %v", name, i, err)
			}
			back, err := json.Marshal(typed)
			if err != nil {
				t.Fatal(err)
			}
			var want, got any
			_ = json.Unmarshal(line, &want)
			_ = json.Unmarshal(back, &got)
			if !reflect.DeepEqual(instants(want), instants(got)) {
				t.Errorf("%s line %d does not survive the generated type:\nwant %s\ngot  %s", name, i, line, back)
			}
		}
	}
}

// instants rewrites every timestamp as the instant it names, because
// time.Time drops the trailing zeros a harness writes and that is not a change.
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

func TestTheSidecarIsItsSessionsOwnFacts(t *testing.T) {
	for _, name := range agentSessionFixtures {
		t.Run(name, func(t *testing.T) {
			f := loadAgentSession(t, name)
			s := f.sidecar
			c, l := s.Capture, s.Capture.LocalFile
			if c.Source != agentsessionsidecar.CaptureSourceLocalFile || l == nil {
				t.Fatalf("a session file's sidecar is a %s capture with localFile %v", c.Source, l)
			}

			sum := sha256.Sum256(f.raw)
			if want := "sha256:" + hex.EncodeToString(sum[:]); l.ContentHash != want {
				t.Errorf("contentHash = %s, want the held bytes' %s", l.ContentHash, want)
			}

			var first, last time.Time
			for _, r := range f.records {
				ts, ok := r["timestamp"].(string)
				if !ok {
					continue
				}
				at, err := time.Parse(time.RFC3339Nano, ts)
				if err != nil {
					t.Fatal(err)
				}
				if first.IsZero() || at.Before(first) {
					first = at
				}
				if at.After(last) {
					last = at
				}
			}
			if !c.StartedAt.Equal(first) || !c.EndedAt.Equal(last) {
				t.Errorf("started/ended = %v/%v, want the records' earliest and latest %v/%v", c.StartedAt, c.EndedAt, first, last)
			}

			if c.TurnCount != len(f.turns) {
				t.Errorf("turnCount = %d, want %d", c.TurnCount, len(f.turns))
			}
			var in, out, read, write, reasoning int
			said := false
			for _, turn := range f.turns {
				if u := turn.Usage; u != nil {
					in, out, read, write = in+u.InputTokens, out+u.OutputTokens, read+u.CacheReadTokens, write+u.CacheWriteTokens
					if u.ReasoningTokens != nil {
						reasoning += *u.ReasoningTokens
						said = true
					}
				}
			}
			tok := c.Tokens
			if tok.InputTokens != in || tok.OutputTokens != out || tok.CacheReadTokens != read || tok.CacheWriteTokens != write {
				t.Errorf("tokens = %+v, want the turns' sum %d/%d/%d/%d", tok, in, out, read, write)
			}
			if said != (tok.ReasoningTokens != nil) || (said && *tok.ReasoningTokens != reasoning) {
				t.Errorf("reasoningTokens = %v, want %d only where a turn said", tok.ReasoningTokens, reasoning)
			}

			var id, version, cwd, branch, commit, origin string
			var client agentsessionsidecar.Client
			switch s.Harness {
			case agentsessionsidecar.AgentSessionSidecarHarnessClaudeCode:
				for _, r := range f.records {
					if r["type"] == "user" {
						id, version, cwd, branch = r["sessionId"].(string), r["version"].(string), r["cwd"].(string), r["gitBranch"].(string)
						if e, _ := r["entrypoint"].(string); e != "" {
							client.Entrypoint = &e
						}
						break
					}
				}
			case agentsessionsidecar.AgentSessionSidecarHarnessCodex:
				meta := f.records[0]["payload"]
				id, version, cwd = path(meta, "id").(string), path(meta, "cli_version").(string), path(meta, "cwd").(string)
				branch, _ = path(meta, "git", "branch").(string)
				commit, _ = path(meta, "git", "commit_hash").(string)
				origin, _ = path(meta, "git", "repository_url").(string)
				if o, _ := path(meta, "originator").(string); o != "" {
					client.Originator = &o
				}
				if src, _ := path(meta, "source").(string); src != "" {
					client.Source = &src
				}
				if path(meta, "source", "subagent") != nil {
					spawned := true
					client.Subagent = &spawned
				}
			}
			// The client is the record's own words, absent where it has none.
			var gotClient agentsessionsidecar.Client
			if l.Client != nil {
				gotClient = *l.Client
			}
			if !reflect.DeepEqual(gotClient, client) {
				t.Errorf("client = %+v, want the record's %+v", gotClient, client)
			}
			if s.SessionId != id || c.HarnessVersion != version || l.Cwd != cwd {
				t.Errorf("session/version/cwd = %s/%s/%s, want %s/%s/%s", s.SessionId, c.HarnessVersion, l.Cwd, id, version, cwd)
			}
			var git agentsessionsidecar.Git
			if l.Git != nil {
				git = *l.Git
			}
			for field, pair := range map[string][2]*string{"branch": {git.Branch, &branch}, "commit": {git.Commit, &commit}, "origin": {git.Origin, &origin}} {
				got := ""
				if pair[0] != nil {
					got = *pair[0]
				}
				if got != *pair[1] {
					t.Errorf("git.%s = %q, want the record's %q", field, got, *pair[1])
				}
			}

			// The redaction left a marker for every finding, so its counts are
			// read back off the held bytes.
			text := string(f.raw)
			markers := map[string]int{
				"home-path":      len(regexp.MustCompile(`/Users/operator|-Users-operator-`).FindAllString(text, -1)),
				"personal-owner": strings.Count(text, "example-owner"),
				"trimmed":        strings.Count(text, "[trimmed]"),
			}
			for rule, n := range markers {
				if l.Redaction.Findings[rule] != n {
					t.Errorf("findings[%s] = %d, want the %d markers in the bytes", rule, l.Redaction.Findings[rule], n)
				}
			}
			if len(l.Redaction.Findings) > len(markers) {
				t.Errorf("findings = %v name a rule that left no marker", l.Redaction.Findings)
			}
		})
	}
}

func collectStrings(v any, into map[string]bool) {
	switch v := v.(type) {
	case string:
		into[v] = true
	case []any:
		for _, x := range v {
			collectStrings(x, into)
		}
	case map[string]any:
		for _, x := range v {
			collectStrings(x, into)
		}
	}
}

func TestEachTurnIsReadFromItsRecords(t *testing.T) {
	for _, name := range agentSessionFixtures {
		t.Run(name, func(t *testing.T) {
			f := loadAgentSession(t, name)
			carried := map[string]bool{}
			for _, r := range f.records {
				collectStrings(r, carried)
			}
			contains := func(s string) bool {
				for c := range carried {
					if strings.Contains(c, s) {
						return true
					}
				}
				return false
			}
			stamp := func(i int) string { return f.records[i]["timestamp"].(string) }

			for _, turn := range f.turns {
				ts := turn.Timestamp.UTC().Format("2006-01-02T15:04:05.000Z")
				at := -1
				for i, r := range f.records {
					if r["timestamp"] == ts {
						at = i
						break
					}
				}
				if at < 0 {
					t.Errorf("turn at %s is no record's timestamp", ts)
					continue
				}
				if turn.Capture != agentsessionturn.AgentSessionTurnCaptureLocalFile {
					t.Errorf("turn at %s is a %s turn", ts, turn.Capture)
				}
				// Claude Code's record uuid; Codex writes none.
				if claude := f.sidecar.Harness == agentsessionsidecar.AgentSessionSidecarHarnessClaudeCode; claude != (turn.MessageUuid != nil) {
					t.Errorf("turn at %s messageUuid = %v on a %s session", ts, turn.MessageUuid, f.sidecar.Harness)
				} else if claude && !slices.ContainsFunc(f.records, func(r map[string]any) bool { return r["uuid"] == *turn.MessageUuid }) {
					t.Errorf("turn at %s messageUuid %s is no record's uuid", ts, *turn.MessageUuid)
				}
				for _, s := range []*string{turn.Text, turn.Model, turn.ToolCallId, turn.ToolName} {
					if s != nil && !carried[*s] && !contains(*s) {
						t.Errorf("turn at %s carries %q, which no record does", ts, *s)
					}
				}
				for _, call := range turn.ToolCalls {
					if !carried[call.Id] || !contains(strings.TrimSuffix(call.Summary, "…")) {
						t.Errorf("turn at %s calls %+v, which no record does", ts, call)
					}
				}
				if turn.Usage == nil {
					continue
				}

				// The usage mapping is the one place the harnesses count
				// differently, so it is asserted per harness.
				var want agentsessionturn.Usage
				switch f.sidecar.Harness {
				case agentsessionsidecar.AgentSessionSidecarHarnessClaudeCode:
					u := path(f.records[at], "message", "usage")
					want = agentsessionturn.Usage{
						InputTokens:      count(path(u, "input_tokens")),
						OutputTokens:     count(path(u, "output_tokens")),
						CacheReadTokens:  count(path(u, "cache_read_input_tokens")),
						CacheWriteTokens: count(path(u, "cache_creation_input_tokens")),
					}
					if r, ok := path(u, "output_tokens_details", "thinking_tokens").(float64); ok {
						n := int(r)
						want.ReasoningTokens = &n
					}
				case agentsessionsidecar.AgentSessionSidecarHarnessCodex:
					var u any
					for i := at; i < len(f.records) && u == nil; i++ {
						if path(f.records[i], "payload", "type") == "token_count" && stamp(i) >= ts {
							u = path(f.records[i], "payload", "info", "last_token_usage")
						}
					}
					read, write := count(path(u, "cached_input_tokens")), count(path(u, "cache_write_input_tokens"))
					n := count(path(u, "reasoning_output_tokens"))
					want = agentsessionturn.Usage{
						InputTokens:      count(path(u, "input_tokens")) - read - write,
						OutputTokens:     count(path(u, "output_tokens")),
						CacheReadTokens:  read,
						CacheWriteTokens: write,
						ReasoningTokens:  &n,
					}
				}
				if !reflect.DeepEqual(*turn.Usage, want) {
					t.Errorf("turn at %s usage = %+v, want %+v", ts, *turn.Usage, want)
				}
			}
		})
	}
}

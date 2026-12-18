package agentlog_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// The fixtures are real session files beside their normalised form; see
// testdata/agentsession/README.md.
const fixtureDir = "../../../../testdata/agentsession"

func open(t *testing.T, path string) *os.File {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.Close() })
	return f
}

// wireTurn is a turns.jsonl line as far as a local-file capture fills one. It
// is written out here rather than read from the generated type, because the
// kernel sits below every contract: the test states the mapping it checks.
type wireTurn struct {
	Capture   string    `json:"capture"`
	Role      string    `json:"role"`
	Timestamp time.Time `json:"timestamp"`
	Text      *string   `json:"text"`
	Model     *string   `json:"model"`
	ToolCalls []struct {
		ID      string `json:"id"`
		Name    string `json:"name"`
		Summary string `json:"summary"`
	} `json:"toolCalls"`
	ToolCallID  *string         `json:"toolCallId"`
	ToolName    *string         `json:"toolName"`
	Usage       *agentlog.Usage `json:"usage"`
	Truncated   bool            `json:"truncated"`
	MessageUUID *string         `json:"messageUuid"`
}

func wire(t agentlog.Turn) wireTurn {
	out := wireTurn{
		Capture: string(t.Capture), Role: string(t.Role), Timestamp: t.Timestamp.UTC(), Text: t.Text, Model: t.Model,
		ToolCallID: t.ToolCallID, ToolName: t.ToolName, Usage: t.Usage, Truncated: t.Truncated, MessageUUID: t.MessageUUID,
	}
	for _, c := range t.ToolCalls {
		out.ToolCalls = append(out.ToolCalls, struct {
			ID      string `json:"id"`
			Name    string `json:"name"`
			Summary string `json:"summary"`
		}{c.ID, c.Name, c.Summary})
	}
	return out
}

func wantTurns(t *testing.T, path string) []wireTurn {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []wireTurn
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		var w wireTurn
		if err := json.Unmarshal([]byte(line), &w); err != nil {
			t.Fatal(err)
		}
		w.Timestamp = w.Timestamp.UTC()
		out = append(out, w)
	}
	return out
}

func assertTurns(t *testing.T, got []agentlog.Turn, wantPath string) {
	t.Helper()
	want := wantTurns(t, wantPath)
	if len(got) != len(want) {
		t.Fatalf("%d turns, want %d", len(got), len(want))
	}
	for i := range got {
		if g := wire(got[i]); !reflect.DeepEqual(g, want[i]) {
			t.Errorf("turn %d = %+v\nwant %+v", i, g, want[i])
		}
	}
}

func TestEveryClaudeCodeFixtureParsesToItsNormalisedTurns(t *testing.T) {
	for _, name := range []string{"claude-code", "claude-code-rotation", "claude-code-resumed", "claude-code-subagent", "claude-code-truncated", "claude-code-both"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(fixtureDir, name, "session.jsonl")
			read, err := agentlog.ParseClaude(path, open(t, path))
			if err != nil {
				t.Fatal(err)
			}
			if read.First == nil || read.First.Cwd == "" || read.Earliest.IsZero() || read.Latest.Before(read.Earliest) {
				t.Errorf("session facts = %+v, %v, %v", read.First, read.Earliest, read.Latest)
			}
			assertTurns(t, read.Main(), filepath.Join(fixtureDir, name, "turns.jsonl"))
			if name == "claude-code-truncated" {
				if len(read.Unparsed) != 1 || read.Unparsed[0].Path != path || read.Unparsed[0].Err == nil {
					t.Errorf("unparsed = %+v, want the half-written last line", read.Unparsed)
				}
			} else if len(read.Unparsed) != 0 {
				t.Errorf("unparsed = %+v", read.Unparsed)
			}
		})
	}
}

// A subagent's own file is every record a sidechain of its agentId's, never
// the main conversation.
func TestASubagentsFileIsItsOwnSidechain(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join(fixtureDir, "claude-code-subagent", "subagents", "agent-*.jsonl"))
	if err != nil || len(paths) == 0 {
		t.Fatalf("no subagent fixture: %v", err)
	}
	for _, path := range paths {
		if strings.HasSuffix(path, ".turns.jsonl") {
			continue
		}
		read, err := agentlog.ParseClaude(path, open(t, path))
		if err != nil {
			t.Fatal(err)
		}
		if read.Main() != nil || len(read.Chains) != 1 || read.Chains[0].AgentID == "" {
			t.Fatalf("chains = %+v, want one sidechain", read.Chains)
		}
		assertTurns(t, read.Chains[0].Turns, strings.TrimSuffix(path, ".jsonl")+".turns.jsonl")
	}
}

func TestEveryCodexFixtureParsesToItsNormalisedTurnsAndMeta(t *testing.T) {
	for _, name := range []string{"codex-newest", "codex-oldest"} {
		t.Run(name, func(t *testing.T) {
			var sidecar struct {
				SessionID string `json:"sessionId"`
				Capture   struct {
					HarnessVersion string `json:"harnessVersion"`
					LocalFile      struct {
						Cwd string `json:"cwd"`
					} `json:"localFile"`
				} `json:"capture"`
			}
			data, err := os.ReadFile(filepath.Join(fixtureDir, name, "sidecar.json"))
			if err != nil || json.Unmarshal(data, &sidecar) != nil {
				t.Fatal(err)
			}
			path := filepath.Join(fixtureDir, name, "session.jsonl")
			read, err := agentlog.ParseCodex(path, open(t, path))
			if err != nil {
				t.Fatal(err)
			}
			if m := read.Meta; m == nil || m.ID != sidecar.SessionID || m.Cwd != sidecar.Capture.LocalFile.Cwd || m.CliVersion != sidecar.Capture.HarnessVersion {
				t.Errorf("meta = %+v, want the sidecar's %+v", read.Meta, sidecar)
			}
			if len(read.Unparsed) != 0 {
				t.Errorf("unparsed = %+v", read.Unparsed)
			}
			assertTurns(t, read.Turns, filepath.Join(fixtureDir, name, "turns.jsonl"))

			// The board's reading of the same file stops at its head.
			head, ok := agentlog.ReadCodexMeta(open(t, path))
			if !ok || head.ID != sidecar.SessionID || head.Cwd != sidecar.Capture.LocalFile.Cwd {
				t.Errorf("head = %+v, %v; want the sidecar's id and cwd", head, ok)
			}
		})
	}
}

// ScanClaudeUsage reports every record carrying a usage, as written and at
// its own instant, and skips a line it cannot parse.
func TestScanClaudeUsageReportsEveryUsageRecordAtItsInstant(t *testing.T) {
	path := filepath.Join(fixtureDir, "claude-code-resumed", "session.jsonl")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var want []time.Time
	for _, line := range bytes.Split(data, []byte("\n")) {
		var rec struct {
			Timestamp time.Time `json:"timestamp"`
			Message   struct {
				Usage json.RawMessage `json:"usage"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &rec) == nil && rec.Message.Usage != nil {
			want = append(want, rec.Timestamp)
		}
	}
	if len(want) == 0 {
		t.Fatal("the fixture carries no usage")
	}
	var got []time.Time
	data = append(data, []byte(`{"message":{"usage":{"input_tok`)...)
	err = agentlog.ScanClaudeUsage(bytes.NewReader(data), func(at time.Time, u agentlog.Usage) {
		got = append(got, at)
		if u.Context() <= 0 {
			t.Errorf("a usage at %v holds nothing", at)
		}
	})
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("instants = %v, %v; want %v", got, err, want)
	}
}

func TestBriefIsWordsThenCallsAndOnlyAFailedResult(t *testing.T) {
	text, name := "  reading the sweep  \n", "Bash"
	for _, tc := range []struct {
		turn agentlog.Turn
		want string
	}{
		{agentlog.Turn{Role: agentlog.TurnRoleAssistant, Text: &text, ToolCalls: []agentlog.ToolCall{{Name: "Read", Summary: "/secret/path.go"}, {Name: "Bash"}}}, "reading the sweep\n› Read\n› Bash"},
		{agentlog.Turn{Role: agentlog.TurnRoleTool, ToolName: &name, Text: &text}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleTool, ToolName: &name, Failed: true}, "✕ Bash"},
		{agentlog.Turn{Role: agentlog.TurnRoleTool, Failed: true}, "✕ tool"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser}, ""},
	} {
		if got := tc.turn.Brief(); got != tc.want {
			t.Errorf("Brief() = %q, want %q", got, tc.want)
		}
	}
}

// A result Claude Code marked an error is a failed tool turn, named after the
// call it answers.
func TestAResultMarkedAnErrorIsAFailedToolTurn(t *testing.T) {
	read, err := agentlog.ParseClaude("s.jsonl", strings.NewReader(
		`{"type":"assistant","message":{"id":"m1","content":[{"type":"tool_use","id":"t1","name":"Bash","input":{"command":"go test\n./..."}}]}}`+"\n"+
			`{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","is_error":true,"content":"exit 1"}]}}`+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	turns := read.Main()
	if len(turns) != 2 || turns[0].ToolCalls[0].Summary != "go test" {
		t.Fatalf("turns = %+v", turns)
	}
	if !turns[1].Failed || turns[1].Brief() != "✕ Bash" {
		t.Errorf("result = %+v, want a failed Bash", turns[1])
	}
}

// A token_count is kept whole, in file order, whether or not it carries a
// total or rate limits: a quota reading and a burn read the same records.
func TestParseCodexKeepsEveryTokenCountWithItsRateLimits(t *testing.T) {
	rollout := `{"timestamp":"2026-09-26T11:19:50.000Z","type":"event_msg","payload":{"type":"token_count","info":null,"rate_limits":null}}
{"timestamp":"2026-09-26T11:19:51.100Z","type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":30,"cached_input_tokens":4,"output_tokens":7}},"rate_limits":{"limit_id":"codex","primary":{"used_percent":4,"window_minutes":300,"resets_at":1790439497},"secondary":null}}}
`
	read, err := agentlog.ParseCodex("rollout.jsonl", strings.NewReader(rollout))
	if err != nil || len(read.TokenCounts) != 2 {
		t.Fatalf("ParseCodex = %+v, %v; want two token counts", read.TokenCounts, err)
	}
	if first := read.TokenCounts[0]; first.Total != nil || first.RateLimits != nil {
		t.Fatalf("first = %+v, want neither a total nor rate limits", first)
	}
	last := read.TokenCounts[1]
	if last.Total == nil || last.Total.Input != 30 || last.Total.Cached != 4 || last.Total.Output != 7 {
		t.Fatalf("total = %+v, want the running total as stated", last.Total)
	}
	if rl := last.RateLimits; rl == nil || rl.LimitID != "codex" || rl.Primary == nil || rl.Primary.WindowMinutes != 300 || rl.Secondary != nil {
		t.Fatalf("rate limits = %+v, want the codex limit's primary window alone", rl)
	}
}

// A turn the harness wrote on the operator's behalf names what it injected; a
// turn somebody typed, or the model answered, names nothing, however it starts.
func TestInjectedNamesWhatTheHarnessWroteAndNothingTyped(t *testing.T) {
	text := func(s string) *string { return &s }
	for _, tc := range []struct {
		turn agentlog.Turn
		want string
	}{
		{agentlog.Turn{Role: agentlog.TurnRoleDeveloper, Text: text("## Memory\n[trimmed]")}, "developer instructions"},
		{agentlog.Turn{Role: agentlog.TurnRoleDeveloper}, "developer instructions"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("<environment_context>\n  <cwd>/w</cwd>\n</environment_context>")}, "environment_context"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("  <recommended_plugins>\n[trimmed]\n</recommended_plugins>\n")}, "recommended_plugins"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("<command-name>/clear</command-name>\n<command-message>clear</command-message>")}, "command-name"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("# AGENTS.md instructions for /w\n\n<INSTRUCTIONS>\nx\n</INSTRUCTIONS>")}, "AGENTS.md instructions"},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("<b>bold</b> is how I'd write it")}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("<cwd>/w</cwd> is where it ran")}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("<div>unclosed")}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleUser, Text: text("fix the nitrogen model")}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleUser}, ""},
		{agentlog.Turn{Role: agentlog.TurnRoleAssistant, Text: text("<environment_context></environment_context>")}, ""},
	} {
		if got := tc.turn.Injected(); got != tc.want {
			t.Errorf("Injected() of %s %v = %q, want %q", tc.turn.Role, tc.turn.Text, got, tc.want)
		}
	}
}

// A transcript holds the conversation: a tool turn only where it failed.
func TestInTranscriptIsTheConversationAndOnlyAFailedTool(t *testing.T) {
	for _, tc := range []struct {
		turn agentlog.Turn
		want bool
	}{
		{agentlog.Turn{Role: agentlog.TurnRoleUser}, true},
		{agentlog.Turn{Role: agentlog.TurnRoleAssistant}, true},
		{agentlog.Turn{Role: agentlog.TurnRoleDeveloper}, true},
		{agentlog.Turn{Role: agentlog.TurnRoleTool, Failed: true}, true},
		{agentlog.Turn{Role: agentlog.TurnRoleTool}, false},
	} {
		if got := tc.turn.InTranscript(); got != tc.want {
			t.Errorf("InTranscript() of %+v = %v, want %v", tc.turn, got, tc.want)
		}
	}
}

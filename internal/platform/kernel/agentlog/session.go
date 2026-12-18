// Package agentlog is the shared kernel for agent sessions: the values every
// context that reads an agent's session agrees on, and the one parser for the
// two files a session is kept in — a Claude Code transcript (JSONL) and a
// Codex rollout.
//
// It is a kernel and not a context: it owns no use case, holds nothing and
// opens nothing. A caller hands it bytes and gets values back, so the agent
// context's burn and transcript pane, the workspace board's session reading
// and intake's custody all read one decoder and say one Turn. It replaced four
// decoders and three Turn types, one per context, that the old rule — no
// context shares a type with another — had forced apart; three copies of
// another program's format drift, and the drift is silent.
//
// Both formats are observations of programs cappy does not control, not
// documented interfaces. A record this package does not recognise is skipped,
// and a line that will not parse is reported in Unparsed and costs the rest of
// the file nothing — the last line of a session still being written is
// routinely half a record.
package agentlog

import (
	"strings"
	"time"
)

// Harness is the agent harness that wrote a session.
type Harness string

// The harnesses whose records have been read, not the ones planned.
const (
	HarnessClaudeCode Harness = "claude-code"
	HarnessCodex      Harness = "codex"
)

// Identity is which session a value is about: the harness that wrote it and
// the id that harness gave it. A session id alone names nothing, because two
// harnesses mint ids independently. Its JSON tags are the interchange
// schemas', so a value embedding it serialises as one that spelled the two
// fields out.
type Identity struct {
	Harness   Harness `json:"harness"`
	SessionID string  `json:"sessionId"`
}

// CaptureSource is where one capture of a session was read from.
type CaptureSource string

// CaptureLocalFile is the harness's own session file, on the machine that
// ran it: the one source a session is captured from.
const CaptureLocalFile CaptureSource = "local-file"

// Usage is the tokens a turn, or a whole session, spent. Its JSON tags are
// the interchange schema's, and its fields are in the generated type's order
// so the two convert.
type Usage struct {
	CacheReadTokens  int  `json:"cacheReadTokens"`
	CacheWriteTokens int  `json:"cacheWriteTokens"`
	InputTokens      int  `json:"inputTokens"`
	OutputTokens     int  `json:"outputTokens"`
	ReasoningTokens  *int `json:"reasoningTokens,omitempty,omitzero"`
}

// Context is everything the model was charged for holding: prompt, cache and
// completion. Cache reads dominate it in practice, and leaving them out would
// report a nearly full session as nearly empty.
func (u Usage) Context() int {
	return u.InputTokens + u.OutputTokens + u.CacheWriteTokens + u.CacheReadTokens
}

// TurnRole is who spoke a turn.
type TurnRole string

// The roles a normalised turn can carry.
const (
	TurnRoleUser      TurnRole = "user"
	TurnRoleAssistant TurnRole = "assistant"
	TurnRoleTool      TurnRole = "tool"
	TurnRoleDeveloper TurnRole = "developer"
)

// Turn is one normalised turn of a session. Its interchange form is
// schemas/agent-session-turn.schema.json, mapped by internal/intake/contract.
type Turn struct {
	// Capture is the source the turn was read from.
	Capture    CaptureSource
	Role       TurnRole
	Timestamp  time.Time
	Text       *string
	Model      *string
	ToolCalls  []ToolCall
	ToolCallID *string
	ToolName   *string
	Usage      *Usage
	// Truncated is text shorter than what the source held.
	Truncated bool
	// Failed is a tool turn whose result the harness marked an error. Only a
	// Claude Code transcript says so, and the interchange schema carries no
	// field for it: a held session's turns read back as not failed, which is
	// a deliberate absence until a reader of held turns needs the outcome.
	Failed bool
	// MessageUUID is Claude Code's record uuid, nil on a Codex turn.
	MessageUUID *string
	// RedactedBySender is a text the sender withheld: the source held a
	// placeholder, and Text is nil rather than the placeholder.
	RedactedBySender bool
}

// ToolCall is one tool an assistant turn called.
type ToolCall struct {
	ID      string
	Name    string
	Summary string
}

// InTranscript is whether a transcript draws the turn: a tool turn only
// where it failed, never its output. The calls are on the assistant turn that made them, a
// success is the turn after it, and a tool's output is not the session's
// words: a file's contents or a command's output have no business arriving
// unasked wherever a transcript is read or pasted.
func (t Turn) InTranscript() bool {
	return t.Role != TurnRoleTool || t.Failed
}

// Injected names what the harness wrote a turn as, on the operator's behalf
// and typed by nobody, empty for a turn somebody typed or the model answered:
// a developer turn, Codex's system and developer instructions, is
// "developer instructions"; a user turn opening "# AGENTS.md instructions",
// Codex's injected agreement, is "AGENTS.md instructions"; and a user turn
// that is tagged blocks alone, opening <name> and ending on a closing tag —
// Codex's <environment_context>, Claude Code's <command-name> — is the first
// block's name. A person who typed nothing but tagged blocks is read as
// injected, which costs them only a collapsed message, never its words.
func (t Turn) Injected() string {
	if t.Role == TurnRoleDeveloper {
		return "developer instructions"
	}
	if t.Role != TurnRoleUser || t.Text == nil {
		return ""
	}
	text := strings.TrimSpace(*t.Text)
	if strings.HasPrefix(text, "# AGENTS.md instructions") {
		return "AGENTS.md instructions"
	}
	rest, ok := strings.CutPrefix(text, "<")
	if !ok {
		return ""
	}
	name, _, ok := strings.Cut(rest, ">")
	if !ok || !isTagName(name) {
		return ""
	}
	last := strings.LastIndex(text, "</")
	if last < 0 || !strings.HasSuffix(text, ">") || !isTagName(text[last+2:len(text)-1]) {
		return ""
	}
	return name
}

// isTagName is a harness's tag: a lower-case letter, then letters, digits,
// hyphens and underscores.
func isTagName(name string) bool {
	if name == "" || name[0] < 'a' || name[0] > 'z' {
		return false
	}
	for _, r := range name {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' && r != '_' {
			return false
		}
	}
	return true
}

// Brief is the turn as one block of plain lines, as a pane or a chat message
// shows a session's tail: its words, then "› " and the name of each tool it
// called. A tool turn is drawn only where it failed, as "✕ " and the call's
// name, because a failure is what a reader of the tail needs and a success is
// the turn that follows it; a call's arguments are never drawn. Empty for a
// turn with nothing to show.
func (t Turn) Brief() string {
	if t.Role == TurnRoleTool {
		if !t.Failed {
			return ""
		}
		name := "tool"
		if t.ToolName != nil && *t.ToolName != "" {
			name = *t.ToolName
		}
		return "✕ " + name
	}
	var parts []string
	if t.Text != nil {
		if text := strings.TrimSpace(*t.Text); text != "" {
			parts = append(parts, text)
		}
	}
	for _, call := range t.ToolCalls {
		if call.Name != "" {
			parts = append(parts, "› "+call.Name)
		}
	}
	return strings.Join(parts, "\n")
}

// Unparsed is one line, or one whole file, that could not be read.
type Unparsed struct {
	Path string
	// Line is 1-based, and 0 for a whole file such as a meta.json.
	Line int
	Err  error
}

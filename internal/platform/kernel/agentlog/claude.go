package agentlog

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

// ToolResultLimit is how many characters of a tool result a tool turn keeps,
// the cut marked by a trailing ellipsis. 2000 holds a failing test's summary or
// a command's error in full, while one Read of a large file stays a glimpse of
// it rather than a second copy of the file inside the session's turns.
const ToolResultLimit = 2000

// summaryLimit is the turn schema's own maxLength for a tool call's summary.
const summaryLimit = 120

// primaryArguments is where a Claude Code tool call's summary is read from,
// first match wins: the arguments the corpus's tools name what they act on by.
// A tool naming none of them is summarised by its first string argument in the
// order it was written, and a tool with none by nothing.
var primaryArguments = []string{"command", "file_path", "pattern", "path", "query", "url", "skill", "description", "prompt"}

// ClaudeFile is one Claude Code transcript read: a session file, or one
// subagent's file beside it.
type ClaudeFile struct {
	// Chains is every conversation in the file in the order each first
	// appears. AgentID "" is the session's own; a record marked isSidechain
	// is its agentId's, recorded as it appears and never merged into the
	// parent's.
	Chains []ClaudeChain
	// First is the main conversation's first user record, nil where the file
	// holds none: a file Claude Code wrote only its own bookkeeping into.
	First *ClaudeFirst
	// Earliest and Latest are the first and last instants any record carried.
	Earliest, Latest time.Time
	// AITitle is Claude Code's ai-title and CustomTitle the operator's
	// custom-title, the last of each; empty where the file holds neither.
	AITitle, CustomTitle string
	Unparsed             []Unparsed
}

// ClaudeChain is one conversation's turns.
type ClaudeChain struct {
	AgentID string
	Turns   []Turn
}

// ClaudeFirst is what a session's first user record says about where it ran.
type ClaudeFirst struct {
	Version   string
	Cwd       string
	GitBranch string
	// Entrypoint is which client started the session, verbatim — "cli",
	// "sdk-cli", "claude-desktop" — empty where the record names none.
	Entrypoint string
}

// Main is the session's own turns, without its sidechains.
func (f ClaudeFile) Main() []Turn {
	for _, c := range f.Chains {
		if c.AgentID == "" {
			return c.Turns
		}
	}
	return nil
}

// ParseClaude reads a Claude Code transcript, path naming it in Unparsed.
// Only a read that fails is an error; a line that will not parse is Unparsed.
func ParseClaude(path string, r io.Reader) (ClaudeFile, error) {
	read := claudeRead{chains: map[string]*claudeChain{}}
	toolNames := map[string]string{}
	lines := bufio.NewReader(r)
	for n := 1; ; n++ {
		line, err := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if perr := read.add(line, toolNames); perr != nil {
				read.out.Unparsed = append(read.out.Unparsed, Unparsed{Path: path, Line: n, Err: perr})
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return ClaudeFile{}, fmt.Errorf("agentlog: read %s: %w", path, err)
		}
	}
	for _, id := range read.order {
		read.out.Chains = append(read.out.Chains, ClaudeChain{AgentID: id, Turns: read.chains[id].turns()})
	}
	return read.out, nil
}

// usageKey is what a line must contain to carry a usage record at all. Most
// lines in a transcript are not assistant messages, and decoding every one of
// them is the difference between a board that draws and one an operator waits
// for.
var usageKey = []byte(`"usage"`)

// maxUsageLine is how long a line ScanClaudeUsage reads may be. A pasted file
// reaches megabytes, and bufio.Scanner's default 64k would stop a whole
// session's reading at the first one.
const maxUsageLine = 16 << 20

// usageRecord is the shape ScanClaudeUsage decodes. Everything else on the
// line — the prompt, the response, the tool calls — is deliberately not: a
// reading of what was spent keeps no field a conversation could land in,
// because its answers travel into a pacing reading and a board redrawn every
// second.
type usageRecord struct {
	Timestamp string `json:"timestamp"`
	Message   struct {
		Usage *claudeUsage `json:"usage"`
	} `json:"message"`
}

// ScanClaudeUsage calls fn with every usage record in a transcript, in file
// order, at the instant the record carries — zero where it carries none or
// one that will not parse. A line that will not parse is skipped. Claude Code
// repeats a message's usage on each of its records, and this reports each:
// what it is summed into is the caller's decision.
func ScanClaudeUsage(r io.Reader, fn func(at time.Time, u Usage)) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 0, 64<<10), maxUsageLine)
	for scanner.Scan() {
		line := scanner.Bytes()
		if !bytes.Contains(line, usageKey) {
			continue
		}
		var rec usageRecord
		if err := json.Unmarshal(line, &rec); err != nil || rec.Message.Usage == nil {
			continue
		}
		at, _ := time.Parse(time.RFC3339Nano, rec.Timestamp)
		fn(at, rec.Message.Usage.usage())
	}
	return scanner.Err()
}

// claudeRecord is the part of a Claude Code record this package reads.
type claudeRecord struct {
	Type        string         `json:"type"`
	UUID        string         `json:"uuid"`
	Timestamp   string         `json:"timestamp"`
	Version     string         `json:"version"`
	Cwd         string         `json:"cwd"`
	GitBranch   string         `json:"gitBranch"`
	Entrypoint  string         `json:"entrypoint"`
	IsSidechain bool           `json:"isSidechain"`
	IsMeta      bool           `json:"isMeta"`
	AgentID     string         `json:"agentId"`
	Message     *claudeMessage `json:"message"`
	AITitle     string         `json:"aiTitle"`
	CustomTitle string         `json:"customTitle"`
}

type claudeMessage struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Content json.RawMessage `json:"content"`
	Usage   *claudeUsage    `json:"usage"`
}

type claudeUsage struct {
	InputTokens         int `json:"input_tokens"`
	OutputTokens        int `json:"output_tokens"`
	CacheReadTokens     int `json:"cache_read_input_tokens"`
	CacheCreationTokens int `json:"cache_creation_input_tokens"`
	OutputTokensDetails *struct {
		ThinkingTokens *int `json:"thinking_tokens"`
	} `json:"output_tokens_details"`
}

func (u claudeUsage) usage() Usage {
	out := Usage{
		InputTokens: u.InputTokens, OutputTokens: u.OutputTokens,
		CacheReadTokens: u.CacheReadTokens, CacheWriteTokens: u.CacheCreationTokens,
	}
	if d := u.OutputTokensDetails; d != nil && d.ThinkingTokens != nil {
		n := *d.ThinkingTokens
		out.ReasoningTokens = &n
	}
	return out
}

type claudeBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type claudeRead struct {
	out    ClaudeFile
	chains map[string]*claudeChain
	order  []string
}

// claudeChain is one conversation's turns in the order they appear, with an
// assistant message's records joined on its id: Claude Code writes a record
// per content block, each repeating the message's usage, and a parallel tool
// call's results land between them.
type claudeChain struct {
	list      []*Turn
	byMessage map[string]*Turn
}

func (c *claudeChain) turns() []Turn {
	out := make([]Turn, len(c.list))
	for i, t := range c.list {
		out[i] = *t
	}
	return out
}

func (f *claudeRead) add(line []byte, toolNames map[string]string) error {
	var r claudeRecord
	if err := json.Unmarshal(line, &r); err != nil {
		return err
	}
	var at time.Time
	if r.Timestamp != "" {
		var err error
		if at, err = time.Parse(time.RFC3339Nano, r.Timestamp); err != nil {
			return err
		}
		if f.out.Earliest.IsZero() || at.Before(f.out.Earliest) {
			f.out.Earliest = at
		}
		if at.After(f.out.Latest) {
			f.out.Latest = at
		}
	}
	switch r.Type {
	case "ai-title":
		f.out.AITitle = r.AITitle
	case "custom-title":
		f.out.CustomTitle = r.CustomTitle
	}
	if (r.Type != "user" && r.Type != "assistant") || r.Message == nil {
		return nil
	}
	key := ""
	if r.IsSidechain {
		key = r.AgentID
	}
	c, ok := f.chains[key]
	if !ok {
		c = &claudeChain{byMessage: map[string]*Turn{}}
		f.chains[key] = c
		f.order = append(f.order, key)
	}
	if r.Type == "user" {
		if f.out.First == nil && key == "" {
			f.out.First = &ClaudeFirst{Version: r.Version, Cwd: r.Cwd, GitBranch: r.GitBranch, Entrypoint: r.Entrypoint}
		}
		// A meta record is what the harness said to the model on the
		// operator's behalf — a skill's body, a command's caveat — and nobody
		// typed it.
		if r.IsMeta {
			return nil
		}
		return c.user(r.Message.Content, r.UUID, at, toolNames)
	}
	return c.assistant(r.Message, r.UUID, at, toolNames)
}

func (c *claudeChain) user(content json.RawMessage, uuid string, at time.Time, toolNames map[string]string) error {
	var text string
	if err := json.Unmarshal(content, &text); err == nil {
		if text != "" {
			c.list = append(c.list, &Turn{Capture: CaptureLocalFile, Role: TurnRoleUser, Timestamp: at, Text: &text, MessageUUID: recordID(uuid)})
		}
		return nil
	}
	var blocks []claudeBlock
	if err := json.Unmarshal(content, &blocks); err != nil {
		return err
	}
	var words []string
	for _, b := range blocks {
		switch b.Type {
		case "text":
			words = append(words, b.Text)
		case "tool_result":
			turn := &Turn{Capture: CaptureLocalFile, Role: TurnRoleTool, Timestamp: at, MessageUUID: recordID(uuid), Failed: b.IsError}
			if b.ToolUseID != "" {
				id := b.ToolUseID
				turn.ToolCallID = &id
				if name, ok := toolNames[id]; ok {
					turn.ToolName = &name
				}
			}
			if out := resultText(b.Content); out != "" {
				kept := cut(out, ToolResultLimit)
				turn.Text, turn.Truncated = &kept, kept != out
			}
			c.list = append(c.list, turn)
		}
	}
	if len(words) > 0 {
		text := strings.Join(words, "\n\n")
		c.list = append(c.list, &Turn{Capture: CaptureLocalFile, Role: TurnRoleUser, Timestamp: at, Text: &text, MessageUUID: recordID(uuid)})
	}
	return nil
}

// recordID is a record's uuid, nil where it carried none.
func recordID(uuid string) *string {
	if uuid == "" {
		return nil
	}
	return &uuid
}

// resultText is a tool result's text parts, concatenated; an image part has
// no words to keep.
func resultText(content json.RawMessage) string {
	var text string
	if err := json.Unmarshal(content, &text); err == nil {
		return text
	}
	var parts []claudeBlock
	_ = json.Unmarshal(content, &parts)
	var words []string
	for _, p := range parts {
		if p.Type == "text" {
			words = append(words, p.Text)
		}
	}
	return strings.Join(words, "\n")
}

func (c *claudeChain) assistant(m *claudeMessage, uuid string, at time.Time, toolNames map[string]string) error {
	var blocks []claudeBlock
	// A plain string is one text block; the transcript pane read it so.
	var plain string
	if err := json.Unmarshal(m.Content, &plain); err == nil {
		blocks = []claudeBlock{{Type: "text", Text: plain}}
	} else if err := json.Unmarshal(m.Content, &blocks); err != nil {
		return err
	}
	turn, joined := c.byMessage[m.ID]
	if !joined || m.ID == "" {
		turn = &Turn{Capture: CaptureLocalFile, Role: TurnRoleAssistant, Timestamp: at}
		if m.Model != "" {
			model := m.Model
			turn.Model = &model
		}
		// Counted once, off the message's first record, however many repeat it.
		if m.Usage != nil {
			u := m.Usage.usage()
			turn.Usage = &u
		}
		c.list = append(c.list, turn)
		if m.ID != "" {
			c.byMessage[m.ID] = turn
		}
	}
	// The last record joined.
	if id := recordID(uuid); id != nil {
		turn.MessageUUID = id
	}
	for _, b := range blocks {
		switch b.Type {
		case "text":
			text := b.Text
			if turn.Text != nil {
				text = *turn.Text + "\n\n" + text
			}
			turn.Text = &text
		case "tool_use":
			toolNames[b.ID] = b.Name
			turn.ToolCalls = append(turn.ToolCalls, ToolCall{ID: b.ID, Name: b.Name, Summary: summary(b.Input)})
		}
	}
	return nil
}

// summary is the first line of a call's primary argument, cut to the schema's
// 120 characters.
func summary(input json.RawMessage) string {
	var args map[string]any
	_ = json.Unmarshal(input, &args)
	for _, key := range primaryArguments {
		if s, ok := args[key].(string); ok {
			return firstLine(s)
		}
	}
	// No primary argument: the first string one as written, which a map
	// cannot say, so the object is walked by token.
	return firstLine(firstString(json.NewDecoder(bytes.NewReader(input)), ""))
}

// firstString is the first string value of the JSON object dec is at, in the
// order it was written, or notObject where dec is not at an object.
func firstString(dec *json.Decoder, notObject string) string {
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		return notObject
	}
	for dec.More() {
		if _, err := dec.Token(); err != nil {
			return ""
		}
		var v any
		if err := dec.Decode(&v); err != nil {
			return ""
		}
		if s, ok := v.(string); ok {
			return s
		}
	}
	return ""
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return cut(strings.TrimRight(s, "\r"), summaryLimit)
}

// cut keeps s to limit characters, the last one an ellipsis where it was cut.
func cut(s string, limit int) string {
	if utf8.RuneCountInString(s) <= limit {
		return s
	}
	runes := []rune(s)
	return string(runes[:limit-1]) + "…"
}

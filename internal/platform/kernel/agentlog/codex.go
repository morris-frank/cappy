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
)

// CodexFile is one Codex rollout read.
//
// Each line is an envelope of a timestamp, a type and a payload. session_meta
// gives the session's id, cwd, originator, version and git; a response_item
// is a message, a reasoning item, a tool call or a tool call's output;
// turn_context names the model; an event_msg token_count carries the running
// total a response spent. Everything else — the event_msg echoes of the same
// items, inter-agent messages, web searches, compactions — is not a turn, and
// is left out rather than guessed at.
type CodexFile struct {
	// Meta is the first session_meta record, nil where the file holds none.
	Meta     *CodexMeta
	Turns    []Turn
	Earliest time.Time
	Latest   time.Time
	// TokenCounts is every event_msg token_count, in file order: the
	// running total and the vendor's rate limits as that turn stated them.
	TokenCounts []CodexTokenCount
	Unparsed    []Unparsed
}

// CodexTokenCount is one token_count record. Total is nil where the record
// carried no usage, and RateLimits nil where it stated none — a null
// rate_limits is in the corpus.
type CodexTokenCount struct {
	At         time.Time
	Total      *CodexTokens
	RateLimits *CodexRateLimits
}

// CodexRateLimits is a token_count's rate_limits: LimitID names which limit
// it is ("codex" is the one a launch spends), and either window may be null.
type CodexRateLimits struct {
	LimitID   string       `json:"limit_id"`
	Primary   *CodexWindow `json:"primary"`
	Secondary *CodexWindow `json:"secondary"`
}

// CodexWindow is one rate-limit window as Codex states it.
type CodexWindow struct {
	UsedPercent   float64 `json:"used_percent"`
	WindowMinutes int     `json:"window_minutes"`
	ResetsAt      int64   `json:"resets_at"`
}

// CodexMeta is a session_meta record's payload, as far as cappy reads one.
type CodexMeta struct {
	ID string `json:"id"`
	// Cwd is the working directory the session ran in: Codex records it
	// inside the file rather than in its name.
	Cwd string `json:"cwd"`
	// Originator is which client ran Codex, e.g. "codex_exec" or "Codex
	// Desktop".
	Originator string `json:"originator"`
	// Source is which surface started the thread, verbatim: a string —
	// "cli", "vscode", "exec", "mcp" — or, for a thread another thread
	// spawned, an object keyed "subagent". Empty where the record has none.
	Source     json.RawMessage `json:"source"`
	CliVersion string          `json:"cli_version"`
	Git        *CodexGit       `json:"git"`
}

// CodexGit is the repository a session_meta record names; each field is empty
// where Codex did not record it.
type CodexGit struct {
	CommitHash    string `json:"commit_hash"`
	Branch        string `json:"branch"`
	RepositoryURL string `json:"repository_url"`
}

// codexHeaderScan bounds how far into a rollout ReadCodexMeta looks for the
// working directory. It is on the first line in practice; the bound is what
// stops a malformed file being read to its end.
const codexHeaderScan = 4

// ReadCodexMeta reads a rollout's head for the first payload naming a working
// directory, without reading the session after it.
func ReadCodexMeta(r io.Reader) (CodexMeta, bool) {
	scanner := bufio.NewScanner(r)
	// A session_meta record carries the whole base instruction text, which is
	// far past bufio's default limit.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for i := 0; i < codexHeaderScan && scanner.Scan(); i++ {
		var e codexEnvelope
		var m CodexMeta
		if json.Unmarshal(scanner.Bytes(), &e) != nil || json.Unmarshal(e.Payload, &m) != nil {
			continue
		}
		if m.Cwd != "" {
			return m, true
		}
	}
	return CodexMeta{}, false
}

// ParseCodex reads a Codex rollout, path naming it in Unparsed. Only a read
// that fails is an error; a line that will not parse is Unparsed.
func ParseCodex(path string, from io.Reader) (CodexFile, error) {
	r := &rollout{toolNames: map[string]string{}}
	lines := bufio.NewReader(from)
	for n := 1; ; n++ {
		line, err := lines.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			if perr := r.add(line); perr != nil {
				r.out.Unparsed = append(r.out.Unparsed, Unparsed{Path: path, Line: n, Err: perr})
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return CodexFile{}, fmt.Errorf("agentlog: read %s: %w", path, err)
		}
	}
	r.out.Turns = make([]Turn, len(r.list))
	for i, t := range r.list {
		r.out.Turns[i] = *t
	}
	return r.out, nil
}

type codexEnvelope struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
}

// codexItem is a response_item's payload, or an event_msg's or
// turn_context's, as far as this package reads one.
type codexItem struct {
	Type      string          `json:"type"`
	Role      string          `json:"role"`
	Content   json.RawMessage `json:"content"`
	Name      string          `json:"name"`
	Arguments string          `json:"arguments"`
	Input     string          `json:"input"`
	CallID    string          `json:"call_id"`
	Output    json.RawMessage `json:"output"`
	Model     string          `json:"model"`
	Info      *struct {
		Total CodexTokens `json:"total_token_usage"`
	} `json:"info"`
	RateLimits *CodexRateLimits `json:"rate_limits"`
}

type codexPart struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

// CodexTokens is a session's running total as a token_count states it; Codex
// counts cached input inside Input.
type CodexTokens struct {
	Input      int `json:"input_tokens"`
	Cached     int `json:"cached_input_tokens"`
	CacheWrite int `json:"cache_write_input_tokens"`
	Output     int `json:"output_tokens"`
	Reasoning  int `json:"reasoning_output_tokens"`
}

func (u CodexTokens) minus(v CodexTokens) CodexTokens {
	return CodexTokens{u.Input - v.Input, u.Cached - v.Cached, u.CacheWrite - v.CacheWrite, u.Output - v.Output, u.Reasoning - v.Reasoning}
}

// rollout is one file's turns as they are read. An assistant turn is every
// reasoning item, message and tool call of one response: it opens on the first
// of them and closes on anything else — a user's or developer's message, a
// tool's output, or the token_count that says the response is over.
type rollout struct {
	out       CodexFile
	list      []*Turn
	open      *Turn
	last      *Turn
	model     string
	total     CodexTokens
	toolNames map[string]string
}

func (r *rollout) add(line []byte) error {
	var e codexEnvelope
	if err := json.Unmarshal(line, &e); err != nil {
		return err
	}
	var at time.Time
	if e.Timestamp != "" {
		var err error
		if at, err = time.Parse(time.RFC3339Nano, e.Timestamp); err != nil {
			return err
		}
		if r.out.Earliest.IsZero() || at.Before(r.out.Earliest) {
			r.out.Earliest = at
		}
		if at.After(r.out.Latest) {
			r.out.Latest = at
		}
	}
	switch e.Type {
	case "session_meta":
		if r.out.Meta != nil {
			return nil
		}
		var m CodexMeta
		if err := json.Unmarshal(e.Payload, &m); err != nil {
			return err
		}
		r.out.Meta = &m
		return nil
	case "turn_context", "event_msg", "response_item":
	default:
		return nil
	}
	var it codexItem
	if err := json.Unmarshal(e.Payload, &it); err != nil {
		return err
	}
	switch e.Type {
	case "turn_context":
		r.model = it.Model
	case "event_msg":
		if it.Type != "token_count" {
			break
		}
		count := CodexTokenCount{At: at, RateLimits: it.RateLimits}
		if it.Info != nil {
			total := it.Info.Total
			count.Total = &total
			r.spent(total)
		}
		r.out.TokenCounts = append(r.out.TokenCounts, count)
	default:
		r.item(it, at)
	}
	return nil
}

func (r *rollout) item(it codexItem, at time.Time) {
	switch it.Type {
	case "message":
		text := partsText(it.Content, "\n\n")
		if it.Role == "assistant" {
			turn := r.assistant(at)
			if text != "" {
				if turn.Text != nil {
					text = *turn.Text + "\n\n" + text
				}
				turn.Text = &text
			}
			return
		}
		role := TurnRoleUser
		if it.Role == "developer" {
			role = TurnRoleDeveloper
		}
		r.append(&Turn{Capture: CaptureLocalFile, Role: role, Timestamp: at, Text: nonEmpty(text)})
	case "reasoning":
		r.assistant(at)
	case "function_call", "custom_tool_call":
		turn := r.assistant(at)
		r.toolNames[it.CallID] = it.Name
		summary := it.Input
		if it.Type == "function_call" {
			// The first string argument as written — exec_command's cmd
			// leads — or the arguments themselves where they are not an
			// object.
			summary = firstString(json.NewDecoder(strings.NewReader(it.Arguments)), it.Arguments)
		}
		turn.ToolCalls = append(turn.ToolCalls, ToolCall{ID: it.CallID, Name: it.Name, Summary: firstLine(summary)})
	case "function_call_output", "custom_tool_call_output":
		turn := &Turn{Capture: CaptureLocalFile, Role: TurnRoleTool, Timestamp: at}
		if it.CallID != "" {
			id := it.CallID
			turn.ToolCallID = &id
			if name, ok := r.toolNames[id]; ok {
				turn.ToolName = &name
			}
		}
		out := outputText(it.Output)
		turn.Text = nonEmpty(cut(out, ToolResultLimit))
		turn.Truncated = turn.Text != nil && *turn.Text != out
		r.append(turn)
	}
}

func (r *rollout) append(t *Turn) {
	r.open = nil
	r.list = append(r.list, t)
}

// assistant is the open assistant turn, opened here if none is.
func (r *rollout) assistant(at time.Time) *Turn {
	if r.open == nil {
		t := &Turn{Capture: CaptureLocalFile, Role: TurnRoleAssistant, Timestamp: at}
		if r.model != "" {
			model := r.model
			t.Model = &model
		}
		r.append(t)
		r.open, r.last = t, t
	}
	return r.open
}

// spent books what a running total says was spent since the last one on the
// latest assistant turn, and closes the response. A token_count repeating the
// total spends nothing; one before any response has no turn to book it on.
func (r *rollout) spent(total CodexTokens) {
	d := total.minus(r.total)
	r.total, r.open = total, nil
	if r.last == nil || d == (CodexTokens{}) {
		return
	}
	u := r.last.Usage
	if u == nil {
		u = &Usage{ReasoningTokens: new(int)}
		r.last.Usage = u
	}
	// Codex counts cached input inside input; the schema, as Claude Code
	// does, counts them apart.
	u.InputTokens += d.Input - d.Cached
	u.CacheReadTokens += d.Cached
	u.CacheWriteTokens += d.CacheWrite
	u.OutputTokens += d.Output
	*u.ReasoningTokens += d.Reasoning
}

// partsText is a content list's text parts, joined by sep; an image part has
// no words to keep.
func partsText(content json.RawMessage, sep string) string {
	var parts []codexPart
	_ = json.Unmarshal(content, &parts)
	var words []string
	for _, p := range parts {
		if p.Text != "" {
			words = append(words, p.Text)
		}
	}
	return strings.Join(words, sep)
}

// outputText is a tool output as either shape the corpus holds: a string, or
// a list of parts.
func outputText(output json.RawMessage) string {
	var text string
	if err := json.Unmarshal(output, &text); err == nil {
		return text
	}
	return partsText(output, "\n")
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

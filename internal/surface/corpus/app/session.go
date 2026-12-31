package app

import (
	"cmp"
	"fmt"
	"html"
	"html/template"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// sessionSource is the source an agent session is listed under.
const sessionSource = "sessions"

// SessionFacts are what a session's row says of it that only its whole note
// holds: how many turns its transcript draws and how large that is. The
// index keeps a document's lead alone, so it carries these beside it.
type SessionFacts struct {
	Turns     int  `json:"turns"`
	UserTurns *int `json:"userTurns,omitempty"`
	Bytes     int  `json:"bytes"`
	// Prompts is how many of its user turns a person typed, as userTurn
	// reads them: nil where an index counted before it was counted.
	Prompts *int `json:"prompts,omitempty"`
}

// SessionFactsOf counts a session note's turns, user turns and typed prompts and measures it.
func SessionFactsOf(markdown string) *SessionFacts {
	_, turns := readSession(withoutFrontmatter(markdown))
	typed, userTurns := 0, 0
	for _, turn := range turns {
		if turn.Role == "user" {
			userTurns++
		}
		if turn.typed() {
			typed++
		}
	}
	return &SessionFacts{Turns: len(turns), UserTurns: &userTurns, Bytes: len(markdown), Prompts: &typed}
}

// typed is whether a person typed the turn: a user turn, not blank, that
// userTurn reads no sender into.
func (t sessionTurn) typed() bool {
	if t.Role != "user" || strings.TrimSpace(t.Text) == "" {
		return false
	}
	label, _ := userTurn(t.Text)
	return label == ""
}

// Input is whether a person typed into the session, inputTyped or
// inputNone, and inputUncounted where its prompts were never counted.
func (e Entry) Input() string {
	switch {
	case e.Source != sessionSource:
		return ""
	case e.Session == nil || e.Session.Prompts == nil:
		return inputUncounted
	case *e.Session.Prompts > 0:
		return inputTyped
	}
	return inputNone
}

const (
	inputTyped     = "typed"
	inputNone      = "none"
	inputUncounted = "uncounted"
	// inputAny is the input parameter's every session, the listing's opening
	// selection cleared.
	inputAny = "any"
)

// inputWord is an Input value as the Filter menu says it.
func inputWord(value string) string {
	switch value {
	case inputTyped:
		return "Typed by a person"
	case inputNone:
		return "No typed prompt"
	case inputUncounted:
		return "Not counted"
	}
	return value
}

// sessionTurn is one turn as publish's session note writes it: a heading
// "## role[ tool][ failed][ · stamp]", its words, and the tools it called as
// a closing list of "- `Name` summary".
type sessionTurn struct {
	Role, Tool string
	Failed     bool
	At         time.Time
	Text       string
	Calls      []sessionCall
}

type sessionCall struct{ Name, Summary string }

// turnHeading is a turn's heading and nothing a turn's words could hold: a
// role publish writes, then only what it writes after one. A "## " the
// agent itself wrote stays in its turn's words.
var turnHeading = regexp.MustCompile(`^## (user|assistant|tool|developer)(?: (\S+?))?( failed)?(?: · (\d{4}-\d\d-\d\d \d\d:\d\d:\d\d \S+))?$`)

var callLine = regexp.MustCompile("^- `([^`]+)`(?: (.*))?$")

// readSession is a session note's body as the italic notes before its first
// turn and its turns.
func readSession(body string) (string, []sessionTurn) {
	var lead []string
	var turns []sessionTurn
	var words []string
	flush := func() {
		if len(turns) > 0 {
			turns[len(turns)-1].Text, turns[len(turns)-1].Calls = splitCalls(words)
		}
		words = nil
	}
	for _, line := range strings.Split(body, "\n") {
		match := turnHeading.FindStringSubmatch(line)
		switch {
		case match != nil:
			flush()
			turn := sessionTurn{Role: match[1], Tool: match[2], Failed: match[3] != ""}
			if match[4] != "" {
				turn.At, _ = time.Parse("2006-01-02 15:04:05 MST", match[4])
			}
			turns = append(turns, turn)
		case len(turns) > 0:
			words = append(words, line)
		case !strings.HasPrefix(line, "# ") && !strings.HasPrefix(line, "<!-- mario:"):
			lead = append(lead, line)
		}
	}
	flush()
	return strings.TrimSpace(strings.Join(lead, "\n")), turns
}

// splitCalls is a turn's words without the fence that closes the note, and
// the tool calls listed at their end.
func splitCalls(lines []string) (string, []sessionCall) {
	for len(lines) > 0 {
		last := strings.TrimSpace(lines[len(lines)-1])
		if last != "" && !strings.HasPrefix(last, "<!-- mario:") {
			break
		}
		lines = lines[:len(lines)-1]
	}
	end := len(lines)
	for end > 0 && callLine.MatchString(lines[end-1]) {
		end--
	}
	var calls []sessionCall
	for _, line := range lines[end:] {
		match := callLine.FindStringSubmatch(line)
		calls = append(calls, sessionCall{Name: match[1], Summary: match[2]})
	}
	return strings.TrimSpace(strings.Join(lines[:end], "\n")), calls
}

// sessionView is a session's page: its facts for the aside and its turns.
// Brand is the mark of the harness's maker, "openai" or "anthropic", "" for
// a harness cappy knows no mark of.
type sessionView struct {
	// Started is when it began, Duration how long it ran, "" where unknown.
	Started  time.Time
	Duration string
	// Running is a session sent while it ran: its note records no end.
	Running              bool
	Size                 string
	Agent, Brand, Models string
	Repository, Branch   string
	Remote               string
	ID, Resume           string
	Owner                string
	TurnCount            int
	// PromptCount is how many of its turns a person typed (sessionTurn.typed).
	PromptCount int
	Turns       []shownTurn
	Lead        template.HTML
}

// shownTurn is one turn as the page draws it. Class is what the sheet
// draws it as: "person" for words somebody typed, "agent" for a turn the
// harness, another agent or a tool wrote in the user's place, else its role.
// Folded is a turn nobody typed, closed until opened; Parts are the turns a
// run of them folded together, each under its own head. Picked is a Slack
// thread's message its note was captured for, which the page scrolls to.
// More is an answer continuing the same answerer's previous one, drawn
// without its name so a run reads as one reply.
type shownTurn struct {
	Role, Class, Who, Brand, Stamp, Clock string
	Folded, Picked, More                  bool
	HTML                                  template.HTML
	Calls                                 []sessionCall
	Parts                                 []shownTurn
}

// sessionProperties are a session's own rows of its aside, none for a
// session that could not be read, in the order a reader asks: what ran
// (source, agent, model), where and whose (repository, owner), which (its
// id), when and how long, then its measures. Its repository and branch are
// one row, linked to the branch on GitHub where the repository names it
// there; its id sits beside a link to every session; its owner links to the
// sessions they ran.
func sessionProperties(s *sessionView) []property {
	if s == nil {
		return nil
	}
	rows := []property{{Key: "source", Draw: "source"}, {Key: "agent", Label: "Agent", Draw: "agent"}}
	if s.Models != "" {
		rows = append(rows, property{Key: "model", Label: "Model", Draw: "link", Value: s.Models})
	}
	if where := strings.Trim(s.Repository+" @ "+s.Branch, " @"); where != "" {
		rows = append(rows, property{Key: "repository", Label: "Repository", Draw: "link", Value: where, Href: githubTree(cmp.Or(s.Remote, s.Repository), s.Branch)})
	}
	if s.Owner != "" {
		rows = append(rows, property{Key: "owner", Label: "Owner", Draw: "link", Value: s.Owner, Href: "/" + sessionSource + "?" + url.Values{"participant": {s.Owner}}.Encode()})
	}
	if s.ID != "" {
		rows = append(rows, property{Key: "session", Label: "Session", Draw: "id", Value: s.ID})
	}
	if !s.Started.IsZero() {
		rows = append(rows, property{Key: "date", Label: "Date", Draw: "session-date"})
	}
	if s.Running {
		rows = append(rows, property{Key: "status", Label: "Status", Value: "Running when last sent"})
	}
	if s.Duration != "" {
		rows = append(rows, property{Key: "duration", Label: "Duration", Draw: "num", Value: s.Duration})
	}
	rows = append(rows, property{Key: "turns", Label: "Turns", Draw: "num", Value: strconv.Itoa(s.TurnCount)},
		property{Key: "prompts", Label: "Prompts", Draw: "num", Value: strconv.Itoa(s.PromptCount)},
		property{Key: "size", Label: "Size", Draw: "num", Value: s.Size})
	return rows
}

// sessionViewOf is the session's view; listed, what the reader may read,
// names its owner where meetings pair a name with the owner's address.
func sessionViewOf(fields []field, body string, size int, listed []Entry) (*sessionView, error) {
	value := func(name string) string { return frontmatterValue(fields, name) }
	started, _ := time.Parse(time.RFC3339, value("startedAt"))
	ended, _ := time.Parse(time.RFC3339, value("endedAt"))
	harness, id := value("agent"), value("sessionId")
	models := modelNames(value("model"))
	// A turn names no model, so its head names the session's only where the
	// session answered under one.
	answerer := agentName(harness)
	if len(models) == 1 {
		answerer = models[0]
	}
	view := &sessionView{
		Started: started, Duration: duration(started, ended), Running: !started.IsZero() && ended.IsZero(), Size: byteSize(size),
		Agent: harnessName(harness), Brand: brandOf(harness), Models: strings.Join(models, ", "),
		Repository: value("repository"), Remote: value("remote"), Branch: value("branch"),
		ID: id, Resume: resumeCommand(harness, id, value("cwd")), Owner: value("owner"),
	}
	lead, turns := readSession(body)
	view.TurnCount = len(turns)
	var err error
	if view.Lead, err = convert(lead); err != nil {
		return nil, err
	}
	owner, _ := nameByAddress(view.Owner, "", listed)
	var shown []shownTurn
	for _, turn := range turns {
		if turn.typed() {
			view.PromptCount++
		}
		one := shownTurn{Role: turn.Role, Class: turn.Role, Calls: turn.Calls}
		typed := ""
		switch turn.Role {
		case "user":
			// A prompt somebody typed is the owner's, named as meetings name
			// the note's address (withNames), else by the address itself.
			one.Class, one.Who = "person", cmp.Or(owner, view.Owner, "User")
			var label string
			if label, typed = userTurn(turn.Text); label != "" {
				one.Class, one.Who, one.Folded = "agent", label, true
			}
		case "assistant":
			one.Who, one.Brand = answerer, view.Brand
		case "tool":
			one.Who = strings.Join(strings.Fields("Tool "+turn.Tool), " ")
			if turn.Failed {
				one.Who += " failed"
			}
		default:
			one.Class, one.Who, one.Folded = "agent", instructions, true
		}
		if !turn.At.IsZero() {
			one.Stamp, one.Clock = turn.At.UTC().Format(time.RFC3339), turn.At.UTC().Format("15:04")
		}
		if typed != "" {
			one.HTML = template.HTML("<p><code>" + html.EscapeString(typed) + "</code></p>")
		} else if one.HTML, err = convert(turn.Text); err != nil {
			return nil, err
		}
		shown = append(shown, one)
	}
	datedClocks(shown)
	view.Turns = foldRuns(shown)
	return view, nil
}

// foldRuns draws a run of turns nobody typed as one fold, "N instructions"
// where the harness wrote them all and "N agent messages" otherwise, each
// kept under its own head inside, and a run of assistant turns that only
// called tools as one turn listing every call, each run under its first
// turn's head.
func foldRuns(turns []shownTurn) []shownTurn {
	var out []shownTurn
	for _, turn := range turns {
		if n := len(out); n > 0 {
			last := &out[n-1]
			switch {
			case turn.Folded && last.Folded:
				if last.Parts == nil {
					last.Parts = []shownTurn{*last}
				}
				last.Parts = append(last.Parts, turn)
				last.Who = fmt.Sprintf("%d agent messages", len(last.Parts))
				if allInstructions(last.Parts) {
					last.Who = fmt.Sprintf("%d instructions", len(last.Parts))
				}
				continue
			case onlyCalls(turn) && onlyCalls(*last):
				last.Calls = append(last.Calls, turn.Calls...)
				continue
			case turn.Role == "assistant" && last.Role == "assistant" && turn.Who == last.Who:
				turn.More = true
			}
		}
		out = append(out, turn)
	}
	return out
}

func allInstructions(parts []shownTurn) bool {
	for _, part := range parts {
		if part.Who != instructions {
			return false
		}
	}
	return true
}

// instructions heads a turn the harness wrote for its agent to read: Codex's
// developer turns, an injected AGENTS.md, and a user turn of tagged blocks
// of no kind userTurn names.
const instructions = "Instructions"

var (
	tagAttribute = regexp.MustCompile(`\b(teammate_id|from|summary)="([^"]*)"`)
	jsonType     = regexp.MustCompile(`^\{"type":"([a-z_]+)"`)
)

// userTurn reads a user turn's words for who wrote them when the person at
// the keyboard did not: the label its fold is headed by, empty for words
// somebody typed. A slash command or shell command the person typed is
// theirs, said back as typed, and so is what they pasted. Each case is a marker Claude Code or Codex
// writes at the turn's start; a person who opens a prompt with one is read
// as the harness, which costs them only a collapsed message, never its words.
func userTurn(text string) (label, typed string) {
	text = strings.TrimSpace(text)
	if rest, ok := strings.CutPrefix(text, "Another Claude session sent a message:"); ok {
		if label, _ = userTurn(rest); label == "" || label == instructions {
			label = "another session"
		}
		return label, ""
	}
	opens := func(markers ...string) bool {
		for _, marker := range markers {
			if strings.HasPrefix(text, marker) {
				return true
			}
		}
		return false
	}
	switch {
	case opens("<teammate-message", "<cross-session-message"):
		return agentMessage(text), ""
	case opens("<agent-message"):
		if strings.Contains(text, "[Subagent hand-back]") {
			return "subagent · hand-back", ""
		}
		return agentMessage(text), ""
	case opens("<task-notification>"):
		if status := between(text, "<status>", "</status>"); status != "" {
			return "task · " + status, ""
		}
		return "task notification", ""
	case opens("[SYSTEM NOTIFICATION"):
		return "system notification", ""
	case opens("This session is being continued from a previous conversation"):
		return "compaction summary", ""
	case opens("[Request interrupted by user", "<turn_aborted>"):
		return "interrupted", ""
	case opens("<system-reminder>"):
		return "system reminder", ""
	case opens("Base directory for this skill:"):
		return "skill expansion", ""
	case opens("<local-command-stdout>", "<local-command-stderr>", "<local-command-caveat>", "<bash-stdout>", "<bash-stderr>"):
		return "command output", ""
	case opens("<command-"):
		if name := between(text, "<command-name>", "</command-name>"); name != "" {
			return "", strings.TrimSpace(name + " " + between(text, "<command-args>", "</command-args>"))
		}
	case opens("<bash-input>"):
		return "", "! " + between(text, "<bash-input>", "</bash-input>")
	case opens("<pasted_content"):
		return "", ""
	}
	if opens("<", "# AGENTS.md") {
		return instructions, ""
	}
	return "", ""
}

// agentMessage is another agent's message headed by its sender and what it
// said: a status it sent as JSON, "idle" for the notice a teammate sends
// after each of its turns, or else the summary it gave.
func agentMessage(text string) string {
	open, body, _ := strings.Cut(text, ">")
	sender, what := "agent", "message"
	for _, attribute := range tagAttribute.FindAllStringSubmatch(open, -1) {
		switch value := strings.TrimSpace(attribute[2]); {
		case value == "":
		case attribute[1] == "summary":
			what = value
		default:
			sender = value
		}
	}
	if match := jsonType.FindStringSubmatch(strings.TrimSpace(body)); match != nil {
		what = strings.ReplaceAll(strings.TrimSuffix(match[1], "_notification"), "_", " ")
	}
	return sender + " · " + what
}

// between is the trimmed text between the first open and the close after it.
func between(text, open, close string) string {
	_, rest, ok := strings.Cut(text, open)
	if !ok {
		return ""
	}
	inner, _, _ := strings.Cut(rest, close)
	return strings.TrimSpace(inner)
}

func onlyCalls(turn shownTurn) bool {
	return turn.Role == "assistant" && turn.HTML == "" && len(turn.Calls) > 0
}

// harnessName is the harness as its maker names the product: OpenAI ships
// Codex under ChatGPT's name and mark, so the page does too.
func harnessName(harness string) string {
	switch harness {
	case "claude-code":
		return "Claude Code"
	case "codex":
		return "ChatGPT Codex"
	}
	return agentName(harness)
}

func brandOf(harness string) string {
	switch harness {
	case "claude-code":
		return "anthropic"
	case "codex":
		return "openai"
	}
	return ""
}

// modelNames are frontmatter's "; "-joined model ids, each by modelName.
func modelNames(ids string) []string {
	var names []string
	for _, id := range strings.Split(ids, "; ") {
		if id != "" {
			names = append(names, modelName(id))
		}
	}
	return names
}

// modelName is a model id as its maker writes it: "gpt-6.2-sol" is
// "GPT-6.2 Sol", "claude-opus-5-5" "Claude Opus 5.5"; an id of any other
// shape is drawn as held.
func modelName(id string) string {
	parts := strings.Split(id, "-")
	var words []string
	switch {
	case parts[0] == "gpt" && len(parts) > 1:
		words, parts = []string{"GPT-" + parts[1]}, parts[2:]
	case parts[0] != "claude":
		return id
	}
	for _, part := range parts {
		n := len(words)
		switch {
		case part == "", isDigits(part) && len(part) >= 8: // a snapshot's date
		case isDigits(part) && n > 0 && isDigits(strings.ReplaceAll(words[n-1], ".", "")):
			words[n-1] += "." + part
		default:
			words = append(words, strings.ToUpper(part[:1])+part[1:])
		}
	}
	return strings.Join(words, " ")
}

func isDigits(s string) bool { return s != "" && strings.Trim(s, "0123456789") == "" }

// resumeCommand is the command reopening a session in its harness: a guess,
// failing where the harness no longer holds it, "" for a harness cappy
// knows none of. Claude Code finds a session only from the directory it ran
// in, so its command first changes there where the note records one; Codex
// finds one from anywhere.
func resumeCommand(harness, id, cwd string) string {
	switch {
	case id == "":
	case harness == "codex":
		return "codex resume " + id
	case harness == "claude-code" && cwd != "":
		return "cd " + shellWord(cwd) + " && claude --resume " + id
	case harness == "claude-code":
		return "claude --resume " + id
	}
	return ""
}

// shellWord is s as one shell word, single-quoted where it holds anything
// but a path's plain characters.
func shellWord(s string) string {
	if strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789/._-~") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// agentName is the harness as a turn's head names its answerer.
func agentName(harness string) string {
	switch harness {
	case "claude-code":
		return "Claude"
	case "codex":
		return "ChatGPT"
	case "":
		return "Agent"
	}
	return harness
}

// duration is how long a session ran, "" where its start or end is unknown.
func duration(started, ended time.Time) string {
	if started.IsZero() || ended.IsZero() || ended.Before(started) {
		return ""
	}
	switch d := ended.Sub(started).Truncate(time.Minute); {
	case d < time.Minute:
		return "under a minute"
	case d < time.Hour:
		return fmt.Sprintf("%d min", int(d.Minutes()))
	default:
		return fmt.Sprintf("%d h %d min", int(d.Hours()), int(d.Minutes())%60)
	}
}

func byteSize(n int) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%d KB", n>>10)
	}
	return fmt.Sprintf("%d B", n)
}

// sessionMeta is a session's row meta: its turns, "" where they were never
// counted (unknown is not zero); its size and how long it ran are its page's.
func (e Entry) sessionMeta() string {
	switch {
	case e.Session == nil:
		return ""
	case e.Session.Turns == 1:
		return "1 turn"
	}
	return fmt.Sprintf("%d turns", e.Session.Turns)
}

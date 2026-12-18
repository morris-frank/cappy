package app

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// Session is one agent session as its note states it: the facts a reader of
// it knew, and its turns. A fact nobody knew is left zero and its line
// omitted, never guessed, so a session two readers know alike is one note.
//
// It is publish's because it was drawn by three binaries no one context
// reached; since serve --operator's /session was cut, its callers are chat's
// /transcript in cappy-worker and the sessions tab in cappy and cappy-worker, both
// agentrun/app's readers. Its turns are the shared kernel's, so this is the
// one place they meet; it replaced three hand-built markdowns, one per
// caller, that agreed about nothing.
type Session struct {
	agentlog.Identity
	Title string
	// TitleInferred is a Title cappy predicted, which the note says is its
	// reading rather than a title the session's agent recorded.
	TitleInferred bool
	// Repository is where the session ran, as its reader names it.
	Repository string
	// Remote is the repository's origin URL, verbatim, where its reader knew
	// one: what a reader links the repository to.
	Remote string
	// Cwd is the directory the session ran in, where its harness recorded
	// one: Claude Code resumes a session only from there.
	Cwd       string
	Branch    string
	StartedAt time.Time
	// EndedAt is zero for a session still running or one that recorded no end.
	EndedAt time.Time
	// Outcome is the run log's word for the launch, runlog/app's OutcomeWord,
	// empty where no launch recorded one.
	Outcome string
	// Owner is who the session ran for: a run's member.
	Owner string
	// Tags are the session's tags, each named with its claim: an operator's
	// assertion, or a model's inference naming the model. A reader that
	// knows none leaves it empty, and the note writes no tags key.
	Tags  []SessionTag
	Turns []agentlog.Turn
	// Unreadable is why the turns could not be read, said under the heading.
	Unreadable string
}

// SessionTag is one tag as a session note states it. Claim is "asserted" or
// "inferred", never merged; Model is an inference's, empty where none was
// named. The note writes each as a mapping, not as Obsidian's bare tag list,
// because a bare name would drop the claim, and the claim is the point.
type SessionTag struct {
	Name, Claim, Model string
}

// sessionVocabulary is every frontmatter key a session note may write.
var sessionVocabulary = []string{
	"title", "sessionId", "agent", "model", "repository", "remote", "cwd", "branch",
	"startedAt", "endedAt", "outcome", "owner", "tags",
}

// RenderSession is session's note, sealed and fenced as every note cappy
// writes. Its provenance is derived and names no tool or version: the three
// binaries drawing it would otherwise write three notes of one session.
func RenderSession(session Session) string { return Render(SessionNote(session)) }

// SessionNote is session as a note, for a caller that publishes or updates it.
func SessionNote(session Session) Note {
	return Note{
		Type:       TypeNote,
		Vocabulary: sessionVocabulary,
		Fields: []okf.Field{
			okf.Text("title", sessionTitle(session.Title)),
			okf.Text("sessionId", session.SessionID),
			okf.Verbatim("agent", string(session.Harness)),
			okf.List("model", sessionModels(session.Turns)),
			okf.Text("repository", session.Repository),
			okf.Text("remote", session.Remote),
			okf.Text("cwd", session.Cwd),
			okf.Text("branch", session.Branch),
			okf.Verbatim("startedAt", instant(session.StartedAt)),
			okf.Verbatim("endedAt", instant(session.EndedAt)),
			okf.Text("outcome", session.Outcome),
			okf.Text("owner", session.Owner),
			sessionTags(session.Tags),
		},
		Body:       sessionBody(session),
		Provenance: provenance.Block{Claim: provenance.Derived},
	}
}

// sessionTags is the tags key: one record per tag, its name, its claim and
// an inference's model; none at all writes no key.
func sessionTags(tags []SessionTag) okf.Field {
	records := make([][]okf.Field, 0, len(tags))
	for _, tag := range tags {
		records = append(records, []okf.Field{
			okf.Text("name", tag.Name), okf.Verbatim("claim", tag.Claim), okf.Text("model", tag.Model),
		})
	}
	return okf.Records("tags", records)
}

func instant(at time.Time) string {
	if at.IsZero() {
		return ""
	}
	return at.UTC().Format(time.RFC3339)
}

func sessionTitle(title string) string { return strings.Join(strings.Fields(title), " ") }

// sessionModels is each model the session's turns name, in the order each
// first answered: a session can change model, and its last is not its only.
func sessionModels(turns []agentlog.Turn) []string {
	var models []string
	for _, turn := range turns {
		if turn.Model != nil && *turn.Model != "" && !slices.Contains(models, *turn.Model) {
			models = append(models, *turn.Model)
		}
	}
	return models
}

// sessionStamp is every instant the body prints: absolute, because a note is
// read wherever it is pasted, on whatever day.
const sessionStamp = "2006-01-02 15:04:05 MST"

// sessionBody is the heading, then each turn under who took it and when:
// those agentlog.Turn.InTranscript draws, since this note goes to a chat and
// a clipboard.
func sessionBody(session Session) string {
	var b strings.Builder
	heading := sessionTitle(session.Title)
	switch {
	case heading != "":
	case session.SessionID != "":
		heading = "Session " + session.SessionID
	default:
		heading = "Agent session"
	}
	b.WriteString("# " + heading + "\n")
	if session.TitleInferred && sessionTitle(session.Title) != "" {
		b.WriteString("\n_title inferred: mario's reading of the session's opening, not a title its agent recorded_\n")
	}
	if session.Unreadable != "" {
		fmt.Fprintf(&b, "\n_the session could not be read: %s_\n", session.Unreadable)
	}
	for _, turn := range session.Turns {
		if !turn.InTranscript() {
			continue
		}
		sessionTurn(&b, turn)
	}
	return b.String()
}

func sessionTurn(b *strings.Builder, turn agentlog.Turn) {
	heading := string(turn.Role)
	if turn.ToolName != nil && *turn.ToolName != "" {
		heading += " " + *turn.ToolName
	}
	if turn.Role == agentlog.TurnRoleTool {
		heading += " failed"
	}
	if !turn.Timestamp.IsZero() {
		heading += " · " + turn.Timestamp.UTC().Format(sessionStamp)
	}
	fmt.Fprintf(b, "\n## %s\n", heading)
	if turn.Role == agentlog.TurnRoleTool {
		return
	}

	text := ""
	if turn.Text != nil {
		text = strings.TrimSpace(*turn.Text)
	}
	if text != "" {
		fmt.Fprintf(b, "\n%s\n", text)
	}
	if len(turn.ToolCalls) > 0 {
		b.WriteString("\n")
	}
	for _, call := range turn.ToolCalls {
		line := "`" + call.Name + "`"
		if summary := strings.Join(strings.Fields(call.Summary), " "); summary != "" {
			line += " " + summary
		}
		fmt.Fprintf(b, "- %s\n", line)
	}
	if text == "" && len(turn.ToolCalls) == 0 {
		b.WriteString("\n_no words in this turn_\n")
	}
	if turn.Truncated {
		b.WriteString("\n_cut short of what its source held_\n")
	}
}

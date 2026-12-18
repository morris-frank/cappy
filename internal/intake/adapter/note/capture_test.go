package note_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/note"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/okf"
	publish "github.com/morris-frank/cappy/internal/publish/app"
)

// slackMessage is one Slack capture in a thread of n, its own message second.
func slackMessage(n int) domain.CaptureRow {
	row := domain.CaptureRow{
		Key: "intake/slack/reply/1",
		Intake: domain.Intake{
			Source:     domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C0TRIALS/messages/3"},
			CapturedAt: time.Date(2026, 8, 9, 0, 0, 0, 0, time.UTC),
			Artifact: domain.CapturedArtifact{
				Ref: artifact.Ref{Kind: "message", Location: "/data/slack/channels/C0TRIALS/messages/3", MediaType: "application/json"},
			},
			Association: domain.Association{
				SeriesKey:           "C0TRIALS",
				SourceURL:           "https://acme.slack.com/archives/C0TRIALS/p1",
				OccurredAt:          time.Date(2026, 8, 6, 9, 30, 0, 0, time.UTC),
				OccurredAtSource:    domain.DateSourceProvided,
				OccurredAtPrecision: domain.DatePrecisionDateTime,
				Participants:        []domain.Participant{{DisplayName: "Alan Turing"}},
			},
		},
	}
	for i := range n {
		row.Thread = append(row.Thread, domain.Message{
			Key: fmt.Sprintf("intake/slack/reply/%d", i), Author: fmt.Sprintf("author%d", i),
			At:   time.Date(2026, 8, 4, 9, 30+i, 0, 0, time.UTC),
			Text: fmt.Sprintf("message number %d of the thread", i),
		})
	}
	return row
}

func inOrder(t *testing.T, got string, want ...string) {
	t.Helper()
	at := 0
	for _, part := range want {
		i := strings.Index(got[at:], part)
		if i < 0 {
			t.Fatalf("the markdown is missing %q after offset %d:\n%s", part, at, got)
		}
		at += i + len(part)
	}
}

// A conversation is one publish note: its envelope as frontmatter, then
// inside the fence its own message and the rest of its thread in the order
// written, every instant absolute, and no bullet header.
func TestAConversationIsAPublishNoteOfItsEnvelopeAndItsThread(t *testing.T) {
	t.Parallel()
	got := note.CaptureNote(slackMessage(3), domain.SlackNames{})
	inOrder(t, got,
		"---\ntype: note\n",
		"title: \"slack/channels/C0TRIALS/messages/3\"\n",
		"date: 2026-08-06\n",
		"occurredAt: 2026-08-06T09:30:00Z\n",
		"dateSource: \"source-provided\"\n",
		"capturedAt: 2026-08-09T00:00:00Z\n",
		"sourceKind: \"slack\"\n",
		"locator: \"slack/channels/C0TRIALS/messages/3\"\n",
		"sourceUrl: \"https://acme.slack.com/archives/C0TRIALS/p1\"\n",
		"participants:\n  - \"Alan Turing\"\n",
		"channel: \"C0TRIALS\"\n",
		"threadHeld: 3\n",
		"marioClaim: derived\n",
		"marioNote: ",
		okf.BeginFence+"\n# slack/channels/C0TRIALS/messages/3\n",
		"## author1, 2026-08-04 09:31:00 UTC\n\nmessage number 1 of the thread\n",
		"## The thread, 3 messages held\n",
		"### author0, 2026-08-04 09:30:00 UTC\n\nmessage number 0 of the thread\n",
		"### author2, 2026-08-04 09:32:00 UTC\n\nmessage number 2 of the thread\n",
		okf.EndFence+"\n",
	)
	if strings.Contains(got, "- **") {
		t.Errorf("the note keeps a bullet header:\n%s", got)
	}
	if !publish.Intact(got, []string{
		"title", "date", "occurredAt", "dateSource", "datePrecision", "capturedAt",
		"sourceKind", "locator", "sourceUrl", "participants", "channel", "seriesKey", "threadHeld",
	}) {
		t.Errorf("the note's seal does not hold over its territory:\n%s", got)
	}
}

// A Slack thread states how many of its messages cappy holds, which is never
// its true size; a capture with no words states none.
func TestASlackConversationStatesTheMessagesHeldOfItsThread(t *testing.T) {
	t.Parallel()
	if got := okf.Value(note.CaptureNote(slackMessage(1), domain.SlackNames{}), "threadHeld"); got != "1" {
		t.Errorf("a thread of one states %q held, want 1", got)
	}
	if got := note.CaptureNote(slackMessage(0), domain.SlackNames{}); strings.Contains(got, "threadHeld") {
		t.Errorf("a capture with no words states a count:\n%s", got)
	}
}

// Slack's directory names a channel and a sender beside their ids; an id it
// lacks is the id alone.
func TestAConversationNamesSlackIdsBesideTheirDirectoryNames(t *testing.T) {
	t.Parallel()
	row := slackMessage(3)
	row.Thread[1].Handle = "U0ALAN"
	row.Thread[2].Handle = "U0UNKNOWN"
	names := domain.SlackNames{Channels: map[string]string{"C0TRIALS": "trials"}, Users: map[string]string{"U0ALAN": "Alan Turing"}}
	got := note.CaptureNote(row, names)
	for _, want := range []string{"channel: \"#trials (C0TRIALS)\"\n", "## Alan Turing (U0ALAN), ", "### author2, "} {
		if !strings.Contains(got, want) {
			t.Errorf("the note is missing %q:\n%s", want, got)
		}
	}
}

// A capture no source dated states only when cappy took custody, never as
// the day it occurred.
func TestAnUndatedConversationStatesOnlyItsCustody(t *testing.T) {
	t.Parallel()
	row := slackMessage(1)
	row.Intake.Association.OccurredAt = time.Time{}
	got := note.CaptureNote(row, domain.SlackNames{})
	if okf.Value(got, "date") != "" || okf.Value(got, "occurredAt") != "" || okf.Value(got, "capturedAt") != "2026-08-09T00:00:00Z" {
		t.Errorf("an undated capture claims a day:\n%s", got)
	}
}

// A capture with no words says where its bytes are, or why they would not read.
func TestAWordlessConversationSaysWhereItsBytesAre(t *testing.T) {
	t.Parallel()
	row := slackMessage(0)
	if got := note.CaptureNote(row, domain.SlackNames{}); !strings.Contains(got, "no source wrote a summary") ||
		!strings.Contains(got, "application/json at /data/slack/channels/C0TRIALS/messages/3") {
		t.Errorf("a wordless capture does not say where it is held:\n%s", got)
	}
	row.Unread = "object not found"
	if got := note.CaptureNote(row, domain.SlackNames{}); !strings.Contains(got, "would not read: object not found") {
		t.Errorf("an unreadable capture does not say why:\n%s", got)
	}
}

// A wordless capture's body is its summary, if a source wrote one, then the
// stated absence naming where its bytes are, byte for byte, the seal included.
func TestAWordlessConversationRendersByteForByte(t *testing.T) {
	t.Parallel()
	frontmatter := func(seal string) string {
		return "---\ntype: note\ntitle: \"slack/channels/C0TRIALS/messages/3\"\ndate: 2026-08-06\n" +
			"occurredAt: 2026-08-06T09:30:00Z\ndateSource: \"source-provided\"\ndatePrecision: \"datetime\"\n" +
			"capturedAt: 2026-08-09T00:00:00Z\nsourceKind: \"slack\"\nlocator: \"slack/channels/C0TRIALS/messages/3\"\n" +
			"sourceUrl: \"https://acme.slack.com/archives/C0TRIALS/p1\"\nparticipants:\n  - \"Alan Turing\"\n" +
			"channel: \"C0TRIALS\"\nmarioClaim: derived\nmarioNote: \"sha256:" + seal + "\"\n---\n\n" +
			okf.BeginFence + "\n# slack/channels/C0TRIALS/messages/3\n\n"
	}
	row := slackMessage(0)
	want := frontmatter("c3574beb8a7e60d9ba9bd167662ffb6299a1133a1e7c8efcb01c4292a2996226") +
		"no source wrote a summary of this one, and mario has no words for it. mario holds application/json at /data/slack/channels/C0TRIALS/messages/3.\n" +
		okf.EndFence + "\n"
	if got := note.CaptureNote(row, domain.SlackNames{}); got != want {
		t.Errorf("a wordless capture renders\n%q\nwant\n%q", got, want)
	}
	row.Intake.Association.Summary = "A  summary\nof it."
	row.Unread = "object not found"
	want = frontmatter("8aa54ae515ed1159670dbb10e4ca77808f001f55622f9698f4fc86d41b48015e") +
		"A summary of it.\n\nmario holds application/json at /data/slack/channels/C0TRIALS/messages/3, and its bytes would not read: object not found\n" +
		okf.EndFence + "\n"
	if got := note.CaptureNote(row, domain.SlackNames{}); got != want {
		t.Errorf("an unreadable, summarised capture renders\n%q\nwant\n%q", got, want)
	}
}

// A document whose projection is a sealed note is that note, unchanged; one
// in a shape from before notes is its text under the capture's frontmatter.
func TestADocumentIsItsProjectionNoteUnchanged(t *testing.T) {
	t.Parallel()
	row := slackMessage(0)
	row.Intake.Source.Kind = domain.SourceKindLink
	held := publish.Render(publish.Note{Vocabulary: []string{"title"}, Fields: []okf.Field{okf.Text("title", "Soil")}, Body: "Roots.\n"})
	row.Projection = held
	if got := note.CaptureNote(row, domain.SlackNames{}); got != held {
		t.Errorf("a held note is served as\n%s\nwant it unchanged\n%s", got, held)
	}
	row.Projection = "Roots and microbes.\n"
	got := note.CaptureNote(row, domain.SlackNames{})
	if region, _ := okf.Region(got); okf.Value(got, "sourceKind") != "link" || !strings.Contains(region, "\nRoots and microbes.\n") {
		t.Errorf("an older projection is not its text under the capture's note:\n%s", got)
	}
}

package main

import (
	"testing"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The listing keeps a captured message's lead alone (corpusapp.Lead), and
// its sender survives it: the row names it without sentBy.
func TestTheServeIndexKeepsAMessagesSender(t *testing.T) {
	at := time.Date(2026, 8, 6, 9, 30, 0, 0, time.UTC)
	row := intakedomain.CaptureRow{Key: "k1", Intake: intakedomain.Intake{
		Source:      intakedomain.Source{Kind: intakedomain.SourceKindHubSpot, Locator: "conversations/threads/1/messages/2"},
		Artifact:    intakedomain.CapturedArtifact{Ref: artifact.Ref{Kind: "message", MediaType: "application/json"}},
		Association: intakedomain.Association{SeriesKey: "1", OccurredAt: at, Participants: []intakedomain.Participant{{DisplayName: "Jonas Weber", Role: "sender"}}},
	}, Thread: []intakedomain.Message{{Key: "k1", Author: "Jonas Weber", At: at, Text: "Hallo zusammen"}}}
	held := indexConversation(row, intakedomain.SlackNames{}).Document
	held.Markdown = corpusapp.Lead(held.Markdown)
	if got := corpusDocument(held).Entry().From; got != "Jonas Weber" {
		t.Errorf("the indexed lead's sender = %q, want Jonas Weber; lead:\n%s", got, held.Markdown)
	}
}

// A listing names a message's sender from its capture's participants: by
// name, else by an address, never by a Slack id.
func TestSentByNamesTheSenderAReaderKnows(t *testing.T) {
	for _, c := range []struct {
		kind intakedomain.SourceKind
		who  intakedomain.Participant
		want string
	}{
		{intakedomain.SourceKindHubSpot, intakedomain.Participant{DisplayName: "Jonas Weber", Handle: "j@x.de", Role: "sender"}, "Jonas Weber"},
		{intakedomain.SourceKindHubSpot, intakedomain.Participant{Handle: "j@x.de", Role: "sender"}, "j@x.de"},
		{intakedomain.SourceKindSlack, intakedomain.Participant{Handle: "U0ALAN", Role: "sender"}, ""},
		{intakedomain.SourceKindHubSpot, intakedomain.Participant{DisplayName: "Support", Role: "recipient"}, ""},
	} {
		if got := sentBy(c.kind, []intakedomain.Participant{c.who}); got != c.want {
			t.Errorf("sentBy(%s, %+v) = %q, want %q", c.kind, c.who, got, c.want)
		}
	}
}

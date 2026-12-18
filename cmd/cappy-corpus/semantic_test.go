package main

import (
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// A row's access must answer every reader exactly as serve's rules do, or a
// later query would show somebody a passage serve would not.
func TestSemanticAccessAgreesWithBothMayReadRules(t *testing.T) {
	roster := []meetingdomain.Participant{{DisplayName: "Ada", Handle: " Ada@Acme.example "}, {DisplayName: "Bob"}, {DisplayName: "Cy", Handle: "cy@acme.example"}, {Handle: "U0ROBIN"}, {DisplayName: "alex", Handle: "@alex"}}
	people := []intakedomain.Participant{{DisplayName: "Ada", Handle: "ADA@acme.example"}, {DisplayName: "Dee", Handle: "dee@partner.example"}, {DisplayName: "Bob"}, {Handle: "U0ROBIN"}}
	public := []intakedomain.SourceKind{intakedomain.SourceKindSlack, intakedomain.SourceKindFeed}
	slack, err := slackid.New([]slackid.Row{{Address: "robin@acme.example", UserID: "U0ROBIN"}})
	if err != nil {
		t.Fatal(err)
	}
	corpus := &indexedCorpus{Meetings: []indexedMeeting{{Document: searchdomain.Document{Locator: "m"}, Participants: roster}}}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindSlack, intakedomain.SourceKindTeams} {
		corpus.Conversations = append(corpus.Conversations, indexedConversation{Document: searchdomain.Document{Locator: string(kind)}, Kind: kind, Participants: people})
	}
	// A public feed entry is anybody's; a Zotero item names no readers, so
	// nobody's unless [search] public names zotero.
	corpus.Library = []indexedConversation{
		{Document: searchdomain.Document{Locator: "feed"}, Kind: intakedomain.SourceKindFeed},
		{Document: searchdomain.Document{Locator: "zotero"}, Kind: intakedomain.SourceKindZotero},
		{Document: searchdomain.Document{Locator: "local-file"}, Kind: intakedomain.SourceKindLocalFile, Participants: people},
	}
	docs := semanticDocuments(corpus, public, slack)
	if local := docs[len(docs)-1].Access; local.Public || !slices.Contains(local.Readers, "ada@acme.example") {
		t.Errorf("a local file's access = %+v, want its participants' and never public", local)
	}
	granted := func(access searchapp.Access, reader string) bool {
		return access.Public || slices.Contains(access.Readers, strings.ToLower(strings.TrimSpace(reader)))
	}
	serve := teamCorpus{sources: public, slack: slack}
	for _, reader := range []string{"robin@acme.example", "alex@acme.example", "ada@acme.example", "Ada@ACME.example", "bob", "Bob", "cy@acme.example", "dee@partner.example", "nobody@acme.example", " "} {
		meeting := meetingdomain.Meeting{Participants: roster}
		if got, want := granted(docs[0].Access, reader), meeting.MayRead(reader, slack); got != want {
			t.Errorf("meeting, %q: row grants %v, MayRead %v", reader, got, want)
		}
		for i, conversation := range slices.Concat(corpus.Conversations, corpus.Library) {
			capture := intakedomain.Intake{Source: intakedomain.Source{Kind: conversation.Kind}, Association: intakedomain.Association{Participants: conversation.Participants}}
			want := serve.mayReadConversation(corpusapp.WithReader(context.Background(), reader), capture)
			if got := granted(docs[1+i].Access, reader); got != want {
				t.Errorf("%s conversation, %q: row grants %v, serve %v", conversation.Kind, reader, got, want)
			}
		}
	}
}

// The facets an index filters by come from the corpus as it stands: a
// meeting's date where its metadata gives one, and nobody's date otherwise,
// since unknown is not zero.
func TestSemanticDocumentsCarryTheCorpusFacets(t *testing.T) {
	corpus := &indexedCorpus{
		Meetings: []indexedMeeting{{
			Document:     searchdomain.Document{Locator: "m"},
			Participants: []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example"}, {Handle: "bob@acme.example"}},
			Metadata:     &corpusapp.Metadata{Date: "2026-11-05"},
		}},
		Conversations: []indexedConversation{{Document: searchdomain.Document{Locator: "c"}, Kind: intakedomain.SourceKindSlack, Participants: []intakedomain.Participant{{DisplayName: "Dee"}}}},
	}
	docs := semanticDocuments(corpus, nil, slackid.Directory{})
	if got, want := docs[0].Facets, (searchapp.Facets{Kind: "meeting", Date: "2026-11-05", Participants: []string{"Ada", "bob@acme.example"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("a meeting's facets = %+v, want %+v", got, want)
	}
	if got, want := docs[1].Facets, (searchapp.Facets{Kind: "slack", Participants: []string{"Dee"}}); !reflect.DeepEqual(got, want) {
		t.Errorf("a conversation's facets = %+v, want %+v", got, want)
	}
}

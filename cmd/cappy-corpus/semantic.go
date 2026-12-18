package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"slices"
	"strings"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// envSearchProject names the project whose Vertex AI embeds the corpus
// index's passages and queries, reached as the job's own identity
// (googleTokens), so it is no key.
const envSearchProject = "CAPPY_SEARCH_PROJECT"

// meiliHits is how many passages one hybrid read of the Meilisearch index
// answers: ten of a pure vector read was a page's worth, but a hybrid read
// answers every passage holding a name or code beside the nearest, so its
// cap is what the recall check (meilisearch.TestCanaryHybridFindsEvery
// DocumentExactSearchFinds) proves holders rank inside, and its narrowing
// is sent to the index so the cap is spent within it.
const meiliHits = 100

// semanticEnv is the project that embeds, empty where none is named.
func semanticEnv() (project string) {
	return strings.TrimSpace(os.Getenv(envSearchProject))
}

// indexables is corpus as a semantic index holds it, by the [search] public
// sources and the Slack roster as they stand.
func indexables(corpus *indexedCorpus) ([]searchapp.Indexable, error) {
	public, err := publicSources()
	if err != nil && !errors.Is(err, errNothingPublic) {
		return nil, err
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, err
	}
	slack, err := rosterSlack(cfg)
	if err != nil {
		return nil, err
	}
	return semanticDocuments(corpus, public, slack), nil
}

// semanticDocuments is the corpus as the index holds it, each document with
// the access serve's rules give it: a meeting its roster's, a conversation
// anybody's where [search] public names its source, else its roster's unless
// the source is single-operator, and a library document as a conversation.
// A Slack participant is read through slack, as serve reads one, so each
// pass re-grants by the roster as it stands. Each carries its kind, its
// date where the corpus knows one, and its participants' names.
func semanticDocuments(corpus *indexedCorpus, public []intakedomain.SourceKind, slack slackid.Directory) []searchapp.Indexable {
	var docs []searchapp.Indexable
	for _, meeting := range corpus.Meetings {
		facets := searchapp.Facets{Kind: "meeting"}
		if meeting.Metadata != nil {
			facets.Date = meeting.Metadata.Date
		}
		for _, p := range meeting.Participants {
			facets.Participants = appendName(facets.Participants, p.DisplayName, p.Handle)
		}
		docs = append(docs, searchapp.Indexable{
			Document: meeting.Document,
			Access:   searchapp.Access{Readers: meetingdomain.Meeting{Participants: meeting.Participants}.Readers(slack)},
			Facets:   facets,
		})
	}
	for _, conversation := range slices.Concat(corpus.Conversations, corpus.Library) {
		access := searchapp.Access{Public: slices.Contains(public, conversation.Kind)}
		if !slices.Contains(singleOperatorKinds, conversation.Kind) {
			access.Readers = intakedomain.Intake{Association: intakedomain.Association{Participants: conversation.Participants}}.Readers(slack)
		}
		facets := searchapp.Facets{Kind: string(conversation.Kind)}
		for _, p := range conversation.Participants {
			facets.Participants = appendName(facets.Participants, p.DisplayName, p.Handle)
		}
		docs = append(docs, searchapp.Indexable{Document: conversation.Document, Access: access, Facets: facets})
	}
	return docs
}

// appendName appends a participant's display name, or their handle where
// the corpus gives no name, or nothing where it gives neither.
func appendName(names []string, displayName, handle string) []string {
	if name := strings.TrimSpace(displayName); name != "" {
		return append(names, name)
	}
	if handle = strings.TrimSpace(handle); handle != "" {
		return append(names, handle)
	}
	return names
}

// Semantic answers document-search-semantic for the context's reader from
// the Meilisearch index (meiliSemantic). Switched off, it is not consulted,
// never no results.
func (p teamCorpus) Semantic(ctx context.Context, query string, within corpusapp.Narrowing) ([]corpusapp.Passage, error) {
	if p.meili == nil {
		// The switch's name is an operator's, so it reaches the log alone
		// and never a reader.
		slog.WarnContext(ctx, "semantic index: not consulted", "reason", "$"+envCorpusIndex+" does not name "+corpusIndexMeilisearch)
		return nil, corpusapp.NotConsulted{Reason: "this service has no semantic index configured"}
	}
	return p.meiliSemantic(ctx, query, within)
}

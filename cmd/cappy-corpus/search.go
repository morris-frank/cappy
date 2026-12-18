package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakenote "github.com/morris-frank/cappy/internal/intake/adapter/note"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	"github.com/spf13/cobra"
)

// The scopes `corpus search` answers: the corpus cappy already took
// custody of, and this workstation's own agent sessions. The tenant's own files are not among them: `tenant query`, which
// carried them as a fourth, went on 2026-10-18 by the operator's decision, and
// Claude's Microsoft 365 connector answers that search.
//
// The ceiling on a terminal, which knows no reader: public is only the
// sources config.toml's [search] public names, and a never-public source
// can never be named there. Meetings — the Teams transcripts and recordings
// and the OneDrive copies assembled into them — are searched here only under
// the workstation profile, from this machine's own data root. A teammate
// reads the meetings they attended through `cappy-corpus serve` behind IAP,
// where the attendee rule decides (AGENTS.md, "Access is derived from the
// attendee list"); personal mail is not ingested at all today.
const (
	scopePublic        = "public"
	scopeMeetings      = "meetings"
	scopeConversations = "conversations"
)

// singleOperatorKinds are the capture sources serve answers by no
// conversation's rule: a meeting's sources, read as the meeting.
var singleOperatorKinds = []intakedomain.SourceKind{
	intakedomain.SourceKindTeams,
	intakedomain.SourceKindOneDrive,
	intakedomain.SourceKindJamie,
}

// neverPublicKinds are those, a local file somebody handed this machine and
// an agent session, which the attendee rule grants on serve but no [search]
// public opens.
// Refused in [search] public rather than skipped, because a list that
// silently dropped an entry would read as having shared it.
var neverPublicKinds = append([]intakedomain.SourceKind{intakedomain.SourceKindLocalFile, intakedomain.SourceKindSessions}, singleOperatorKinds...)

// corpusSearchResultVersion versions the corpus scopes' payload.
const corpusSearchResultVersion = 1

type corpusSearchOptions struct {
	scope, query string
	asJSON       bool
}

// newCorpusSearchCmd is document-search on the terminal, which reaches the
// meetings and conversations scopes too, as the operator reading hosted custody.
func newCorpusSearchCmd() *cobra.Command {
	var opts corpusSearchOptions
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "document-search")
	cmd.Long = `Search the corpus cappy already holds: --scope public (the sources
config.toml's [search] public lists, as serve answers anyone), meetings (on the
operator's workstation only) or conversations. Meetings and conversations are
read from hosted custody, the bucket config.toml's [fetch] names, as the
operator's own Google login. A hit is a line holding every query word in
order. It writes nothing.`
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return searchCorpus(cmd.Context(), opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	// A flag rather than a positional, so the shell's quoting is the operator's.
	cmd.Flags().StringVar(&opts.query, "query", "", "What to look for")
	cmd.Flags().StringVar(&opts.scope, "scope", scopePublic,
		"What to search: public (the sources config.toml's [search] public lists), meetings or conversations")
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of one line per hit")
	return cmd
}

// corpusSearchResult is the --json payload and the summary's source.
type corpusSearchResult struct {
	SchemaVersion int         `json:"schemaVersion"`
	Scope         string      `json:"scope"`
	Query         string      `json:"query"`
	Hits          []corpusHit `json:"hits"`
}

// corpusHit is one result in the one shape every corpus scope answers with.
type corpusHit struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Locator string `json:"locator"`
	Line    string `json:"line"`
}

func (r corpusSearchResult) summary() string {
	return fmt.Sprintf("%d hits for %q in %s", len(r.Hits), r.Query, r.Scope)
}

// searchCorpus projects the scope's documents, matches them by
// internal/search's rule and reports the hits. It writes nothing — no
// artifact, no run record — for browse's reason: a run log full of searches
// would bury the launches it exists to hold. The sessions scope alone writes
// its own regenerable index.
func searchCorpus(ctx context.Context, opts corpusSearchOptions, stdout, stderr io.Writer) error {
	if err := opts.validate(); err != nil {
		return err
	}
	hits, err := scopeHits(ctx, opts, stderr)
	if err != nil {
		return err
	}
	return newCorpusSearchResult(opts, hits).render(ctx, opts.asJSON, stdout, stderr)
}

// validate refuses, as an invalid invocation, a scope it does not answer and
// an empty query, before any scope is read.
func (opts corpusSearchOptions) validate() error {
	if !slices.Contains([]string{scopePublic, scopeMeetings, scopeConversations}, opts.scope) {
		return cli.NewExitError(exitInvalidInvocation,
			fmt.Errorf("--scope %q is none of public, meetings or conversations", opts.scope))
	}
	if strings.TrimSpace(opts.query) == "" {
		return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("--query is required"))
	}
	return nil
}

// scopeHits is the scope's documents matched by the line rule.
func scopeHits(ctx context.Context, opts corpusSearchOptions, stderr io.Writer) ([]searchdomain.Hit, error) {
	docs, err := scopeDocuments(ctx, opts.scope, stderr)
	if err != nil {
		return nil, err
	}
	return searchdomain.Search(docs, opts.query), nil
}

// scopeDocuments is a corpus scope's documents, the line rule's input.
func scopeDocuments(ctx context.Context, scope string, stderr io.Writer) ([]searchdomain.Document, error) {
	switch scope {
	case scopeMeetings:
		return meetingDocuments(ctx, stderr)
	case scopeConversations:
		custody, err := operatorCustody()
		if err != nil {
			return nil, err
		}
		rows, names, err := conversationRowsIn(ctx, custody, stderr)
		if err != nil {
			return nil, err
		}
		var docs []searchdomain.Document
		for _, row := range rows {
			docs = append(docs, conversationDocument(row, names))
		}
		return docs, nil
	default: // scopePublic, the one left after validate
		public, err := publicSources()
		if err != nil {
			return nil, err
		}
		return conversationDocuments(ctx, public, stderr)
	}
}

// newCorpusSearchResult is the hits as the one payload, an empty list rather
// than null when nothing matched.
func newCorpusSearchResult(opts corpusSearchOptions, hits []searchdomain.Hit) corpusSearchResult {
	result := corpusSearchResult{
		SchemaVersion: corpusSearchResultVersion,
		Scope:         opts.scope,
		Query:         opts.query,
		Hits:          []corpusHit{},
	}
	for _, hit := range hits {
		result.Hits = append(result.Hits, corpusHit{Source: hit.Source, Title: hit.Title, Locator: hit.Locator, Line: hit.Line})
	}
	return result
}

// render writes the summary to stderr and the result to stdout: the console
// envelope under --json, else one tab-separated record per hit.
func (r corpusSearchResult) render(ctx context.Context, asJSON bool, stdout, stderr io.Writer) error {
	cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", r.summary(), ""))
	if asJSON {
		return console.Result{
			Operation: "document-search",
			Status:    console.StatusOK,
			Summary:   r.summary(),
			Data:      r,
		}.WriteJSON(stdout)
	}
	// A mark only where somebody is looking: a piped stream is never glyphs,
	// because what is on the other end is cut — theme.CLI's rule.
	lines := cliLines(ctx, stdout)
	records := make([][]theme.Cell, len(r.Hits))
	for i, hit := range r.Hits {
		records[i] = []theme.Cell{{Text: lines.Glyphs().Source(hit.Source)}, {Text: hit.Title}, {Text: hit.Locator}, {Text: hit.Line}}
	}
	for _, record := range lines.Records(records, true) {
		cli.Writef(stdout, "%s\n", record)
	}
	return nil
}

// publicSources is [search] public, validated: every entry a capture source
// not in neverPublicKinds, and at least one, because nothing listed is
// nothing public rather than everything.
// errNothingPublic is a config naming no public source: a refusal for
// `corpus search --scope public` and the unidentified listener, and nothing for the
// one behind IAP, which still has every reader's meetings to answer.
var errNothingPublic = errors.New("nothing is public")

func publicSources() ([]intakedomain.SourceKind, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, cli.NewExitError(exitInvalidInvocation, err)
	}
	if len(cfg.Search.Public) == 0 {
		return nil, cli.NewExitError(exitInvalidInvocation,
			fmt.Errorf("%w: %s has no [search] public sources", errNothingPublic, config.FileName))
	}
	sources := make([]intakedomain.SourceKind, 0, len(cfg.Search.Public))
	for _, source := range cfg.Search.Public {
		kind := intakedomain.SourceKind(source)
		switch {
		case !slices.Contains(intakedomain.SourceKinds(), kind):
			return nil, cli.NewExitError(exitInvalidInvocation,
				fmt.Errorf("[search] public names %q, which is no capture source", source))
		case slices.Contains(neverPublicKinds, kind):
			return nil, cli.NewExitError(exitInvalidInvocation,
				fmt.Errorf("[search] public names %q, which is never public", source))
		}
		sources = append(sources, kind)
	}
	return sources, nil
}

// conversationDocuments is the conversations projection as documents, each
// one's markdown the text the browser's enter prints for it. only narrows to
// those source kinds, where it names any.
func conversationDocuments(ctx context.Context, only []intakedomain.SourceKind, stderr io.Writer) ([]searchdomain.Document, error) {
	return conversationDocumentsWhere(ctx, func(row intakedomain.CaptureRow) bool {
		return only == nil || slices.Contains(only, row.Intake.Source.Kind)
	}, stderr)
}

// conversationDocumentsWhere is conversationDocuments narrowed by keep.
func conversationDocumentsWhere(ctx context.Context, keep func(intakedomain.CaptureRow) bool, stderr io.Writer) ([]searchdomain.Document, error) {
	rows, names, err := conversationRows(ctx, stderr)
	if err != nil {
		return nil, err
	}
	docs := make([]searchdomain.Document, 0, len(rows))
	for _, row := range rows {
		if keep(row) {
			docs = append(docs, conversationDocument(row, names))
		}
	}
	return docs, nil
}

// conversationRows is the conversations projection of this process's data
// store, and the Slack names it is drawn with.
func conversationRows(ctx context.Context, stderr io.Writer) ([]intakedomain.CaptureRow, intakedomain.SlackNames, error) {
	data, err := dataStore()
	if err != nil {
		return nil, intakedomain.SlackNames{}, err
	}
	return conversationRowsIn(ctx, data, stderr)
}

// conversationRowsIn is conversationRows over data.
func conversationRowsIn(ctx context.Context, data objectstore.Store, stderr io.Writer) ([]intakedomain.CaptureRow, intakedomain.SlackNames, error) {
	projection, err := intakeapp.NewCorpusProjector(artifactstore.New(data, blocklistPepper())).Project(ctx)
	if err != nil {
		return nil, intakedomain.SlackNames{}, err
	}
	writeUnreadableCaptures(theme.NewWriter(stderr), cliLines(ctx, stderr), projection.Unreadable)
	names, err := readSlackNames(ctx, data)
	if err != nil {
		return nil, intakedomain.SlackNames{}, err
	}
	return projection.Rows, names, nil
}

// conversationDocument is one conversation or library document as a
// document, its markdown intake's one publish note (note.CaptureNote), Slack's ids beside
// names: what fetch, download, the copy button and the index all hand over.
// Its title is the one its source gave, the day being a listing's own
// column; the label, stamp and all, only stands in where there is none.
func conversationDocument(row intakedomain.CaptureRow, names intakedomain.SlackNames) searchdomain.Document {
	title := strings.Join(strings.Fields(row.Intake.Association.Title), " ")
	if title == "" {
		title = row.Label
	}
	return searchdomain.Document{
		Source:   string(row.Intake.Source.Kind),
		Title:    title,
		Locator:  row.Intake.Source.Locator,
		Markdown: intakenote.CaptureNote(row, names),
	}
}

// operatorCustody is what the operator-only scopes search and corpus override,
// overrides and duplicates correct (purge: openPurgeStores): hosted custody, the
// corpus, which a workstation reaches through config.toml's [fetch] bucket as
// the operator's own login (hostedBucket) — its data root holds none.
func operatorCustody() (objectstore.Store, error) {
	if runtime.Detect() == runtime.Workstation {
		return hostedBucket()
	}
	return dataStore()
}

// meetingDocuments is the meeting projection as documents, newest first, each
// one's markdown the note publish would write. The operator's workstation
// only, for the ceiling stated at the scopes: read from the listing's
// meeting rows where $CAPPY_CORPUS_DATABASE_URL names one under sql, else
// projected from hosted custody whole.
func meetingDocuments(ctx context.Context, stderr io.Writer) ([]searchdomain.Document, error) {
	if profile := runtime.Detect(); profile != runtime.Workstation {
		return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf(
			"meetings are single-operator and searched only on the operator's workstation, not under the %s profile", profile))
	}
	if store, err := servedListing(ctx); err != nil {
		return nil, cli.NewExitError(exitDependencyUnavailable, err)
	} else if store != nil {
		return listedMeetingDocuments(ctx, store)
	}
	custody, err := hostedBucket()
	if err != nil {
		return nil, err
	}
	projection, err := meetingapp.NewProjector(documentReader{docstore.New(custody)}, overridestore.New(custody)).Project(ctx)
	if err != nil {
		return nil, err
	}
	writeUnreadable(theme.NewWriter(stderr), cliLines(ctx, stderr), unreadableIn(projection), "search")

	rows := meetingdomain.Sort(projection.Rows, meetingdomain.OrderNewest)
	docs := make([]searchdomain.Document, 0, len(rows))
	for _, row := range rows {
		source := "meeting"
		if len(row.Meeting.Sources) > 0 {
			// Marked by its first source.
			source = row.Meeting.Sources[0]
		}
		docs = append(docs, searchdomain.Document{
			Source:   source,
			Title:    row.Label,
			Locator:  row.MeetingHash,
			Markdown: note.Render(row.Meeting, row.MeetingHash),
		})
	}
	return docs, nil
}

// listedMeetingDocuments is meetingDocuments from the listing's meeting
// rows, page by page: each row's item is meetingDocument's, its body the
// rendered note.
func listedMeetingDocuments(ctx context.Context, store *pgprojection.Store) ([]searchdomain.Document, error) {
	var docs []searchdomain.Document
	query := pgprojection.ListingQuery{Classes: []string{pgprojection.ClassMeeting}, All: true, Limit: 1000, WithBody: true}
	for {
		page, err := store.List(ctx, query)
		if err != nil {
			return nil, cli.NewExitError(exitDependencyUnavailable, err)
		}
		for _, row := range page.Documents {
			var m indexedMeeting
			if err := json.Unmarshal(row.Item, &m); err != nil {
				return nil, fmt.Errorf("listing row %s: %w", row.Locator, err)
			}
			m.Markdown = row.Body
			docs = append(docs, m.Document)
		}
		if query.Cursor = page.Next; query.Cursor == "" {
			return docs, nil
		}
	}
}

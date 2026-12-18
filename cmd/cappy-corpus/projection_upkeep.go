package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"reflect"
	"slices"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	"github.com/morris-frank/cappy/internal/search/adapter/vertex"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// The upkeep serve runs beside its routes, never in one: the search outbox
// drained every drainEvery, and the projection reconciled with the bucket's
// listing every reconcileEvery. Serve and not a scheduled job, because serve
// already holds the pool and is the one process always up; reconcile is a
// listing of keys and digests, a few requests, and reads only what differs.
// Rejected: the sweep's daily pass, which a writer without the database
// would leave a day behind.
const (
	drainEvery     = 20 * time.Second
	reconcileEvery = 15 * time.Minute
	drainBatch     = 100
)

// runProjectionUpkeep drains and reconciles until ctx ends, where a
// projection is configured. Each failure is an ERROR and the next tick's
// retry; none stops serve.
func runProjectionUpkeep(ctx context.Context, data objectstore.Store) {
	projected, err := projectionIn(ctx, false)
	if projected == nil {
		if err != nil {
			slog.ErrorContext(ctx, "meeting projection: upkeep not started", "err", err)
		}
		return
	}
	listing, _ := listingIn(ctx, false)
	sink := newSearchSink(listing)
	drain, reconcile := time.NewTicker(drainEvery), time.NewTicker(reconcileEvery)
	defer drain.Stop()
	defer reconcile.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-drain.C:
			_, err := projected.Drain(ctx, sink, drainBatch)
			switch {
			case err == nil || ctx.Err() != nil:
			case errors.Is(err, searchapp.ErrThrottled):
				// The embedder's quota: what was embedded is kept, and the rest waits.
				slog.WarnContext(ctx, "search outbox: throttled; the rest kept for a later attempt", "err", err)
			default:
				slog.ErrorContext(ctx, "search outbox: not drained; kept for a later attempt", "err", err)
			}
		case <-reconcile.C:
			regrantOnRosterChange(ctx, listing)
			drift, err := reconcileProjection(ctx, projected, data)
			switch {
			case err != nil && ctx.Err() == nil:
				slog.ErrorContext(ctx, "meeting projection: not reconciled", "err", err)
			case !drift.Empty():
				slog.WarnContext(ctx, "meeting projection: reconciled drift a writer left", "read", len(drift.Read), "gone", len(drift.Gone), "overrides", drift.Overrides)
			}
		}
	}
}

// reconcileProjection is Reconcile over data's listing of meeting documents
// and override records.
func reconcileProjection(ctx context.Context, projected *meetingapp.Projected, data objectstore.Store) (meetingapp.Drift, error) {
	listed, err := listedObjects(ctx, data)
	if err != nil {
		return meetingapp.Drift{}, err
	}
	documents := docstore.New(data)
	return projected.Reconcile(ctx, listed, overridestore.New(data).List, func(ctx context.Context, hash string) (meetingdomain.StoredMeeting, bool, error) {
		bytes, err := documents.Read(ctx, hash)
		if errors.Is(err, objectstore.ErrNotFound) {
			return meetingdomain.StoredMeeting{}, false, nil
		}
		if err != nil {
			return meetingdomain.StoredMeeting{}, false, err
		}
		document, err := contract.Decode(hash, bytes)
		return document, err == nil, nil
	})
}

// listedObjects is the bucket's meeting documents and override records with
// their digests, from listings alone.
func listedObjects(ctx context.Context, data objectstore.Store) (meetingapp.Objects, error) {
	documents, err := docstore.New(data).Digests(ctx)
	if err != nil {
		return meetingapp.Objects{}, err
	}
	overrides, err := overridestore.New(data).Digests(ctx)
	return meetingapp.Objects{Documents: documents, Overrides: overrides}, err
}

// searchSink is the Meilisearch corpus index as the outbox drains into it,
// under meili.go's switch: off, the index is not consulted and a change is
// dropped as owed to nothing; on but unconfigured, every drain fails and
// the outbox keeps its changes.
type searchSink struct {
	on      bool
	data    func() (objectstore.Store, error)
	listing *pgprojection.Store
}

func newSearchSink(listing *pgprojection.Store) searchSink {
	on, _ := meiliSwitch()
	return searchSink{on: on, data: dataStore, listing: listing}
}

func (s searchSink) index() (*searchapp.SemanticIndex, *meilisearch.Vectors, error) {
	_, client := meiliSwitch()
	project := semanticEnv()
	if client == nil || project == "" {
		return nil, nil, fmt.Errorf("$%s, $%s or $%s is not set", envMeiliURL, envMeiliKey, envSearchProject)
	}
	vectors := meilisearch.NewVectors(client)
	return searchapp.NewSemanticIndex(vectors, vertex.New(project, googleTokens())).Within(meilisearch.PassageLimit), vectors, nil
}

// Upsert writes each meeting document whole, read from the bucket now.
func (s searchSink) Upsert(ctx context.Context, class string, locators []string) error {
	if !s.on {
		return nil
	}
	index, _, err := s.index()
	if err != nil {
		return err
	}
	if class != meetingapp.ClassMeeting {
		return s.upsertRows(ctx, index, class, locators)
	}
	data, err := s.data()
	if err != nil {
		return err
	}
	documents := docstore.New(data)
	var meetings []indexedMeeting
	var gone []string
	for _, hash := range locators {
		bytes, err := documents.Read(ctx, hash)
		if errors.Is(err, objectstore.ErrNotFound) {
			gone = append(gone, hash) // purged since: owed a removal, not a write
			continue
		}
		if err != nil {
			return err
		}
		stored, err := contract.Decode(hash, bytes)
		if err != nil {
			return err
		}
		label := stored.Meeting.Label()
		if label == "" {
			label = hash
		}
		row := meetingdomain.IndexRow{MeetingHash: hash, Label: label, Meeting: stored.Meeting}
		meetings = append(meetings, indexedMeeting{Document: meetingDocument(row, nil), Participants: row.Meeting.Participants, Metadata: meetingMetadata(row, nil)})
	}
	if err := s.Remove(ctx, class, gone); err != nil {
		return err
	}
	docs, err := indexables(&indexedCorpus{Meetings: meetings})
	if err != nil {
		return err
	}
	_, err = index.Upsert(ctx, docs)
	return err
}

// upsertRows writes each conversation or library document as its listing
// row holds it now, its words the row's body; a row gone since is owed a
// removal.
func (s searchSink) upsertRows(ctx context.Context, index *searchapp.SemanticIndex, class string, locators []string) error {
	if class != pgprojection.ClassConversation && class != pgprojection.ClassLibrary {
		return fmt.Errorf("search outbox: no sink for class %q", class)
	}
	if s.listing == nil {
		return fmt.Errorf("search outbox: no listing to read %s rows from", class)
	}
	rows, err := s.listing.Get(ctx, locators)
	if err != nil {
		return err
	}
	var corpus indexedCorpus
	held := map[string]bool{}
	for _, row := range rows {
		var c indexedConversation
		if err := json.Unmarshal(row.Item, &c); err != nil {
			return fmt.Errorf("listing row %s: %w", row.Locator, err)
		}
		c.Markdown = row.Body
		held[row.Locator] = true
		corpus.Conversations = append(corpus.Conversations, c)
	}
	var gone []string
	for _, locator := range locators {
		if !held[locator] {
			gone = append(gone, locator)
		}
	}
	if err := s.Remove(ctx, class, gone); err != nil {
		return err
	}
	docs, err := indexables(&corpus)
	if err != nil {
		return err
	}
	_, err = index.Upsert(ctx, docs)
	return err
}

// regrantOnRosterChange owes the index a regrant check of every searchable
// document where the roster, the public sources or the passages' shape
// changed since the last check, so access follows a roster edit without a
// full sync. An unreadable roster is an ERROR and checks nothing.
func regrantOnRosterChange(ctx context.Context, listing *pgprojection.Store) {
	if listing == nil {
		return
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		slog.ErrorContext(ctx, "search index: roster not read; grants not checked", "err", err)
		return
	}
	public, err := publicSources()
	if err != nil && !errors.Is(err, errNothingPublic) {
		slog.ErrorContext(ctx, "search index: public sources not read; grants not checked", "err", err)
		return
	}
	// The passages' shape rides in the digest, so raising it owes every
	// document the check that rewrites its derived fields (Vectors.Grant).
	digest, err := json.Marshal(struct {
		Roster any
		Public []intakedomain.SourceKind
		Shape  int
	}{cfg.Roster, public, meilisearch.PassageShape})
	if err != nil {
		slog.ErrorContext(ctx, "search index: grants not checked", "err", err)
		return
	}
	changed, err := listing.Regrant(ctx, contenthash.String(string(digest)))
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "search index: grants not checked", "err", err)
	case changed:
		slog.InfoContext(ctx, "search index: the roster, public sources or passage shape changed; every searchable document owed a regrant check")
	}
}

// Remove deletes every passage of each locator.
func (s searchSink) Remove(ctx context.Context, _ string, locators []string) error {
	if !s.on {
		return nil
	}
	_, vectors, err := s.index()
	if err != nil {
		return err
	}
	for _, locator := range locators {
		if err := vectors.Remove(ctx, locator); err != nil {
			return err
		}
	}
	return nil
}

// passClasses is every listing class listing_arrivals.go writes as it
// arrives and a rebuild brings to custody whole: every source but meetings,
// and custody's captures serve's holdings read.
var passClasses = []string{pgprojection.ClassConversation, pgprojection.ClassLibrary, pgprojection.ClassCapture}

// writeListingChanges writes the conversation, library and capture rows of
// corpus, `corpus rebuild`'s gather, that differ from the listing's, and
// removes those it no longer holds: what arrivals missed, such as a Slack
// rename or a rewritten extraction. Only real changes are written, so the
// outbox is owed only them. Where no projection is configured it writes
// nothing; where the listing cannot answer (no replay yet) or will not take
// the write, the command fails: the listing is serve's one copy.
func writeListingChanges(ctx context.Context, corpus *indexedCorpus) error {
	listing, err := listingIn(ctx, false)
	if err != nil || listing == nil || corpus == nil {
		return err
	}
	rows, err := listingRows(corpus)
	if err != nil {
		return err
	}
	held, err := listing.InClasses(ctx, passClasses)
	if err != nil {
		return fmt.Errorf("corpus listing: %w", err)
	}
	change := listingChanges(rows, held)
	if err := listing.WriteDocuments(ctx, change); err != nil {
		return fmt.Errorf("corpus listing: %w", err)
	}
	slog.InfoContext(ctx, "corpus listing: pass rows written", "changed", len(change.Put), "removed", len(change.Remove))
	return nil
}

// listingChanges is the rows of passClasses among rows that held
// lacks or holds otherwise, and held's that rows no longer has.
func listingChanges(rows, held []pgprojection.Document) pgprojection.DocumentChange {
	was := make(map[string]pgprojection.Document, len(held))
	for _, row := range held {
		was[row.Locator] = row
	}
	var change pgprojection.DocumentChange
	seen := map[string]bool{}
	for _, row := range rows {
		if !slices.Contains(passClasses, row.Class) {
			continue
		}
		seen[row.Locator] = true
		if before, ok := was[row.Locator]; !ok || !sameListingRow(before, row) {
			change.Put = append(change.Put, row)
		}
	}
	for _, row := range held {
		if !seen[row.Locator] {
			change.Remove = append(change.Remove, row.Locator)
		}
	}
	return change
}

// sameListingRow compares two rows by value, item and provenance as JSON
// values: jsonb gives back neither the key order nor the spacing it took.
func sameListingRow(a, b pgprojection.Document) bool {
	return a.Class == b.Class && a.Kind == b.Kind && a.Date == b.Date && a.Title == b.Title && a.Body == b.Body &&
		a.Thread == b.Thread && a.Capture == b.Capture &&
		slices.Equal(a.HandleKeys, b.HandleKeys) && slices.Equal(a.Inputs, b.Inputs) &&
		sameJSON(a.Item, b.Item) && sameJSON(a.Provenance, b.Provenance)
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return string(a) == string(b)
	}
	return reflect.DeepEqual(x, y)
}

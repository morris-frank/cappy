package pgprojection

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The listing (migration 0002) lives here, beside the meeting projection and
// not in a store of the corpus surface's, because it is one schema with one
// migration sequence and one write lock: a meeting's listing row commits in
// the transaction that re-states the meeting. Its item and provenance are
// opaque JSON the composition root builds, so this adapter imports nothing
// of another context.

// Document classes, the listing's and custody's.
const (
	ClassMeeting      = "meeting"
	ClassConversation = "conversation"
	ClassLibrary      = "library"
	ClassCapture      = "capture"
)

// Document is one row of the listing.
type Document struct {
	Locator, Class, Kind, Date, Title string
	HandleKeys, Inputs                []string
	Item                              json.RawMessage
	Body                              string
	Provenance                        json.RawMessage
	// Thread is the thread a conversation row's message is in (migration
	// 0006), and Capture the capture key a conversation or library row was
	// drawn from: what an arrival selects the rows its message joins by.
	Thread, Capture string
}

// DocumentKey names a row a write upserted or removed, for OnDocuments.
type DocumentKey struct{ Locator, Class string }

// OnDocuments, where set, is called inside every transaction that changes
// the listing with the rows upserted and removed, in that order: the search
// outbox's insert point (ws-repair-search's), never a reader's.
type OnDocuments func(ctx context.Context, tx pgx.Tx, upserted, removed []DocumentKey) error

// SetOnDocuments sets the hook every listing write calls.
func (s *Store) SetOnDocuments(hook OnDocuments) { s.onDocuments = hook }

// ErrListingUnavailable is a listing that cannot answer for certain: no
// replay has loaded it. A read fails closed on it, as on an unreachable
// database.
var ErrListingUnavailable = errors.New("pgprojection: no replay has loaded the corpus listing")

// DocumentChange is one write to the listing: rows to upsert, and locators
// to remove.
type DocumentChange struct {
	Put    []Document
	Remove []string
}

// WriteDocuments applies change in one transaction under the write lock.
func (s *Store) WriteDocuments(ctx context.Context, change DocumentChange) error {
	if len(change.Put) == 0 && len(change.Remove) == 0 {
		return nil
	}
	return s.write(ctx, func(ctx context.Context, tx pgx.Tx) error { return s.writeDocuments(ctx, tx, change) })
}

func (s *Store) writeDocuments(ctx context.Context, tx pgx.Tx, change DocumentChange) error {
	// The version this write commits, stamped on every row it puts and
	// every locator it removes, so Changes answers it to an older copy.
	var version int64
	if err := tx.QueryRow(ctx, "UPDATE listing_state SET version = version + 1 RETURNING version").Scan(&version); err != nil {
		return err
	}
	var removed []DocumentKey
	if len(change.Remove) > 0 {
		rows, err := tx.Query(ctx, "DELETE FROM document WHERE locator = ANY($1) RETURNING locator, class", change.Remove)
		if err != nil {
			return err
		}
		if removed, err = pgx.CollectRows(rows, pgx.RowToStructByPos[DocumentKey]); err != nil {
			return err
		}
	}
	batch := &pgx.Batch{}
	if len(removed) > 0 {
		gone := make([]string, len(removed))
		for i, k := range removed {
			gone[i] = k.Locator
		}
		batch.Queue(`INSERT INTO document_removed (locator, version) SELECT unnest($1::text[]), $2
			ON CONFLICT (locator) DO UPDATE SET version = $2`, gone, version)
	}
	upserted := make([]DocumentKey, 0, len(change.Put))
	for _, d := range change.Put {
		d = withoutNUL(d)
		batch.Queue(`INSERT INTO document (locator, class, kind, date, title, handle_keys, inputs, item, body, provenance, version, thread, capture)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
			ON CONFLICT (locator) DO UPDATE SET class = $2, kind = $3, date = $4, title = $5, handle_keys = $6,
				inputs = $7, item = $8, body = $9, provenance = $10, version = $11, thread = $12, capture = $13, projected_at = now()`,
			d.Locator, d.Class, d.Kind, d.Date, d.Title, nonNil(d.HandleKeys), nonNil(d.Inputs), jsonOr(d.Item, "null"), d.Body, jsonOr(d.Provenance, "{}"), version, d.Thread, d.Capture)
		upserted = append(upserted, DocumentKey{d.Locator, d.Class})
	}
	if err := tx.SendBatch(ctx, batch).Close(); err != nil {
		return err
	}
	if s.onDocuments != nil {
		return s.onDocuments(ctx, tx, upserted, removed)
	}
	return nil
}

// ReplayDocuments replaces every row of classes with documents, and records
// the listing replayed when every class is: the recovery and verification
// path, a command's, never a request's.
func (s *Store) ReplayDocuments(ctx context.Context, classes []string, documents []Document) error {
	return s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		held, err := strings1(ctx, tx, "SELECT locator FROM document WHERE class = ANY($1)", classes)
		if err != nil {
			return err
		}
		put := map[string]bool{}
		for _, d := range documents {
			put[d.Locator] = true
		}
		var gone []string
		for _, locator := range held {
			if !put[locator] {
				gone = append(gone, locator)
			}
		}
		if err := s.writeDocuments(ctx, tx, DocumentChange{Put: documents, Remove: gone}); err != nil {
			return err
		}
		// A copy older than the replay is read whole (Changes), so the
		// removals it alone would need go.
		if _, err := tx.Exec(ctx, "DELETE FROM document_removed"); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE listing_state SET replayed_at = now(), documents = (SELECT count(*) FROM document), whole_since = version`)
		return err
	})
}

// ListingChanges is what moved in the listing after a version: the rows put
// since, bodies left out, and the locators removed since, which a copy
// applies first. Whole says the version predates the last replay, whose
// removals are not held: the copy is read whole instead.
type ListingChanges struct {
	Version int64
	Put     []Document
	Removed []string
	Whole   bool
}

// Changes is the listing's changes after since, in one snapshot, failing
// closed before a replay: the rows a write stamped later than since, and
// no other.
func (s *Store) Changes(ctx context.Context, since int64) (ListingChanges, error) {
	var out ListingChanges
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var replayed bool
		var wholeSince int64
		if err := tx.QueryRow(ctx, "SELECT replayed_at IS NOT NULL, version, whole_since FROM listing_state").Scan(&replayed, &out.Version, &wholeSince); err != nil {
			return err
		}
		switch {
		case !replayed:
			return ErrListingUnavailable
		case since < wholeSince:
			out.Whole = true
			return nil
		case since >= out.Version:
			return nil
		}
		rows, err := tx.Query(ctx, "SELECT locator, class, kind, date, title, handle_keys, inputs, item, '', provenance, thread, capture FROM document WHERE version > $1 ORDER BY locator", since)
		if err != nil {
			return err
		}
		if out.Put, err = pgx.CollectRows(rows, scanDocument); err != nil {
			return err
		}
		out.Removed, err = strings1(ctx, tx, "SELECT locator FROM document_removed WHERE version > $1 ORDER BY locator", since)
		return err
	})
	return out, err
}

// ListingQuery is one page of the listing: rows of Classes, newest first by
// date, undated last, then by locator, after Cursor (Next of the page
// before; "" the first), at most Limit. Unless All, a row is answered only
// where its kind is among Kinds or one of its handle keys is among Keys, a
// prefilter the caller's MayRead decides after; Meetings false leaves every
// meeting out.
type ListingQuery struct {
	Classes  []string
	All      bool
	Kinds    []string
	Keys     []string
	Cursor   string
	Limit    int
	WithBody bool
}

// ListingPage is a page and the cursor after it, "" at the end; Version is
// listing_state's as the page read it.
type ListingPage struct {
	Documents []Document
	Next      string
	Version   int64
}

// List reads one page in one snapshot, failing closed before a replay.
func (s *Store) List(ctx context.Context, q ListingQuery) (ListingPage, error) {
	var page ListingPage
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var replayed bool
		if err := tx.QueryRow(ctx, "SELECT replayed_at IS NOT NULL, version FROM listing_state").Scan(&replayed, &page.Version); err != nil {
			return err
		}
		if !replayed {
			return ErrListingUnavailable
		}
		where, args := []string{"class = ANY($1)"}, []any{nonNil(q.Classes)}
		if !q.All {
			args = append(args, nonNil(q.Kinds), nonNil(q.Keys))
			where = append(where, fmt.Sprintf("(kind = ANY($%d) OR handle_keys && $%d)", len(args)-1, len(args)))
		}
		if q.Cursor != "" {
			date, locator, ok := strings.Cut(q.Cursor, "\x00")
			if !ok {
				return fmt.Errorf("pgprojection: cursor %q is not one List gave", q.Cursor)
			}
			args = append(args, date, locator)
			d, l := len(args)-1, len(args)
			// date DESC then locator ASC: rows after (date, locator).
			where = append(where, fmt.Sprintf("(date < $%d OR (date = $%d AND locator > $%d))", d, d, l))
		}
		limit := q.Limit
		if limit <= 0 {
			limit = 1000
		}
		body := "''"
		if q.WithBody {
			body = "body"
		}
		rows, err := tx.Query(ctx, "SELECT locator, class, kind, date, title, handle_keys, inputs, item, "+body+", provenance, thread, capture FROM document WHERE "+
			strings.Join(where, " AND ")+fmt.Sprintf(" ORDER BY date DESC, locator LIMIT %d", limit+1), args...)
		if err != nil {
			return err
		}
		documents, err := pgx.CollectRows(rows, scanDocument)
		if err != nil {
			return err
		}
		if len(documents) > limit {
			documents = documents[:limit]
			last := documents[limit-1]
			page.Next = last.Date + "\x00" + last.Locator
		}
		page.Documents = documents
		return nil
	})
	return page, err
}

// Get is the rows at locators, with their bodies, in locator order; a
// locator held by none is absent. It fails closed before a replay.
func (s *Store) Get(ctx context.Context, locators []string) ([]Document, error) {
	return s.select1(ctx, "locator = ANY($1)", nonNil(locators))
}

// Holding is every row holding a capture among inputs, with its body: the
// rows an arrival, a purge or an override touches, selected alone.
func (s *Store) Holding(ctx context.Context, inputs []string) ([]Document, error) {
	return s.select1(ctx, "inputs && $1", nonNil(inputs))
}

func (s *Store) select1(ctx context.Context, where string, arg any) ([]Document, error) {
	var out []Document
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var replayed bool
		if err := tx.QueryRow(ctx, "SELECT replayed_at IS NOT NULL FROM listing_state").Scan(&replayed); err != nil {
			return err
		}
		if !replayed {
			return ErrListingUnavailable
		}
		rows, err := tx.Query(ctx, "SELECT locator, class, kind, date, title, handle_keys, inputs, item, body, provenance, thread, capture FROM document WHERE "+where+" ORDER BY locator", arg)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, scanDocument)
		return err
	})
	return out, err
}

// ThreadCaptures is the capture key of every conversation row in threads:
// the messages an arrival's thread already holds, selected alone. It fails
// closed before a replay.
func (s *Store) ThreadCaptures(ctx context.Context, threads []string) ([]string, error) {
	rows, err := s.select1(ctx, "class = 'conversation' AND thread = ANY($1)", nonNil(threads))
	keys := make([]string, 0, len(rows))
	for _, row := range rows {
		if row.Capture != "" {
			keys = append(keys, row.Capture)
		}
	}
	return keys, err
}

// Version is listing_state's version, -1 before a replay.
func (s *Store) Version(ctx context.Context) (int64, error) {
	var version int64
	var replayed bool
	err := s.pool.QueryRow(ctx, "SELECT replayed_at IS NOT NULL, version FROM listing_state").Scan(&replayed, &version)
	if err == nil && !replayed {
		return -1, ErrListingUnavailable
	}
	return version, err
}

func scanDocument(row pgx.CollectableRow) (Document, error) {
	var d Document
	var item, provenance []byte
	err := row.Scan(&d.Locator, &d.Class, &d.Kind, &d.Date, &d.Title, &d.HandleKeys, &d.Inputs, &item, &d.Body, &provenance, &d.Thread, &d.Capture)
	d.Item, d.Provenance = item, provenance
	return d, err
}

// withoutNUL is d without the NULs a session's words can hold and neither a
// text column nor jsonb will: one such row failed its whole write.
func withoutNUL(d Document) Document {
	d.Title = strings.ReplaceAll(d.Title, "\x00", "")
	d.Body = strings.ReplaceAll(d.Body, "\x00", "")
	d.Item, d.Provenance = jsonWithoutNUL(d.Item), jsonWithoutNUL(d.Provenance)
	return d
}

// jsonWithoutNUL is raw with every string's NULs dropped, decoded and encoded
// again only where it may hold one; raw where it is not JSON, for the write
// to refuse as before.
func jsonWithoutNUL(raw json.RawMessage) json.RawMessage {
	if !bytes.Contains(raw, []byte(`\u0000`)) {
		return raw
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var v any
	if decoder.Decode(&v) != nil {
		return raw
	}
	var strip func(any) any
	strip = func(v any) any {
		switch v := v.(type) {
		case string:
			return strings.ReplaceAll(v, "\x00", "")
		case []any:
			for i := range v {
				v[i] = strip(v[i])
			}
		case map[string]any:
			out := make(map[string]any, len(v))
			for k, e := range v {
				out[strings.ReplaceAll(k, "\x00", "")] = strip(e)
			}
			return out
		}
		return v
	}
	out, err := json.Marshal(strip(v))
	if err != nil {
		return raw
	}
	return out
}

func jsonOr(raw json.RawMessage, empty string) []byte {
	if len(raw) == 0 {
		return []byte(empty)
	}
	return raw
}

// HeldDocument is one stored meeting document as custody lists it: its
// parts' content hashes and its participants' handles, in order.
type HeldDocument struct {
	Hash         string
	Parts        []string
	Participants []string
}

// HeldDocuments is every stored meeting document the projection holds,
// displaced and excluded ones included, in hash order; it fails closed
// before a replay.
func (s *Store) HeldDocuments(ctx context.Context) ([]HeldDocument, error) {
	return s.heldDocuments(ctx, "true")
}

// HeldBy is every current or excluded meeting document that is one of
// hashes or holds a capture among captures: the rows a purge or an override
// check touches, selected alone. It fails closed before a replay.
func (s *Store) HeldBy(ctx context.Context, hashes, captures []string) ([]HeldDocument, error) {
	return s.heldDocuments(ctx, `d.state <> 'displaced' AND (d.hash = ANY($1)
		OR EXISTS (SELECT 1 FROM meeting_part p WHERE p.document = d.hash AND p.content_hash = ANY($2)))`, nonNil(hashes), nonNil(captures))
}

// Lineage is the hash of every stored meeting document, displaced and
// excluded ones included, that is one of seeds or holds a capture reached
// from them through documents sharing captures: domain.Lineage's documents,
// selected alone, for a purge to read. It fails closed before a replay.
func (s *Store) Lineage(ctx context.Context, seeds []string) ([]string, error) {
	held, err := s.heldDocuments(ctx, `d.hash IN (WITH RECURSIVE reached(hash) AS (
		SELECT unnest($1::text[])
		UNION
		SELECT e.next FROM reached r JOIN (
			SELECT document AS at, content_hash AS next FROM meeting_part
			UNION ALL SELECT content_hash, document FROM meeting_part) e ON e.at = r.hash)
		SELECT hash FROM reached)`, nonNil(seeds))
	if err != nil {
		return nil, err
	}
	var hashes []string
	for _, document := range held {
		hashes = append(hashes, document.Hash)
	}
	return hashes, nil
}

func (s *Store) heldDocuments(ctx context.Context, where string, args ...any) ([]HeldDocument, error) {
	var out []HeldDocument
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var replayed bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM projection_state WHERE replayed_at IS NOT NULL)").Scan(&replayed); err != nil {
			return err
		}
		if !replayed {
			return ErrListingUnavailable
		}
		rows, err := tx.Query(ctx, `SELECT d.hash,
			COALESCE((SELECT array_agg(p.content_hash ORDER BY p.position) FROM meeting_part p WHERE p.document = d.hash), '{}'),
			COALESCE((SELECT array_agg(q.handle ORDER BY q.position) FROM meeting_participant q WHERE q.document = d.hash), '{}')
			FROM meeting_document d WHERE `+where+` ORDER BY d.hash`, args...)
		if err != nil {
			return err
		}
		out, err = pgx.CollectRows(rows, pgx.RowToStructByPos[HeldDocument])
		return err
	})
	return out, err
}

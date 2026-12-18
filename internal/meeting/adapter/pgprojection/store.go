// Package pgprojection is the meeting projection in Postgres: meeting/app's
// ProjectionStore, so a transcript's attendee check is one indexed lookup
// rather than Projector.Project over every stored document.
//
// The decision (ADR "Mario corpus: one Postgres projection updated per
// document", the team vault's): the bucket stays the only truth, captures
// immutable and overrides later assertions, and every table here is derived
// and disposable. Its invariant is that no request and no arrival triggers a
// full projection: a write re-states only the documents it can have changed
// (app.Projected.Apply), and a full load is Replay, a command's, never a
// request path's.
//
// Schema path: the DDL is versioned SQL under migrations/, embedded, applied
// in order by Migrate under a session advisory lock, one transaction per
// file, recorded in schema_migration. It lives here and not in schemas/,
// which holds wire contracts; TestProjectionMigratesOnceAndMapsTheDomain
// holds the tables to the domain types they carry. Every table is in the
// schema named by Schema, owned by the role that migrates (serve's), never public: PG18 gives PUBLIC no
// CREATE there. Only a process opened with Migrate creates or alters it; one
// that is not (the sweep) refuses a schema behind its migrations.
//
// Degradation: fail closed. A protected read the projection cannot answer for
// certain, the database unreachable, the schema absent or behind, no replay
// loaded, or a write to the meeting still open, is
// app.ErrProjectionUnavailable, which serve answers 503 and a command exit 4;
// there is no stale-snapshot fallback for anything access gates.
//
// Repair and search: projected_object records the bucket objects (stored
// documents, override records) each write was made from, with the digest
// the bucket's listing reports, so app.Projected.Reconcile repairs what a
// writer without the database left behind from a listing alone; and every
// write appends what the search index is owed to search_outbox in the same
// transaction, which one drainer at a time pushes (Drain) and keeps, backed
// off, on a failure. A replay records objects and owes the index nothing.
// Rebuild replays into a shadow schema beside the active one and copies it
// over under the write lock, so a reader never sees a half-loaded projection.
//
// Rejected: DuckDB. It is one writer per file on a persistent disk, and Cloud
// Run has neither, so serve and the sweep could not both write, and its Go
// binding is cgo where the binaries are CGO_ENABLED=0.
package pgprojection

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// Schema holds every table.
const Schema = "meeting_projection"

// The advisory lock keys: migrating, and the one write lock every
// projection write takes (app.ProjectionStore.Write). One write lock and not
// one per meeting: writes are an arrival's or an override's, seconds apart,
// and a write's affected set is only known inside it.
const (
	migrateLock int64 = 0x6d61_7269_6f00_0001
	writeLock   int64 = 0x6d61_7269_6f00_0002
	// drainLock is the search outbox's one drainer.
	drainLock int64 = 0x6d61_7269_6f00_0003
	// shadowWriteLock is Rebuild's shadow's write lock, so its replay never
	// holds the active projection's.
	shadowWriteLock int64 = 0x6d61_7269_6f00_0004
)

//go:embed migrations/*.sql
var migrations embed.FS

// Store is the projection over one pool.
type Store struct {
	pool        *pgxpool.Pool
	lock        int64
	onDocuments OnDocuments
	listing     MeetingListing
}

// New is a Store over pool, whose connections must use Schema
// (Config does).
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool, lock: writeLock} }

// MeetingListing is the listing change for meetings an Apply re-stated:
// current the documents now current, gone those no longer listed (displaced,
// excluded or removed). It runs inside the write, so a meeting's listing row
// commits with its state.
type MeetingListing func(ctx context.Context, current, gone []string) (DocumentChange, error)

// SetMeetingListing sets the listing change every Apply writes beside its
// states; unset, an Apply leaves the listing as it was.
func (s *Store) SetMeetingListing(listing MeetingListing) { s.listing = listing }

// Config is a pool config for dsn, a pgx keyword/value or URL DSN whose pool
// parameters (pool_max_conns) pgxpool reads, every connection on Schema.
func Config(dsn string) (*pgxpool.Config, error) {
	config, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	config.ConnConfig.RuntimeParams["search_path"] = Schema
	return config, nil
}

// Migrate applies every migration not yet applied, under migrateLock, then
// grants each role in writers write and each in readers read on what exists
// and what later migrations create, where the role exists.
func (s *Store) Migrate(ctx context.Context, writers, readers []string) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", migrateLock); err != nil {
		return err
	}
	defer func() { _, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", migrateLock) }()

	if _, err := conn.Exec(ctx, "CREATE SCHEMA IF NOT EXISTS "+Schema+`;
		CREATE TABLE IF NOT EXISTS `+Schema+`.schema_migration (version integer PRIMARY KEY, applied_at timestamptz NOT NULL DEFAULT now())`); err != nil {
		return fmt.Errorf("pgprojection: create schema %s: %w", Schema, err)
	}
	applied, err := s.applied(ctx, conn.Conn())
	if err != nil {
		return err
	}
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	// Each file not applied, rather than each above the highest applied:
	// migrations from parallel slices can land out of number order.
	for _, file := range files {
		if applied[file.version] {
			continue
		}
		if err := pgx.BeginFunc(ctx, conn.Conn(), func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, file.sql); err != nil {
				return err
			}
			_, err := tx.Exec(ctx, "INSERT INTO schema_migration (version) VALUES ($1)", file.version)
			return err
		}); err != nil {
			return fmt.Errorf("pgprojection: migration %s: %w", file.name, err)
		}
	}
	return grant(ctx, conn.Conn(), writers, readers)
}

// grant is ws-infra's grants contract: writers USAGE and DML on every table
// and sequence (TRUNCATE too: a replay empties the tables), readers USAGE
// and SELECT, now and by default for later ones.
func grant(ctx context.Context, conn *pgx.Conn, writers, readers []string) error {
	for _, role := range slices.Concat(writers, readers) {
		var exists bool
		if err := conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			continue
		}
		who := pgx.Identifier{role}.Sanitize()
		statements := []string{"GRANT USAGE ON SCHEMA " + Schema + " TO " + who}
		if slices.Contains(writers, role) {
			statements = append(statements,
				"GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON ALL TABLES IN SCHEMA "+Schema+" TO "+who,
				"GRANT USAGE ON ALL SEQUENCES IN SCHEMA "+Schema+" TO "+who,
				"ALTER DEFAULT PRIVILEGES IN SCHEMA "+Schema+" GRANT SELECT, INSERT, UPDATE, DELETE, TRUNCATE ON TABLES TO "+who,
				"ALTER DEFAULT PRIVILEGES IN SCHEMA "+Schema+" GRANT USAGE ON SEQUENCES TO "+who)
		} else {
			statements = append(statements,
				"GRANT SELECT ON ALL TABLES IN SCHEMA "+Schema+" TO "+who,
				"ALTER DEFAULT PRIVILEGES IN SCHEMA "+Schema+" GRANT SELECT ON TABLES TO "+who)
		}
		for _, statement := range statements {
			if _, err := conn.Exec(ctx, statement); err != nil {
				return fmt.Errorf("pgprojection: grant %s: %w", role, err)
			}
		}
	}
	return nil
}

// Ready refuses a schema absent or behind this binary's migrations, so a
// process that does not migrate fails closed rather than writing a shape it
// does not know.
func (s *Store) Ready(ctx context.Context) error {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return err
	}
	defer conn.Release()
	applied, err := s.applied(ctx, conn.Conn())
	if err != nil {
		return err
	}
	files, err := migrationFiles()
	if err != nil {
		return err
	}
	for _, file := range files {
		if !applied[file.version] {
			return fmt.Errorf("pgprojection: schema %s lacks migration %s, which this binary needs", Schema, file.name)
		}
	}
	return nil
}

func (s *Store) applied(ctx context.Context, conn *pgx.Conn) (map[int]bool, error) {
	applied := map[int]bool{}
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass($1) IS NOT NULL", Schema+".schema_migration").Scan(&exists); err != nil || !exists {
		return applied, err
	}
	rows, err := conn.Query(ctx, "SELECT version FROM "+Schema+".schema_migration")
	if err != nil {
		return nil, err
	}
	versions, err := pgx.CollectRows(rows, pgx.RowTo[int])
	for _, version := range versions {
		applied[version] = true
	}
	return applied, err
}

type migration struct {
	version   int
	name, sql string
}

func migrationFiles() ([]migration, error) {
	entries, err := fs.ReadDir(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	var out []migration
	for _, entry := range entries {
		version, err := strconv.Atoi(strings.SplitN(entry.Name(), "_", 2)[0])
		if err != nil {
			return nil, fmt.Errorf("pgprojection: migration %s has no version prefix", entry.Name())
		}
		data, err := migrations.ReadFile("migrations/" + entry.Name())
		if err != nil {
			return nil, err
		}
		out = append(out, migration{version, entry.Name(), string(data)})
	}
	slices.SortFunc(out, func(a, b migration) int { return a.version - b.version })
	return out, nil
}

// Write runs fn in a transaction holding writeLock, retrying a
// serialization failure or deadlock up to three times.
func (s *Store) Write(ctx context.Context, fn func(context.Context, meetingapp.ProjectionTx) error) error {
	return s.write(ctx, func(ctx context.Context, tx pgx.Tx) error {
		return fn(ctx, &projectionTx{tx: tx, store: s})
	})
}

func (s *Store) write(ctx context.Context, fn func(context.Context, pgx.Tx) error) error {
	var err error
	for range 3 {
		err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
			if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", s.lock); err != nil {
				return err
			}
			return fn(ctx, tx)
		})
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || (pgErr.Code != "40001" && pgErr.Code != "40P01") {
			return err
		}
	}
	return err
}

// Pending is app.ProjectionStore's.
func (s *Store) Pending(ctx context.Context, captures []string, via string) (int64, error) {
	var id int64
	err := s.pool.QueryRow(ctx, "INSERT INTO projection_pending (captures, via) VALUES ($1, $2) RETURNING id", nonNil(captures), via).Scan(&id)
	return id, err
}

// Granting is app.ProjectionStore's, read in one repeatable-read snapshot.
func (s *Store) Granting(ctx context.Context, keys []string) (meetingapp.ProjectionRead, error) {
	return s.read(ctx, `SELECT DISTINCT document FROM meeting_participant WHERE handle_key = ANY($1)`, nonNil(keys))
}

// Current is app.ProjectionStore's.
func (s *Store) Current(ctx context.Context) (meetingapp.ProjectionRead, error) {
	return s.read(ctx, `SELECT hash FROM meeting_document WHERE state = 'current'`)
}

// SharingADate is app.ProjectionStore's.
func (s *Store) SharingADate(ctx context.Context) (meetingapp.ProjectionRead, error) {
	return s.read(ctx, `SELECT hash FROM meeting_document WHERE state = 'current' AND date IN (
		SELECT date FROM meeting_document WHERE state = 'current' AND date <> '' GROUP BY date HAVING count(*) > 1)`)
}

func (s *Store) read(ctx context.Context, which string, args ...any) (meetingapp.ProjectionRead, error) {
	var read meetingapp.ProjectionRead
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM projection_state WHERE replayed_at IS NOT NULL)").Scan(&read.Replayed); err != nil {
			return err
		}
		hashes, err := strings1(ctx, tx, which, args...)
		if err != nil {
			return err
		}
		documents, err := load(ctx, tx, hashes)
		if err != nil {
			return err
		}
		pending, err := strings1(ctx, tx, `SELECT DISTINCT p.document FROM meeting_part p
			JOIN projection_pending o ON p.content_hash = ANY(o.captures) WHERE p.document = ANY($1)`, hashes)
		if err != nil {
			return err
		}
		for _, document := range documents {
			read.Documents = append(read.Documents, meetingapp.ProjectedDocument{
				Hash: document.stored.Hash, State: document.state,
				Parts: document.stored.Meeting.Parts, Participants: document.stored.Meeting.Participants,
				Pending: slices.Contains(pending, document.stored.Hash),
			})
		}
		return nil
	})
	return read, err
}

// projectionTx is one write; current and gone are the documents it
// re-stated, which Close hands the meeting listing.
type projectionTx struct {
	tx            pgx.Tx
	store         *Store
	replay        bool
	current, gone []string
}

func (t *projectionTx) Overrides(ctx context.Context) ([]domain.Override, error) {
	rows, err := t.tx.Query(ctx, "SELECT hash, kind, anchors, date, reason, revokes FROM override_record ORDER BY hash")
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (domain.Override, error) {
		var o domain.Override
		var kind string
		err := row.Scan(&o.Hash, &kind, &o.Anchors, &o.Date, &o.Reason, &o.Revokes)
		o.Kind = domain.OverrideKind(kind)
		return o, err
	})
}

func (t *projectionTx) SetOverrides(ctx context.Context, held []domain.Override) error {
	batch := &pgx.Batch{}
	batch.Queue("DELETE FROM override_record")
	for _, o := range held {
		batch.Queue("INSERT INTO override_record (hash, kind, anchors, date, reason, revokes) VALUES ($1, $2, $3, $4, $5, $6)",
			o.Hash, string(o.Kind), nonNil(o.Anchors), o.Date, o.Reason, o.Revokes)
	}
	return t.tx.SendBatch(ctx, batch).Close()
}

func (t *projectionTx) Sharing(ctx context.Context, captures []string) ([]string, error) {
	return strings1(ctx, t.tx, "SELECT DISTINCT document FROM meeting_part WHERE content_hash = ANY($1) ORDER BY 1", nonNil(captures))
}

func (t *projectionTx) Naming(ctx context.Context, overrides []string) ([]string, error) {
	return strings1(ctx, t.tx, "SELECT DISTINCT document FROM meeting_override WHERE hash = ANY($1) ORDER BY 1", nonNil(overrides))
}

func (t *projectionTx) Documents(ctx context.Context, hashes []string) ([]domain.StoredMeeting, error) {
	loaded, err := load(ctx, t.tx, hashes)
	out := make([]domain.StoredMeeting, 0, len(loaded))
	for _, document := range loaded {
		out = append(out, document.stored)
	}
	return out, err
}

// Put replaces each document's rows; a document is its hash, so a second Put
// of one writes the same rows.
func (t *projectionTx) Put(ctx context.Context, documents []domain.StoredMeeting) error {
	batch := &pgx.Batch{}
	for _, document := range documents {
		m := document.Meeting
		var occurred *time.Time
		if !m.OccurredAt.IsZero() {
			occurred = &m.OccurredAt
		}
		batch.Queue("DELETE FROM meeting_document WHERE hash = $1", document.Hash)
		batch.Queue("INSERT INTO meeting_document (hash, version, date, occurred_at) VALUES ($1, $2, $3, $4)",
			document.Hash, document.Version, m.Date, occurred)
		for i, part := range m.Parts {
			batch.Queue("INSERT INTO meeting_part (document, position, content_hash, intake_id, kind) VALUES ($1, $2, $3, $4, $5)",
				document.Hash, i, part.ContentHash, part.IntakeID, string(part.Kind))
			batch.Queue(`INSERT INTO capture (content_hash, intake_id, kind) VALUES ($1, $2, $3)
				ON CONFLICT (content_hash) DO NOTHING`, part.ContentHash, part.IntakeID, string(part.Kind))
		}
		for i, participant := range m.Participants {
			batch.Queue("INSERT INTO meeting_participant (document, position, handle, handle_key) VALUES ($1, $2, $3, $4)",
				document.Hash, i, participant.Handle, meetingapp.HandleKey(participant.Handle))
		}
		for _, override := range m.Overrides {
			batch.Queue(`INSERT INTO meeting_override (document, hash, kind) VALUES ($1, $2, $3)
				ON CONFLICT DO NOTHING`, document.Hash, override.Hash, string(override.Kind))
		}
	}
	return t.tx.SendBatch(ctx, batch).Close()
}

func (t *projectionTx) Remove(ctx context.Context, hashes []string) error {
	t.gone = append(t.gone, hashes...)
	_, err := t.tx.Exec(ctx, "DELETE FROM meeting_document WHERE hash = ANY($1)", nonNil(hashes))
	return err
}

func (t *projectionTx) Mark(ctx context.Context, states []meetingapp.DocumentState) error {
	batch := &pgx.Batch{}
	for _, s := range states {
		if s.State == meetingapp.StateCurrent {
			t.current = append(t.current, s.Hash)
		} else {
			t.gone = append(t.gone, s.Hash)
		}
		batch.Queue("UPDATE meeting_document SET state = $2, reason = $3, projected_at = now() WHERE hash = $1", s.Hash, string(s.State), s.Reason)
	}
	return t.tx.SendBatch(ctx, batch).Close()
}

// Close closes pending and writes the listing rows of the meetings this
// write re-stated, where a MeetingListing is set; a replay's are the
// listing replay's (ReplayDocuments).
func (t *projectionTx) Close(ctx context.Context, pending []int64) error {
	if len(pending) > 0 {
		if _, err := t.tx.Exec(ctx, "DELETE FROM projection_pending WHERE id = ANY($1)", pending); err != nil {
			return err
		}
	}
	if t.replay || t.store.listing == nil || len(t.current)+len(t.gone) == 0 {
		return nil
	}
	current := map[string]bool{}
	for _, hash := range t.current {
		current[hash] = true
	}
	gone := slices.DeleteFunc(slices.Clone(t.gone), func(hash string) bool { return current[hash] })
	slices.Sort(t.current)
	slices.Sort(gone)
	change, err := t.store.listing(ctx, slices.Compact(t.current), slices.Compact(gone))
	if err != nil {
		return fmt.Errorf("pgprojection: meeting listing: %w", err)
	}
	return t.store.writeDocuments(ctx, t.tx, change)
}

// Reset empties every table, open Pending marks included: a replay reads
// the bucket after them, so it holds what they were about to write. The
// search outbox is kept: what it owes the index a replay does not repay.
func (t *projectionTx) Reset(ctx context.Context) error {
	t.replay = true
	_, err := t.tx.Exec(ctx, "TRUNCATE meeting_document, meeting_part, meeting_participant, meeting_override, capture, override_record, projection_pending, projection_state, projected_object")
	return err
}

func (t *projectionTx) States(ctx context.Context, hashes []string) (map[string]meetingapp.ProjectedState, error) {
	states := map[string]meetingapp.ProjectedState{}
	rows, err := t.tx.Query(ctx, "SELECT hash, state FROM meeting_document WHERE hash = ANY($1)", nonNil(hashes))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var hash, state string
		if err := rows.Scan(&hash, &state); err != nil {
			return nil, err
		}
		states[hash] = meetingapp.ProjectedState(state)
	}
	return states, rows.Err()
}

func (t *projectionTx) Enqueue(ctx context.Context, changes []meetingapp.SearchChange) error {
	batch := &pgx.Batch{}
	for _, c := range changes {
		batch.Queue("INSERT INTO search_outbox (locator, class, op) VALUES ($1, $2, $3)", c.Locator, c.Class, c.Op)
	}
	return t.tx.SendBatch(ctx, batch).Close()
}

func (t *projectionTx) Record(ctx context.Context, written map[string]string, removed []string, overrides map[string]string) error {
	const upsert = `INSERT INTO projected_object (kind, hash, digest) VALUES ($1, $2, $3)
		ON CONFLICT (kind, hash) DO UPDATE SET digest = CASE WHEN EXCLUDED.digest = '' THEN projected_object.digest ELSE EXCLUDED.digest END`
	batch := &pgx.Batch{}
	batch.Queue("DELETE FROM projected_object WHERE kind = 'document' AND hash = ANY($1)", nonNil(removed))
	for hash, digest := range written {
		batch.Queue(upsert, "document", hash, digest)
	}
	held := make([]string, 0, len(overrides))
	for hash, digest := range overrides {
		held = append(held, hash)
		batch.Queue(upsert, "override", hash, digest)
	}
	batch.Queue("DELETE FROM projected_object WHERE kind = 'override' AND NOT hash = ANY($1)", held)
	return t.tx.SendBatch(ctx, batch).Close()
}

// Objects is app.ProjectionStore's.
func (s *Store) Objects(ctx context.Context) (meetingapp.Objects, error) {
	objects := meetingapp.Objects{Documents: map[string]string{}, Overrides: map[string]string{}}
	rows, err := s.pool.Query(ctx, "SELECT kind, hash, digest FROM projected_object")
	if err != nil {
		return objects, err
	}
	defer rows.Close()
	for rows.Next() {
		var kind, hash, digest string
		if err := rows.Scan(&kind, &hash, &digest); err != nil {
			return objects, err
		}
		if kind == "override" {
			objects.Overrides[hash] = digest
		} else {
			objects.Documents[hash] = digest
		}
	}
	return objects, rows.Err()
}

// Drain is app.ProjectionStore's. A batch is claimed in one short
// transaction under drainLock, its entries leased for drainLease, and fn runs
// outside it: an index embeds for minutes, and a transaction held that long
// kept a pool connection and Postgres's vacuum horizon. A second drainer
// meanwhile finds the oldest entry leased and drains nothing. A batch is due
// when its oldest entry is, so a failed one holds back what follows it and
// the order holds. A failure backs the batch off a minute doubled per
// attempt, at most an hour; a drainer that dies leaves it to its lease.
func (s *Store) Drain(ctx context.Context, limit int, fn func(context.Context, []meetingapp.OutboxEntry) error) (int, error) {
	var entries []meetingapp.OutboxEntry
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var held bool
		if err := tx.QueryRow(ctx, "SELECT pg_try_advisory_xact_lock($1)", drainLock).Scan(&held); err != nil || !held {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT o.seq, o.locator, o.class, o.op, o.next_at <= now(), COALESCE(d.state = 'current', false)
			FROM search_outbox o LEFT JOIN meeting_document d ON o.class = 'meeting' AND d.hash = o.locator
			ORDER BY o.seq LIMIT $1`, limit)
		if err != nil {
			return err
		}
		var due []bool
		for rows.Next() {
			var e meetingapp.OutboxEntry
			var isDue bool
			if err := rows.Scan(&e.Seq, &e.Locator, &e.Class, &e.Op, &isDue, &e.Current); err != nil {
				rows.Close()
				return err
			}
			entries, due = append(entries, e), append(due, isDue)
		}
		rows.Close()
		if err := rows.Err(); err != nil || len(entries) == 0 || !due[0] {
			entries = nil
			return err
		}
		_, err = tx.Exec(ctx, "UPDATE search_outbox SET next_at = now() + $2::interval WHERE seq = ANY($1)", outboxSeqs(entries), drainLease)
		return err
	})
	if err != nil || len(entries) == 0 {
		return 0, err
	}
	seqs := outboxSeqs(entries)
	// What fn did is recorded though ctx ended during it.
	done := context.WithoutCancel(ctx)
	if failed := fn(ctx, entries); failed != nil {
		_, err := s.pool.Exec(done, `UPDATE search_outbox SET attempts = attempts + 1, last_error = $2,
			next_at = now() + least(interval '1 minute' * power(2, attempts), interval '1 hour')
			WHERE seq = ANY($1)`, seqs, failed.Error())
		return 0, errors.Join(failed, err)
	}
	if _, err := s.pool.Exec(done, "DELETE FROM search_outbox WHERE seq = ANY($1)", seqs); err != nil {
		return 0, err
	}
	return len(entries), nil
}

// drainLease is how long a claimed batch is withheld from other drainers:
// past the longest batch an index has taken, an hour of embedding.
const drainLease = "2 hours"

func outboxSeqs(entries []meetingapp.OutboxEntry) []int64 {
	seqs := make([]int64, len(entries))
	for i, e := range entries {
		seqs[i] = e.Seq
	}
	return seqs
}

func (t *projectionTx) Replayed(ctx context.Context, documents int) error {
	_, err := t.tx.Exec(ctx, `INSERT INTO projection_state (replayed_at, documents) VALUES (now(), $1)
		ON CONFLICT (singleton) DO UPDATE SET replayed_at = now(), documents = $1`, documents)
	return err
}

type loaded struct {
	stored domain.StoredMeeting
	state  meetingapp.ProjectedState
}

// load reads hashes back as the StoredMeeting fields domain.Index, Excluding
// and MayRead read, in hash order.
func load(ctx context.Context, tx pgx.Tx, hashes []string) ([]loaded, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	rows, err := tx.Query(ctx, `SELECT hash, version, date, occurred_at, state FROM meeting_document WHERE hash = ANY($1) ORDER BY hash`, hashes)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (loaded, error) {
		var l loaded
		var occurred *time.Time
		var state string
		err := row.Scan(&l.stored.Hash, &l.stored.Version, &l.stored.Meeting.Date, &occurred, &state)
		if occurred != nil {
			l.stored.Meeting.OccurredAt = occurred.UTC()
		}
		l.state = meetingapp.ProjectedState(state)
		return l, err
	})
	if err != nil {
		return nil, err
	}
	at := map[string]*domain.Meeting{}
	for i := range out {
		at[out[i].stored.Hash] = &out[i].stored.Meeting
	}
	if err := each(ctx, tx, "SELECT document, content_hash, intake_id, kind FROM meeting_part WHERE document = ANY($1) ORDER BY document, position", hashes, func(row pgx.Rows) error {
		var document, kind string
		var part domain.Part
		if err := row.Scan(&document, &part.ContentHash, &part.IntakeID, &kind); err != nil {
			return err
		}
		part.Kind = domain.Kind(kind)
		at[document].Parts = append(at[document].Parts, part)
		return nil
	}); err != nil {
		return nil, err
	}
	if err := each(ctx, tx, "SELECT document, handle FROM meeting_participant WHERE document = ANY($1) ORDER BY document, position", hashes, func(row pgx.Rows) error {
		var document string
		var participant domain.Participant
		if err := row.Scan(&document, &participant.Handle); err != nil {
			return err
		}
		at[document].Participants = append(at[document].Participants, participant)
		return nil
	}); err != nil {
		return nil, err
	}
	err = each(ctx, tx, "SELECT document, hash, kind FROM meeting_override WHERE document = ANY($1) ORDER BY document, hash", hashes, func(row pgx.Rows) error {
		var document, kind string
		var override domain.AppliedOverride
		if err := row.Scan(&document, &override.Hash, &kind); err != nil {
			return err
		}
		override.Kind = domain.OverrideKind(kind)
		at[document].Overrides = append(at[document].Overrides, override)
		return nil
	})
	return out, err
}

func each(ctx context.Context, tx pgx.Tx, query string, hashes []string, scan func(pgx.Rows) error) error {
	rows, err := tx.Query(ctx, query, hashes)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := scan(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

func strings1(ctx context.Context, tx pgx.Tx, query string, args ...any) ([]string, error) {
	rows, err := tx.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[string])
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return s
}

package pgprojection_test

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

// These tests need a Postgres: check runs them through
// scripts/with-postgres.sh, which names one in $CAPPY_POSTGRES_TEST_URL; the
// plain `go test ./...` has none and skips them, as the Meilisearch canary.
const envTestURL = "CAPPY_POSTGRES_TEST_URL"

var databases atomic.Int64

// fresh is a migrated store in a database of its own.
func fresh(t *testing.T) (*pgprojection.Store, *pgxpool.Pool) {
	t.Helper()
	url := os.Getenv(envTestURL)
	if url == "" {
		t.Skip("$" + envTestURL + " names no Postgres; check runs this through scripts/with-postgres.sh")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	name := fmt.Sprintf("projection_%d_%d", os.Getpid(), databases.Add(1))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	config, err := pgprojection.Config(strings.Replace(url, "dbname=postgres", "dbname="+name, 1) + " pool_max_conns=8")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := pgprojection.New(pool)
	if err := store.Migrate(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	return store, pool
}

func meeting(hash, date string, version int, parts []string, handles []string, overrides ...domain.AppliedOverride) domain.StoredMeeting {
	m := domain.Meeting{Date: date, OccurredAt: time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC), Overrides: overrides}
	for _, p := range parts {
		m.Parts = append(m.Parts, domain.Part{Kind: domain.KindTranscript, ContentHash: p, IntakeID: "id-" + p})
	}
	for _, h := range handles {
		m.Participants = append(m.Participants, domain.Participant{Handle: h})
	}
	return domain.StoredMeeting{Hash: hash, Version: version, Meeting: m}
}

func TestProjectionMigratesOnceAndMapsTheDomain(t *testing.T) {
	store, pool := fresh(t)
	ctx := context.Background()
	if err := store.Migrate(ctx, nil, nil); err != nil {
		t.Fatalf("a second Migrate: %v", err)
	}
	if err := store.Ready(ctx); err != nil {
		t.Fatalf("Ready after Migrate: %v", err)
	}
	var tables []string
	rows, _ := pool.Query(ctx, "SELECT table_name FROM information_schema.tables WHERE table_schema = $1 ORDER BY 1", pgprojection.Schema)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"capture", "meeting", "meeting_document", "meeting_override", "meeting_part", "meeting_participant", "override_record", "projection_pending"} {
		if !slices.Contains(tables, want) {
			t.Errorf("no table %s in %v", want, tables)
		}
	}

	want := meeting("sha256:a", "2026-11-02", 3, []string{"c1", "c2", "c1"}, []string{"Ada@Example.com", "@u1"},
		domain.AppliedOverride{Hash: "sha256:o", Kind: domain.OverrideDate})
	held := []domain.Override{{Hash: "sha256:o", Kind: domain.OverrideDate, Anchors: []string{"c1"}, Date: "2026-11-02", Reason: "r"}}
	var got []domain.StoredMeeting
	var gotHeld []domain.Override
	err = store.Write(ctx, func(ctx context.Context, tx meetingapp.ProjectionTx) error {
		if err := tx.Put(ctx, []domain.StoredMeeting{want}); err != nil {
			return err
		}
		if err := tx.SetOverrides(ctx, held); err != nil {
			return err
		}
		var err error
		if got, err = tx.Documents(ctx, []string{want.Hash}); err != nil {
			return err
		}
		gotHeld, err = tx.Overrides(ctx)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(got) != fmt.Sprint([]domain.StoredMeeting{want}) {
		t.Errorf("read back\n%+v\nwant\n%+v", got, []domain.StoredMeeting{want})
	}
	if fmt.Sprint(gotHeld) != fmt.Sprint(held) {
		t.Errorf("overrides read back %+v, want %+v", gotHeld, held)
	}
}

func TestProjectionReadyRefusesAnUnmigratedSchema(t *testing.T) {
	_, pool := fresh(t)
	if _, err := pool.Exec(context.Background(), "DROP SCHEMA "+pgprojection.Schema+" CASCADE"); err != nil {
		t.Fatal(err)
	}
	if err := pgprojection.New(pool).Ready(context.Background()); err == nil {
		t.Error("Ready on an absent schema answered nothing wrong")
	}
}

// fixtures is every meeting document under testdata/meeting, plus the
// supersession shapes the index decides: a re-assembly holding more
// captures, a later version of the same bytes, and a withdrawn override.
func fixtures(t *testing.T) ([]domain.StoredMeeting, []domain.Override) {
	t.Helper()
	paths, err := filepath.Glob("../../../../testdata/meeting/*/*.meeting.json")
	if err != nil || len(paths) == 0 {
		t.Fatalf("no fixtures: %v", err)
	}
	var stored []domain.StoredMeeting
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		document, err := contract.Decode("sha256:"+strings.TrimSuffix(filepath.Base(path), ".meeting.json"), data)
		if err != nil {
			continue
		}
		stored = append(stored, document)
	}
	stored = append(stored,
		meeting("sha256:r1", "2026-11-03", 3, []string{"x1"}, []string{"ada@example.com"}),
		meeting("sha256:r2", "2026-11-03", 3, []string{"x1", "x2"}, []string{"ada@example.com", "bob@example.com"}),
		meeting("sha256:v1", "2026-11-04", 2, []string{"y1"}, []string{"ada@example.com"}),
		meeting("sha256:v2", "2026-11-04", 3, []string{"y1"}, []string{"ada@example.com"}),
		meeting("sha256:w1", "2026-11-05", 3, []string{"z1", "z2"}, []string{"ada@example.com"}, domain.AppliedOverride{Hash: "sha256:link", Kind: domain.OverrideLink}),
		meeting("sha256:w2", "2026-11-05", 3, []string{"z1"}, []string{"ada@example.com"}),
		meeting("sha256:e1", "2026-11-06", 3, []string{"q1"}, []string{"ada@example.com"}),
	)
	held := []domain.Override{
		{Hash: "sha256:link", Kind: domain.OverrideLink, Anchors: []string{"z1", "z2"}},
		{Hash: "sha256:undo", Kind: domain.OverrideWithdraw, Revokes: "sha256:link"},
		{Hash: "sha256:excl", Kind: domain.OverrideExclude, Anchors: []string{"q1"}},
	}
	return stored, held
}

// states is every document's state, the projection's whole answer.
func states(t *testing.T, pool *pgxpool.Pool) map[string]string {
	t.Helper()
	rows, err := pool.Query(context.Background(), "SELECT hash, state FROM meeting_document")
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for rows.Next() {
		var hash, state string
		if err := rows.Scan(&hash, &state); err != nil {
			t.Fatal(err)
		}
		out[hash] = state
	}
	return out
}

func TestProjectionReplayEqualsTheIncrementalPath(t *testing.T) {
	stored, held := fixtures(t)
	ctx := context.Background()

	_, replayedPool := fresh(t)
	replayed := meetingapp.NewProjected(pgprojection.New(replayedPool))
	if err := replayed.Replay(ctx, stored, held, nil); err != nil {
		t.Fatal(err)
	}
	want := states(t, replayedPool)
	rows := domain.Index(domain.Excluding(stored, held), withdrawnOf(held))
	current := 0
	for _, state := range want {
		if state == "current" {
			current++
		}
	}
	if current != len(rows) {
		t.Fatalf("replay holds %d current documents, domain.Index %d rows", current, len(rows))
	}

	for seed := range uint64(3) {
		_, pool := fresh(t)
		incremental := meetingapp.NewProjected(pgprojection.New(pool))
		order := slices.Clone(stored)
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		// The overrides arrive part way, as an operator asserts them.
		for i, document := range order {
			var now []domain.Override
			if i >= len(order)/2 {
				now = held
			}
			if err := incremental.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{document}, Overrides: now}); err != nil {
				t.Fatal(err)
			}
		}
		if got := states(t, pool); fmt.Sprint(got) != fmt.Sprint(want) {
			t.Errorf("seed %d: incremental\n%v\nreplay\n%v", seed, got, want)
		}
	}
}

func withdrawnOf(held []domain.Override) map[string]bool {
	out := map[string]bool{}
	for _, o := range held {
		out[o.Hash] = true
	}
	for _, o := range domain.InForce(held) {
		delete(out, o.Hash)
	}
	return out
}

func TestProjectionResolvesARosterGrantAtReadTime(t *testing.T) {
	_, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	huddle := meeting("sha256:h", "2026-11-02", 3, []string{"h1"}, []string{"@robin"})
	if err := projected.Replay(ctx, []domain.StoredMeeting{huddle}, nil, nil); err != nil {
		t.Fatal(err)
	}
	none, _ := slackid.New(nil)
	if got, err := projected.Attended(ctx, "robin@acme.example", none); err != nil || len(got) != 0 {
		t.Fatalf("with no roster row: %v, %v; want nothing", got, err)
	}
	roster, _ := slackid.New([]slackid.Row{{Address: "Robin@Acme.example", Handle: "robin"}})
	got, err := projected.Attended(ctx, "robin@acme.example", roster)
	if err != nil || !slices.Equal(got["sha256:h"], []string{"id-h1"}) {
		t.Fatalf("with the row added and no arrival: %v, %v", got, err)
	}
	if got, _ := projected.Attended(ctx, "robin@acme.example", none); len(got) != 0 {
		t.Errorf("with the row revoked: %v, want nothing", got)
	}
}

func TestProjectionExclusionPurgeAndOpenWritesRevokeOrFailClosed(t *testing.T) {
	store, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(store)
	none := slackid.Directory{}
	ada := "ada@example.com"

	if _, err := projected.Attended(ctx, ada, none); !errors.Is(err, meetingapp.ErrProjectionUnavailable) {
		t.Fatalf("before any replay: %v, want ErrProjectionUnavailable", err)
	}
	old := meeting("sha256:m1", "2026-11-02", 3, []string{"c1"}, []string{ada})
	if err := projected.Replay(ctx, []domain.StoredMeeting{old}, nil, nil); err != nil {
		t.Fatal(err)
	}
	attends := func(hash string) bool {
		t.Helper()
		got, err := projected.Attended(ctx, ada, none)
		if err != nil {
			t.Fatal(err)
		}
		_, ok := got[hash]
		return ok
	}
	if !attends("sha256:m1") {
		t.Fatal("not granted after replay")
	}

	// A correction re-assembles the meeting without the reader.
	corrected := meeting("sha256:m2", "2026-11-02", 3, []string{"c1", "c2"}, []string{"bob@example.com"})
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{corrected}}); err != nil {
		t.Fatal(err)
	}
	if attends("sha256:m1") || attends("sha256:m2") {
		t.Error("the displaced document still grants after its correction")
	}

	// An exclusion, then its withdrawal.
	other := meeting("sha256:m3", "2026-11-03", 3, []string{"d1"}, []string{ada})
	exclude := domain.Override{Hash: "sha256:ex", Kind: domain.OverrideExclude, Anchors: []string{"d1"}}
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{other}}); err != nil {
		t.Fatal(err)
	}
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Overrides: []domain.Override{exclude}}); err != nil {
		t.Fatal(err)
	}
	if attends("sha256:m3") {
		t.Error("an excluded meeting still grants")
	}
	withdraw := domain.Override{Hash: "sha256:wd", Kind: domain.OverrideWithdraw, Revokes: "sha256:ex"}
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Overrides: []domain.Override{exclude, withdraw}}); err != nil {
		t.Fatal(err)
	}
	if !attends("sha256:m3") {
		t.Error("a withdrawn exclusion does not grant again")
	}

	// The bucket-to-SQL gap: a write opened on the meeting's capture and
	// not projected yet makes the read uncertain, which fails closed.
	pending, err := projected.Pending(ctx, []string{"d1"}, "test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := projected.Attended(ctx, ada, none); !errors.Is(err, meetingapp.ErrProjectionUnavailable) {
		t.Errorf("with a write open on the meeting: %v, want ErrProjectionUnavailable", err)
	}
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Removed: []string{"sha256:m3"}, Overrides: []domain.Override{exclude, withdraw}, Pending: []int64{pending}}); err != nil {
		t.Fatal(err)
	}
	if attends("sha256:m3") {
		t.Error("a purged meeting still grants")
	}
	var open int
	_ = pool.QueryRow(ctx, "SELECT count(*) FROM projection_pending").Scan(&open)
	if open != 0 {
		t.Errorf("%d writes left open after the write that closes them", open)
	}
}

func TestProjectionSerializesConcurrentArrivals(t *testing.T) {
	_, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	// Every arrival shares c0, so each re-states the others.
	var documents []domain.StoredMeeting
	for i := range 12 {
		parts := []string{"c0"}
		for j := 1; j <= i; j++ {
			parts = append(parts, fmt.Sprintf("c%d", j))
		}
		documents = append(documents, meeting(fmt.Sprintf("sha256:d%02d", i), "2026-11-02", 3, parts, []string{"ada@example.com"}))
	}
	var wg sync.WaitGroup
	errs := make(chan error, len(documents))
	for _, document := range documents {
		wg.Go(func() {
			errs <- projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{document}})
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	got := states(t, pool)
	for hash, state := range got {
		if want := map[bool]string{true: "current", false: "displaced"}[hash == "sha256:d11"]; state != want {
			t.Errorf("%s is %s, want %s", hash, state, want)
		}
	}
}

func TestProjectionUnreachableFailsClosed(t *testing.T) {
	config, err := pgprojection.Config("host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(context.Background(), config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	_, err = meetingapp.NewProjected(pgprojection.New(pool)).Attended(context.Background(), "ada@example.com", slackid.Directory{})
	if !errors.Is(err, meetingapp.ErrProjectionUnavailable) {
		t.Errorf("an unreachable database answered %v, want ErrProjectionUnavailable", err)
	}
}

// The sweep replays as a writer role, not the schema's owner, and a replay
// empties the tables with TRUNCATE.
func TestProjectionWriterRoleMayEmptyTheTablesForAReplay(t *testing.T) {
	store, pool := fresh(t)
	ctx := context.Background()
	role := fmt.Sprintf("sweep_%d_%d@test", os.Getpid(), databases.Add(1))
	who := pgx.Identifier{role}.Sanitize()
	if _, err := pool.Exec(ctx, "CREATE ROLE "+who); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), "DROP OWNED BY "+who+"; DROP ROLE "+who)
	})
	if err := store.Migrate(ctx, []string{role}, nil); err != nil {
		t.Fatal(err)
	}
	config := pool.Config().Copy()
	config.ConnConfig.RuntimeParams["role"] = role
	sweep, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer sweep.Close()
	err = pgprojection.New(sweep).Write(ctx, func(ctx context.Context, tx meetingapp.ProjectionTx) error {
		return tx.Reset(ctx)
	})
	if err != nil {
		t.Fatalf("a replay's Reset as the writer role: %v", err)
	}
}

package pgprojection_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// index is a search index as a drain leaves it: the locators it holds, and
// every call in order.
type index struct {
	held  map[string]bool
	calls []string
	fail  error
}

func (x *index) Upsert(_ context.Context, class string, locators []string) error {
	if x.fail != nil {
		return x.fail
	}
	for _, l := range locators {
		x.held[l] = true
		x.calls = append(x.calls, "upsert "+class+" "+l)
	}
	return nil
}

func (x *index) Remove(_ context.Context, class string, locators []string) error {
	if x.fail != nil {
		return x.fail
	}
	for _, l := range locators {
		delete(x.held, l)
		x.calls = append(x.calls, "remove "+class+" "+l)
	}
	return nil
}

func drainAll(t *testing.T, projected meetingapp.Projected, sink meetingapp.SearchSink) {
	t.Helper()
	for {
		n, err := projected.Drain(context.Background(), sink, 7)
		if err != nil {
			t.Fatal(err)
		}
		if n == 0 {
			return
		}
	}
}

func current(t *testing.T, pool *pgxpool.Pool) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for hash, state := range states(t, pool) {
		if state == "current" {
			out[hash] = true
		}
	}
	return out
}

// The outbox owes the index exactly the current documents: each arrival in
// any order, overrides part way, then a correction and a purge, drained
// into an empty index, leaves it holding what the projection holds current.
func TestProjectionOutboxLeavesTheIndexHoldingTheCurrentDocuments(t *testing.T) {
	stored, held := fixtures(t)
	ctx := context.Background()
	for seed := range uint64(3) {
		_, pool := fresh(t)
		projected := meetingapp.NewProjected(pgprojection.New(pool))
		sink := &index{held: map[string]bool{}}
		order := slices.Clone(stored)
		rand.New(rand.NewPCG(seed, seed)).Shuffle(len(order), func(i, j int) { order[i], order[j] = order[j], order[i] })
		for i, document := range order {
			var now []domain.Override
			if i >= len(order)/2 {
				now = held
			}
			if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{document}, Overrides: now}); err != nil {
				t.Fatal(err)
			}
			if i%5 == 0 {
				drainAll(t, projected, sink)
			}
		}
		purged := order[0].Hash
		if err := projected.Apply(ctx, meetingapp.ProjectionChange{Removed: []string{purged}, Overrides: held}); err != nil {
			t.Fatal(err)
		}
		drainAll(t, projected, sink)
		if want := current(t, pool); !maps.Equal(sink.held, want) {
			t.Errorf("seed %d: the index holds\n%v\nthe projection's current documents are\n%v", seed, slices.Sorted(maps.Keys(sink.held)), slices.Sorted(maps.Keys(want)))
		}
	}
}

func TestProjectionFailedDrainKeepsTheChangesInOrderAndBacksOff(t *testing.T) {
	_, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	first := meeting("sha256:a1", "2026-11-02", 3, []string{"c1"}, []string{"ada@example.com"})
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{first}}); err != nil {
		t.Fatal(err)
	}
	sink := &index{held: map[string]bool{}, fail: errors.New("meilisearch: 503")}
	if _, err := projected.Drain(ctx, sink, 10); err == nil {
		t.Fatal("a failing index drained without error")
	}
	var attempts int
	var lastError string
	if err := pool.QueryRow(ctx, "SELECT attempts, last_error FROM search_outbox").Scan(&attempts, &lastError); err != nil {
		t.Fatalf("the change was not kept: %v", err)
	}
	if attempts != 1 || lastError != "meilisearch: 503" {
		t.Errorf("kept with attempts %d and %q", attempts, lastError)
	}

	// A correction supersedes it before the retry: the retry removes the
	// first and writes the second, never the first.
	sink.fail = nil
	second := meeting("sha256:a2", "2026-11-02", 3, []string{"c1", "c2"}, []string{"ada@example.com"})
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{second}}); err != nil {
		t.Fatal(err)
	}
	if n, err := projected.Drain(ctx, sink, 10); err != nil || n != 0 {
		t.Fatalf("drained %d, %v while backed off; want nothing", n, err)
	}
	if _, err := pool.Exec(ctx, "UPDATE search_outbox SET next_at = now()"); err != nil {
		t.Fatal(err)
	}
	drainAll(t, projected, sink)
	if want := []string{"remove meeting sha256:a1", "upsert meeting sha256:a2"}; !slices.Equal(sink.calls, want) {
		t.Errorf("calls %v, want %v", sink.calls, want)
	}
}

func TestProjectionReconcileFindsNoDriftAfterAReplayAndRepairsAMissedWrite(t *testing.T) {
	stored, held := fixtures(t)
	ctx := context.Background()
	_, pool := fresh(t)
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	bucket := map[string]domain.StoredMeeting{}
	listed := meetingapp.Objects{Documents: map[string]string{}, Overrides: map[string]string{}}
	digests := map[string]string{}
	for _, document := range stored[1:] {
		bucket[document.Hash] = document
		listed.Documents[document.Hash], digests[document.Hash] = "d-"+document.Hash, "d-"+document.Hash
	}
	for _, o := range held {
		listed.Overrides[o.Hash], digests[o.Hash] = "d-"+o.Hash, "d-"+o.Hash
	}
	if err := projected.Replay(ctx, stored[1:], held, digests); err != nil {
		t.Fatal(err)
	}
	reads := 0
	read := func(_ context.Context, hash string) (domain.StoredMeeting, bool, error) {
		reads++
		document, ok := bucket[hash]
		return document, ok, nil
	}
	overrides := held
	heldNow := func(context.Context) ([]domain.Override, error) { return overrides, nil }
	drift, err := projected.Reconcile(ctx, listed, heldNow, read)
	if err != nil || !drift.Empty() || reads != 0 {
		t.Fatalf("after a replay: %+v, %v, %d reads; want no drift and no read", drift, err, reads)
	}

	// A writer without the database: one document arrives, one is purged,
	// an override is added; the projection hears of none of it.
	missed := stored[0]
	bucket[missed.Hash], listed.Documents[missed.Hash] = missed, "d-"+missed.Hash
	purged := stored[1].Hash
	delete(bucket, purged)
	delete(listed.Documents, purged)
	added := domain.Override{Hash: "sha256:late", Kind: domain.OverrideExclude, Anchors: []string{stored[2].Meeting.Parts[0].ContentHash}}
	overrides = append(slices.Clone(held), added)
	listed.Overrides[added.Hash] = "d-late"

	drift, err = projected.Reconcile(ctx, listed, heldNow, read)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(drift.Read, []string{missed.Hash}) || !slices.Equal(drift.Gone, []string{purged}) || !drift.Overrides || reads != 1 {
		t.Fatalf("drift %+v after %d reads; want %s read, %s gone, overrides changed, one read", drift, reads, missed.Hash, purged)
	}

	_, replayedPool := fresh(t)
	now := slices.Collect(maps.Values(bucket))
	if err := meetingapp.NewProjected(pgprojection.New(replayedPool)).Replay(ctx, now, overrides, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := states(t, pool), states(t, replayedPool); fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("reconciled\n%v\nreplay of the bucket now\n%v", got, want)
	}
	if drift, err := projected.Reconcile(ctx, listed, heldNow, read); err != nil || !drift.Empty() {
		t.Errorf("a second reconcile: %+v, %v; want no drift", drift, err)
	}
}

// A writer that does not know a digest leaves it unknown; the next
// reconcile reads that document once and records it.
func TestProjectionReconcileFillsADigestAWriterDidNotKnow(t *testing.T) {
	_, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	document := meeting("sha256:u1", "2026-11-02", 3, []string{"c1"}, []string{"ada@example.com"})
	if err := projected.Replay(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{document}}); err != nil {
		t.Fatal(err)
	}
	listed := meetingapp.Objects{Documents: map[string]string{document.Hash: "d1"}, Overrides: map[string]string{}}
	none := func(context.Context) ([]domain.Override, error) { return nil, nil }
	read := func(context.Context, string) (domain.StoredMeeting, bool, error) { return document, true, nil }
	for i, want := range []int{1, 0} {
		drift, err := projected.Reconcile(ctx, listed, none, read)
		if err != nil || len(drift.Read) != want {
			t.Errorf("reconcile %d: %+v, %v; want %d read", i, drift, err, want)
		}
	}
	var queued int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM search_outbox").Scan(&queued); err != nil || queued != 1 {
		t.Errorf("%d changes queued (%v): re-reading a current document owes the index nothing more", queued, err)
	}
}

// probe is a search index that, mid-drain, counts the projection's open
// transactions and drains again, as a second instance would.
type probe struct {
	index
	pool      *pgxpool.Pool
	projected meetingapp.Projected
	open      int
	again     int
}

func (p *probe) Upsert(ctx context.Context, class string, locators []string) error {
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FROM pg_stat_activity
		WHERE datname = current_database() AND state LIKE 'idle in transaction%'`).Scan(&p.open); err != nil {
		return err
	}
	again, err := p.projected.Drain(ctx, &p.index, 10)
	p.again = again
	if err != nil {
		return err
	}
	return p.index.Upsert(ctx, class, locators)
}

// A drain holds no transaction while the index works, which embeds for
// minutes, and a second drainer meanwhile drains nothing.
func TestProjectionDrainHoldsNoTransactionWhileTheIndexWorks(t *testing.T) {
	_, pool := fresh(t)
	ctx := context.Background()
	projected := meetingapp.NewProjected(pgprojection.New(pool))
	if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{
		meeting("sha256:b1", "2026-11-02", 3, []string{"c1"}, []string{"ada@example.com"}),
	}}); err != nil {
		t.Fatal(err)
	}
	sink := &probe{index: index{held: map[string]bool{}}, pool: pool, projected: projected}
	if n, err := projected.Drain(ctx, sink, 10); err != nil || n != 1 {
		t.Fatalf("drained %d, %v; want 1", n, err)
	}
	if sink.open != 0 || sink.again != 0 {
		t.Errorf("mid-drain: %d transactions open, a second drain took %d; want 0 and 0", sink.open, sink.again)
	}
	var left int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM search_outbox").Scan(&left); err != nil || left != 0 {
		t.Errorf("%d left in the outbox, %v; want 0", left, err)
	}
}

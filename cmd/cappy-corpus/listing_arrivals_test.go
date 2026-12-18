package main

import (
	"context"
	"io"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// S3.5: each capture is listed at its arrival, with no pass. A Slack reply
// rewrites every row of the thread it joins and a library document lists
// with its projection; the rows are exactly what a replay of custody draws,
// and each searchable one is owed to the search outbox by the same write.
func TestListingArrivalsAreWhatAReplayOfCustodyDraws(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	data := localfs.New(root)

	// The thread's parent arrives alone, then its reply, each written now
	// as serve writes an arrival; the session through a sweep's collector.
	parent := storeConversation(t, root, intakedomain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen at plot 4","ts":"1754300000.1"}`)
	noteArrival(ctx, parent)
	reply := storeConversation(t, root, intakedomain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1754300000.2", `{"text":"which rate?","ts":"1754300000.2","thread_ts":"1754300000.1"}`)
	noteArrival(ctx, reply)

	swept, arrivals := withArrivals(ctx)
	session := storeSession(t, root, intakedomain.SourceKindSessions, "claude-code")
	held, err := artifactstore.New(data, nil).Capture(ctx, session)
	if err != nil {
		t.Fatal(err)
	}
	note, err := artifact.ProjectionKey(held.Artifact.ContentHash)
	if err != nil {
		t.Fatal(err)
	}
	if err := data.Create(ctx, note, strings.NewReader("# The session\n\nnitrogen rates\n")); err != nil {
		t.Fatal(err)
	}
	noteArrival(swept, session)
	if err := listArrivals(swept, arrivals); err != nil {
		t.Fatalf("listing the sweep's arrivals: %v", err)
	}

	listing, err := listingIn(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	corpus, err := gatherCorpusIndex(ctx, data, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	replayed, err := listingRows(corpus)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := listing.InClasses(ctx, passClasses)
	if err != nil {
		t.Fatal(err)
	}
	if drift := listingChanges(replayed, rows); len(drift.Put) != 0 || len(drift.Remove) != 0 || len(rows) != 6 {
		t.Fatalf("%d rows listed by arrival; a replay would put %d and remove %v; want the 6 it draws (three captures, two messages, one document) and no drift", len(rows), len(drift.Put), drift.Remove)
	}

	var threads []string
	for _, row := range rows {
		if row.Class == pgprojection.ClassConversation {
			threads = append(threads, row.Thread)
			if !strings.Contains(row.Body, "which rate?") || !strings.Contains(row.Body, "nitrogen at plot 4") {
				t.Errorf("%s's body holds the thread %q; want both messages", row.Locator, row.Body)
			}
		}
	}
	if len(threads) != 2 || threads[0] == "" || threads[0] != threads[1] {
		t.Errorf("the conversation rows' threads = %q; want both in the one thread", threads)
	}

	config, err := pgprojection.Config(os.Getenv(envCorpusDatabaseURL))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	queried, err := pool.Query(ctx, "SELECT DISTINCT class FROM search_outbox ORDER BY class")
	if err != nil {
		t.Fatal(err)
	}
	pending, err := pgx.CollectRows(queried, pgx.RowTo[string])
	if err != nil || !slices.Equal(pending, []string{pgprojection.ClassConversation, pgprojection.ClassLibrary}) {
		t.Errorf("the search outbox owes %v, %v; want the conversations and the library document, never a capture", pending, err)
	}
}

// A sweep's listing write that fails fails the run (exit 1), so the
// scheduler sees it: the listing is serve's one copy. An arrival written
// alone, serve's, is an ERROR and never fails the capture custody holds.
func TestAFailedListingWriteFailsTheSweepNotTheArrival(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envCorpusProjection, "shadow")
	t.Setenv(envCorpusDatabaseURL, "host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=1")
	ctx := withProjection(context.Background())
	key := storeConversation(t, root, intakedomain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen","ts":"1754300000.1"}`)

	swept, arrivals := withArrivals(ctx)
	noteArrival(swept, key)
	if err := listArrivals(swept, arrivals); err == nil {
		t.Error("a sweep whose listing write failed succeeded; want its error")
	}
	if err := writeListingChanges(ctx, &indexedCorpus{}); err == nil {
		t.Error("a rebuild whose listing write failed succeeded; want its error")
	}
	noteArrival(ctx, key) // logged, and returns
}

// A purge takes the purged capture's rows from the listing, its custody row
// and its conversation's, owes the search index their deletion, and redraws
// the rest of its thread without it, all before custody forgets the bytes.
func TestAPurgeRemovesItsListingRowsAndRedrawsTheThread(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	data := localfs.New(root)
	parent := storeConversation(t, root, intakedomain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen at plot 4","ts":"1754300000.1"}`)
	reply := storeConversation(t, root, intakedomain.SourceKindSlack, "slack/channels/C0TRIALS/messages/1754300000.2", `{"text":"the secret rate","ts":"1754300000.2","thread_ts":"1754300000.1"}`)
	noteArrival(ctx, parent, reply)

	held, err := artifactstore.New(data, nil).Capture(ctx, reply)
	if err != nil {
		t.Fatal(err)
	}
	plan := purgePlan{keys: []string{reply}, captures: []intakedomain.Intake{held}, blocks: []intakedomain.Source{held.Source}}
	if err := plan.execute(ctx, data, []byte("pepper"), nil); err != nil {
		t.Fatal(err)
	}

	listing, err := listingIn(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	rows, err := listing.InClasses(ctx, passClasses)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range rows {
		if row.Locator == reply || row.Locator == held.Source.Locator || strings.Contains(row.Body, "the secret rate") {
			t.Errorf("%s (%s) still lists the purged message", row.Locator, row.Class)
		}
	}
	if len(rows) != 2 {
		t.Errorf("%d rows left; want the parent's custody and conversation rows", len(rows))
	}

	config, err := pgprojection.Config(os.Getenv(envCorpusDatabaseURL))
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	var deletes int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM search_outbox WHERE op = 'delete' AND locator = $1", held.Source.Locator).Scan(&deletes); err != nil || deletes != 1 {
		t.Errorf("the outbox owes %d deletions of the purged message (%v); want one", deletes, err)
	}
}

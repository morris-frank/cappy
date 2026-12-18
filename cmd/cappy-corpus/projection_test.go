package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/importer"
	"go/parser"
	"go/token"
	"go/types"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/theme"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// These run against the throwaway Postgres scripts/with-postgres.sh names in
// $CAPPY_POSTGRES_TEST_URL, as the store's own tests; check runs them so.
var projectionDatabases atomic.Int64

// projectedDatabase points $CAPPY_CORPUS_DATABASE_URL at a migrated database
// of the test's own and answers a context carrying it.
func projectedDatabase(t *testing.T) context.Context {
	t.Helper()
	url := os.Getenv("CAPPY_POSTGRES_TEST_URL")
	if url == "" {
		t.Skip("$CAPPY_POSTGRES_TEST_URL names no Postgres; check runs this through scripts/with-postgres.sh")
	}
	ctx := context.Background()
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	name := fmt.Sprintf("corpus_%d_%d", os.Getpid(), projectionDatabases.Add(1))
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatal(err)
	}
	dsn := strings.Replace(url, "dbname=postgres", "dbname="+name, 1)
	config, err := pgprojection.Config(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	store := pgprojection.New(pool)
	if err := store.Migrate(ctx, nil, nil); err != nil {
		t.Fatal(err)
	}
	// Loaded once from an empty custody, as a deploy's first --replay loads
	// it: a projection never replayed answers nothing for certain.
	if err := meetingapp.NewProjected(store).Replay(ctx, nil, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ReplayDocuments(ctx, listingClasses, nil); err != nil {
		t.Fatal(err)
	}
	t.Setenv(envCorpusDatabaseURL, dsn)
	return withProjection(ctx)
}

// agrees fails unless the projection holds exactly the current meetings
// Projector reads from root, want of them where want is not negative.
func agrees(t *testing.T, ctx context.Context, root string, want int, after string) {
	t.Helper()
	projected, err := projectionIn(ctx, false)
	if err != nil || projected == nil {
		t.Fatalf("%s: projection = %v, %v", after, projected, err)
	}
	projection, _, _, err := storedDocuments(ctx, localfs.New(root))
	if err != nil {
		t.Fatal(err)
	}
	mismatches, err := projected.Compare(ctx, projection.Rows)
	if err != nil || len(mismatches) != 0 || (want >= 0 && len(projection.Rows) != want) {
		t.Fatalf("%s: %d current, mismatches %+v, %v; want %d and none", after, len(projection.Rows), mismatches, err, want)
	}

	// S2.1's replay-equals-incremental: the listing's meetings, written by
	// each arrival alone, are what a replay of custody lists.
	listing, err := listingIn(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	data := localfs.New(root)
	rows, _, err := meetingRowsIn(ctx, data, io.Discard, false)
	if err != nil {
		t.Fatal(err)
	}
	filed, err := filings(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	var replayed indexedCorpus
	for _, row := range rows {
		replayed.Meetings = append(replayed.Meetings, indexedMeetingOf(row, filed))
	}
	listed, differ, err := compareListing(ctx, listing, &replayed)
	if err != nil || len(differ) != 0 || listed != len(rows) {
		t.Fatalf("%s: listing holds %d, differs %+v, %v; want the %d meetings a replay lists", after, listed, differ, err, len(rows))
	}
}

// seedAttendedRecording puts one recording Ada attended in custody under
// pairKey and answers its content hash.
func seedAttendedRecording(t *testing.T, root, pairKey, body string) string {
	t.Helper()
	digest := strings.TrimPrefix(contenthash.String(body), "sha256:")[:12]
	result, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("01999999-0000-7000-8000-" + digest),
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "artifact-" + digest},
		ArtifactKind: "recording",
		MediaType:    "video/mp4",
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             pairKey,
			OccurredAt:          time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC),
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               "Soil intelligence weekly",
			Participants:        []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}},
		},
		Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.Intake.Artifact.ContentHash
}

// assembleKey assembles pairKey's captures under ctx, as the sweep does.
func assembleKey(t *testing.T, ctx context.Context, root, pairKey string) meetingapp.Summary {
	t.Helper()
	held, err := meetingCaptures(ctx, artifactstore.New(localfs.New(root), nil), pairKey)
	if err != nil {
		t.Fatal(err)
	}
	summary, err := assemble(ctx, localfs.New(root), os.Getenv(envVaultDir), held.captureRows)
	if err != nil {
		t.Fatal(err)
	}
	return summary
}

// S1.2: every arrival and every override leaves the projection holding what
// Projector reads from custody, displaced documents included: an assembly,
// a rebuild's recovery, a link and its withdraw, an exclude, an upload and a
// purge.
func TestProjectionFollowsEveryArrivalAndOverride(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	data := localfs.New(root)

	first := seedAttendedRecording(t, root, "19:first-01", "first recording")
	assembleKey(t, ctx, root, "19:first-01")
	agrees(t, ctx, root, 1, "an assembly")

	second := seedAttendedRecording(t, root, "19:second-02", "second recording")
	if code, _, stderr := runOverride(t, "corpus", "rebuild"); code != exitOK {
		t.Fatalf("rebuild = %d; %s", code, stderr)
	}
	agrees(t, ctx, root, 2, "a rebuild's recovery")

	port := overrideWriter{data: data, via: "cappy-corpus serve override"}
	link, err := port.Assert(ctx, meetingapp.Assertion{Kind: meetingdomain.OverrideLink, Anchors: []string{first, second}, Reason: "one call"})
	if err != nil {
		t.Fatal(err)
	}
	agrees(t, ctx, root, 1, "a link")
	if _, err := port.Assert(ctx, meetingapp.Assertion{Kind: meetingdomain.OverrideWithdraw, Revokes: link.Override.Hash, Reason: "two calls"}); err != nil {
		t.Fatal(err)
	}
	agrees(t, ctx, root, -1, "a withdraw")
	if _, err := port.Assert(ctx, meetingapp.Assertion{Kind: meetingdomain.OverrideExclude, Anchors: []string{second}, Reason: "not a meeting"}); err != nil {
		t.Fatal(err)
	}
	agrees(t, ctx, root, -1, "an exclude")

	stored, err := readStoredMeetings(ctx, data)
	if err != nil {
		t.Fatal(err)
	}
	var firstDocument string
	for _, document := range stored {
		if document.Meeting.Parts[0].ContentHash == first {
			firstDocument = document.Hash
		}
	}

	// An upload into custody of its own: the document arrives whole.
	other := clitest.IsolatedStore(t)
	body, err := os.ReadFile(filepath.Join(root, "meetings", "store", strings.TrimPrefix(firstDocument, "sha256:")+".meeting.json"))
	if err != nil {
		t.Fatal(err)
	}
	otherCtx := projectedDatabase(t)
	if status, said := uploadDocument(otherCtx, localfs.New(other), "ada@acme.example", slackid.Directory{}, firstDocument, uploadForm(t, body)); status != http.StatusCreated {
		t.Fatalf("upload = %d %q", status, said)
	}
	agrees(t, otherCtx, other, 1, "an upload")

	if err := (purgePlan{documents: []string{firstDocument}}).execute(ctx, data, nil, nil); err != nil {
		t.Fatal(err)
	}
	agrees(t, ctx, root, -1, "a purge")
}

func uploadForm(t *testing.T, document []byte) *multipart.Reader {
	t.Helper()
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	part, err := form.CreateFormFile("data", "meeting.json")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = part.Write(document)
	_ = form.Close()
	return multipart.NewReader(&body, form.Boundary())
}

// scanCounting counts the listings of the stored meeting documents, the
// corpus-wide scan the projection replaces.
type scanCounting struct {
	objectstore.Store
	scans *atomic.Int64
}

func (c scanCounting) List(ctx context.Context, prefix string) ([]string, error) {
	if strings.HasPrefix(prefix, "meetings/store") {
		c.scans.Add(1)
	}
	return c.Store.List(ctx, prefix)
}

// S1.8: under sql a purge plans the custody the projection describes from
// the documents the projection says the lineage holds, read by hash, and
// lists no stored document; a custody it does not describe is still read.
func TestProjectionPlansAPurgeWithoutAScan(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedAttendedRecording(t, root, "19:first-01", "first recording")
	document := assembleKey(t, ctx, root, "19:first-01").Assembled[0].Document

	t.Setenv(envCorpusProjection, "sql")
	scans := &atomic.Int64{}
	projected := &purgeStore{data: scanCounting{localfs.New(root), scans}, projected: true}
	plan, err := planPurge(ctx, projected, purgeTarget{seeds: []string{document}})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(plan.documents, []string{document}) || len(plan.captures) == 0 {
		t.Errorf("plan = %v documents, %d captures; want %s and its captures", plan.documents, len(plan.captures), document)
	}
	if n := scans.Load(); n != 0 {
		t.Errorf("a purge under sql listed the stored documents %d times; want none", n)
	}

	unprojected := &purgeStore{data: scanCounting{localfs.New(root), scans}}
	if plan, err := planPurge(ctx, unprojected, purgeTarget{seeds: []string{document}}); err != nil || !slices.Equal(plan.documents, []string{document}) {
		t.Errorf("an undescribed custody's plan = %v, %v; want %s", plan.documents, err, document)
	}
}

// S1.6, S1.3 and G1: under sql the transcript check is the projection's
// answer and lists no stored document; it grants only the roster's readers;
// and a database it cannot reach refuses as unavailable, never as a grant.
func TestProjectionAnswersTheTranscriptCheckWithoutAScan(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedAttendedRecording(t, root, "19:first-01", "first recording")
	document := assembleKey(t, ctx, root, "19:first-01").Assembled[0].Document

	scans := &atomic.Int64{}
	page := pageTranscripts{intake: transcriptIntake{data: scanCounting{localfs.New(root), scans}}, projections: &projectionFlight{}}
	t.Setenv(envCorpusProjection, "sql")
	ada, err := page.attended(corpusapp.WithReader(ctx, "ada@acme.example"))
	if err != nil || len(ada[document]) != 1 {
		t.Fatalf("ada attended = %v, %v; want her meeting", ada, err)
	}
	if eve, err := page.attended(corpusapp.WithReader(ctx, "eve@acme.example")); err != nil || len(eve) != 0 {
		t.Errorf("eve attended = %v, %v; want nothing", eve, err)
	}
	if n := scans.Load(); n != 0 {
		t.Errorf("the sql check listed the stored documents %d times, want none", n)
	}

	t.Setenv(envCorpusProjection, "shadow")
	if shadow, err := page.attended(corpusapp.WithReader(ctx, "ada@acme.example")); err != nil || len(shadow[document]) != 1 || scans.Load() == 0 {
		t.Errorf("shadow attended = %v, %v after %d scans; want Projector's answer", shadow, err, scans.Load())
	}

	t.Setenv(envCorpusProjection, "sql")
	t.Setenv(envCorpusDatabaseURL, "host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=1")
	unreachable := withProjection(context.Background())
	if granted, err := page.attended(corpusapp.WithReader(unreachable, "ada@acme.example")); !errors.Is(err, corpusapp.ErrUnavailable) || granted != nil {
		t.Errorf("an unreachable projection = %v, %v; want ErrUnavailable and no grant", granted, err)
	}
}

// S1.6: under sql a transcript serve takes against a meeting custody holds
// lists no stored document: the attendance check is the projection's, the
// assembly's write projects, and the corpus-wide recovery is the sweep's.
func TestProjectionFilesATranscriptToAnExistingMeetingWithoutAScan(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedAttendedRecording(t, root, "19:first-01", "first recording")
	document := assembleKey(t, ctx, root, "19:first-01").Assembled[0].Document

	scans := &atomic.Int64{}
	data := scanCounting{localfs.New(root), scans}
	page := pageTranscripts{intake: transcriptIntake{data: data, noKey: errors.New("no key in a test")}, projections: &projectionFlight{}}
	t.Setenv(envCorpusProjection, "sql")
	ada := corpusapp.WithReader(withServedArrivals(ctx), "ada@acme.example")
	proposed, err := page.Propose(ada, document, "call.m4a.transcript.jsonl", []byte(testTranscript))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := page.File(ada, "call.m4a.transcript.jsonl", []byte(testTranscript), proposed); err != nil {
		t.Fatal(err)
	}
	if n := scans.Load(); n != 0 {
		t.Errorf("filing under sql listed the stored documents %d times, want none", n)
	}
	attended, err := page.attended(ada)
	var parts int
	for _, held := range attended {
		parts += len(held)
	}
	if err != nil || parts != 2 {
		t.Errorf("ada attends %v, %v after filing; want the meeting with its recording and transcript", attended, err)
	}
}

// projectionTables are the tables a write fills; projection_pending is
// opened before the write, in a transaction of its own, by design.
var projectionTables = []string{
	"capture", "meeting_document", "meeting_part", "meeting_participant", "meeting_override",
	"override_record", "document", "listing_state", "projected_object", "search_outbox", "search_grant",
}

// transactionNow is the test database's next transaction id: every row
// written after it carries a larger xmin.
func transactionNow(t *testing.T) int64 {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), os.Getenv(envCorpusDatabaseURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	var now int64
	if err := conn.QueryRow(t.Context(), "SELECT txid_current()").Scan(&now); err != nil {
		t.Fatal(err)
	}
	return now
}

// writtenInOneTransaction fails unless the rows written since before, in
// every projection table, carry one transaction's xmin, and no pending mark
// is left open: what the arrival changed landed whole or not at all.
func writtenInOneTransaction(t *testing.T, before int64, arrival string) {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), os.Getenv(envCorpusDatabaseURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(t.Context()) }()
	var union []string
	for _, table := range projectionTables {
		union = append(union, "SELECT xmin::text::bigint AS x FROM meeting_projection."+table)
	}
	rows, err := conn.Query(t.Context(), "SELECT DISTINCT x FROM ("+strings.Join(union, " UNION ALL ")+") w WHERE x > $1", before)
	if err != nil {
		t.Fatal(err)
	}
	written, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		t.Fatal(err)
	}
	var open int
	if err := conn.QueryRow(t.Context(), "SELECT count(*) FROM meeting_projection.projection_pending").Scan(&open); err != nil {
		t.Fatal(err)
	}
	if len(written) != 1 || open != 0 {
		t.Errorf("%s wrote the projection in %d transactions %v, %d pending marks open; want one and none", arrival, len(written), written, open)
	}
}

// S1.2, per entry point: a transcript filed on the page (Granular's post
// is the same handler), a meeting the Jamie webhook's pass captures, one the
// Teams and OneDrive sweep pulls, and a document uploaded each land in the
// projection in one transaction, agreeing with custody.
func TestProjectionTakesEachArrivalInOneTransaction(t *testing.T) {
	t.Run("page and Granular filing", func(t *testing.T) {
		ctx := projectedDatabase(t)
		root := clitest.IsolatedStore(t)
		t.Setenv(envVaultDir, t.TempDir())
		seedAttendedRecording(t, root, "19:first-01", "first recording")
		document := assembleKey(t, ctx, root, "19:first-01").Assembled[0].Document
		page := pageTranscripts{intake: transcriptIntake{data: localfs.New(root), noKey: errors.New("no key in a test")}, projections: &projectionFlight{}}
		t.Setenv(envCorpusProjection, "sql")
		ada := corpusapp.WithReader(withServedArrivals(ctx), "ada@acme.example")
		proposed, err := page.Propose(ada, document, "call.m4a.transcript.jsonl", []byte(testTranscript))
		if err != nil {
			t.Fatal(err)
		}
		before := transactionNow(t)
		if _, err := page.File(ada, "call.m4a.transcript.jsonl", []byte(testTranscript), proposed); err != nil {
			t.Fatal(err)
		}
		writtenInOneTransaction(t, before, "a filing")
		agrees(t, ctx, root, 1, "a filing")
		// S3.5: the filed transcript's custody row is in that one transaction.
		listing, err := listingIn(ctx, false)
		if err != nil {
			t.Fatal(err)
		}
		held, err := listing.InClasses(ctx, []string{pgprojection.ClassCapture})
		if err != nil || !slices.ContainsFunc(held, func(d pgprojection.Document) bool { return d.Kind == string(intakedomain.SourceKindLocalFile) }) {
			t.Errorf("the filing's capture rows = %v, %v; want the transcript's", held, err)
		}
	})

	t.Run("Jamie webhook", func(t *testing.T) {
		account := newJamieAccount(t)
		ctx := withServedArrivals(projectedDatabase(t))
		api, err := jamieClient()
		if err != nil {
			t.Fatal(err)
		}
		before := transactionNow(t)
		if _, err := captureJamieTo(ctx, api, account.vault, jamieWebhookInvocation, nil, newMeetingsProgress(io.Discard, false, theme.PlainWords())); err != nil {
			t.Fatal(err)
		}
		writtenInOneTransaction(t, before, "the webhook's pass")
		agrees(t, ctx, account.data, -1, "the webhook's pass")
	})

	t.Run("Teams and OneDrive sweep", func(t *testing.T) {
		env := newFixtureTenant(t)
		ctx := projectedDatabase(t)
		before := transactionNow(t)
		runMeetings(t, "--since", backfillFrom)
		writtenInOneTransaction(t, before, "the sweep")
		agrees(t, ctx, env.data, 5, "the sweep")
	})

	t.Run("upload", func(t *testing.T) {
		root := clitest.IsolatedStore(t)
		t.Setenv(envVaultDir, t.TempDir())
		seedAttendedRecording(t, root, "19:first-01", "first recording")
		document := assembleKey(t, context.Background(), root, "19:first-01").Assembled[0].Document
		body, err := os.ReadFile(filepath.Join(root, "meetings", "store", strings.TrimPrefix(document, "sha256:")+".meeting.json"))
		if err != nil {
			t.Fatal(err)
		}
		other := clitest.IsolatedStore(t)
		ctx := projectedDatabase(t)
		before := transactionNow(t)
		if status, said := uploadDocument(ctx, localfs.New(other), "ada@acme.example", slackid.Directory{}, document, uploadForm(t, body)); status != http.StatusCreated {
			t.Fatalf("upload = %d %q", status, said)
		}
		writtenInOneTransaction(t, before, "an upload")
		agrees(t, ctx, other, 1, "an upload")
	})
}

// S2.3: under sql the merge review offers Projector's pairs, reading only
// the meetings that share a date with another and listing no stored
// document; a projection it cannot open is unavailable, never a guess.
func TestProjectionOffersTheMergeReviewsPairsWithoutAScan(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedAttendedRecording(t, root, "19:first-01", "first recording")
	assembleKey(t, ctx, root, "19:first-01")
	seedAttendedRecording(t, root, "19:second-02", "second recording")
	assembleKey(t, ctx, root, "19:second-02")

	t.Setenv(envCorpusProjection, "off")
	want, err := mergeReview{data: localfs.New(root), writer: overrideWriter{data: localfs.New(root)}}.pairs(ctx)
	if err != nil || len(want) != 1 {
		t.Fatalf("Projector's pairs = %v, %v; want the two recordings of one title on one day", want, err)
	}
	scans := &atomic.Int64{}
	review := mergeReview{data: scanCounting{localfs.New(root), scans}, writer: overrideWriter{data: localfs.New(root)}}
	t.Setenv(envCorpusProjection, "sql")
	got, err := review.pairs(ctx)
	if err != nil || len(got) != 1 || got[0].A.MeetingHash != want[0].A.MeetingHash || got[0].B.MeetingHash != want[0].B.MeetingHash ||
		!slices.Equal(got[0].Signals, want[0].Signals) {
		t.Errorf("sql pairs = %+v, %v; want Projector's %+v", got, err, want)
	}
	if n := scans.Load(); n != 0 {
		t.Errorf("the sql review listed the stored documents %d times, want none", n)
	}

	t.Setenv(envCorpusDatabaseURL, "host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=1")
	if _, err := review.pairs(withProjection(context.Background())); !errors.Is(err, meetingapp.ErrProjectionUnavailable) {
		t.Errorf("an unreachable projection = %v; want ErrProjectionUnavailable", err)
	}
}

// S1.8: nothing serve answers — a route, its page, the Jamie webhook — and
// nothing the Teams and OneDrive sweep captures calls Projector or reads
// every meeting document, save through a function named below. The graph is
// this package's, type-checked: a call through an interface reaches every
// method here that implements it, and a type named reaches all its methods,
// as a handler handed to a mux is called from outside; so a new path to a
// scan fails this test.
// userHome is HOME as the test binary started, before TestMain replaced it.
var userHome = os.Getenv("HOME")

func TestProjectionNothingServeOrAnArrivalReachesScansTheCorpus(t *testing.T) {
	// Each tolerated function is a scan kept on purpose, and not walked.
	offOrShadow := "an off and shadow fallback, behind a $CAPPY_CORPUS_PROJECTION check sql never passes"
	tolerated := map[string]string{
		"projectorAttended": offOrShadow + ": the transcript check's",
		"projectorRows":     offOrShadow + ": the merge review's",
		"scannedMeetings":   offOrShadow + ": the override and purge checks' touchedMeetings",
		"scannedLineage":    offOrShadow + ", and for a data root beside the bucket no projection describes: the purge's lineage",
		"recoveringStored": "the sweep's corpus-wide repair, a scheduled batch job, not a request or a serve arrival; " +
			"serve's arrivals skip it (servedArrival)",
		"projectCorpus": "serve --operator over a workstation's own data root, never hosted",
		"passCorpus":    "the sweep's gather for the listing's pass-only classes",
	}
	scans := map[string]bool{"NewProjector": true, "meetingRowsIn": true, "readStoredMeetings": true, "Recovering": true}

	// go list is the one source of the export data go/types reads the
	// imports from; the standard library has no other, as binary_links_test.
	// It runs under the HOME TestMain replaced, so its caches are the real
	// ones: a fresh HOME has none, and no module cache to build from.
	list := exec.CommandContext(t.Context(), "go", "list", "-export", "-deps", "-f", "{{.ImportPath}}={{.Export}}", ".")
	list.Env = append(os.Environ(), "HOME="+userHome)
	exports, err := list.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	export := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(string(exports)), "\n") {
		if path, file, ok := strings.Cut(line, "="); ok {
			export[path] = file
		}
	}
	fset := token.NewFileSet()
	names, _ := filepath.Glob("*.go")
	var files []*ast.File
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, name, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	info := &types.Info{Uses: map[*ast.Ident]types.Object{}, Defs: map[*ast.Ident]types.Object{}}
	config := types.Config{Importer: importer.ForCompiler(fset, "gc", func(path string) (io.ReadCloser, error) { return os.Open(export[path]) })}
	pkg, err := config.Check("main", fset, files, info)
	if err != nil {
		t.Fatal(err)
	}

	// Every concrete method of this package, for an interface call to reach.
	var named []*types.Named
	for _, name := range pkg.Scope().Names() {
		if n, ok := pkg.Scope().Lookup(name).Type().(*types.Named); ok && !types.IsInterface(n) {
			named = append(named, n)
		}
	}
	implementations := func(method *types.Func) []*types.Func {
		iface, _ := method.Type().(*types.Signature).Recv().Type().Underlying().(*types.Interface)
		var out []*types.Func
		for _, n := range named {
			if iface == nil || !types.Implements(types.NewPointer(n), iface) {
				continue
			}
			if found, _, _ := types.LookupFieldOrMethod(types.NewPointer(n), true, pkg, method.Name()); found != nil {
				if fn, ok := found.(*types.Func); ok && fn.Pkg() == pkg {
					out = append(out, fn)
				}
			}
		}
		return out
	}

	calls := map[*types.Func][]*types.Func{}
	for _, file := range files {
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Body == nil {
				continue
			}
			caller := info.Defs[fn.Name].(*types.Func)
			ast.Inspect(fn.Body, func(n ast.Node) bool {
				ident, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				// A type of this package named here reaches every method
				// of it: a handler is handed to another package's mux or
				// interface, which calls it from outside this graph.
				if name, ok := info.Uses[ident].(*types.TypeName); ok && name.Pkg() == pkg {
					if n, ok := name.Type().(*types.Named); ok {
						set := types.NewMethodSet(types.NewPointer(n))
						for i := range set.Len() {
							if fn, ok := set.At(i).Obj().(*types.Func); ok && fn.Pkg() == pkg {
								calls[caller] = append(calls[caller], fn)
							}
						}
					}
					return true
				}
				callee, ok := info.Uses[ident].(*types.Func)
				if !ok {
					return true
				}
				if recv := callee.Type().(*types.Signature).Recv(); recv != nil && types.IsInterface(recv.Type()) {
					calls[caller] = append(calls[caller], implementations(callee)...)
				}
				calls[caller] = append(calls[caller], callee)
				return true
			})
		}
	}

	var roots []*types.Func
	for _, name := range []string{"serveCorpus", "sweepTeams"} {
		roots = append(roots, pkg.Scope().Lookup(name).(*types.Func))
	}
	from := map[*types.Func]*types.Func{}
	for _, root := range roots {
		from[root] = nil
	}
	// Every caller of a scan is named, not only the first path found to it.
	for queue := roots; len(queue) > 0; queue = queue[1:] {
		node := queue[0]
		if _, kept := tolerated[node.Name()]; kept || node.Pkg() != pkg {
			continue
		}
		for _, callee := range calls[node] {
			if scans[callee.Name()] {
				path := []string{callee.Name()}
				for at := node; at != nil; at = from[at] {
					path = append([]string{at.Name()}, path...)
				}
				t.Errorf("serve or an arrival reaches a corpus scan: %s", strings.Join(path, " → "))
				continue
			}
			if _, seen := from[callee]; !seen {
				from[callee] = node
				queue = append(queue, callee)
			}
		}
	}
}

// terraform's DSN names the instance connection name as host: it is dialled
// through the connector, never looked up in DNS (mario-corpus-00192-frk).
func TestProjectionDialsAnInstanceConnectionNameThroughTheConnector(t *testing.T) {
	config, err := pgprojection.Config("host=example-core:europe-west3:example-data user=mario-corpus@example-core.iam dbname=mario sslmode=disable pool_max_conns=5")
	if err != nil {
		t.Fatal(err)
	}
	refused := errors.New("the connector was reached")
	var dialled string
	viaConnector(config, func(_ context.Context, instance string) (net.Conn, error) {
		dialled = instance
		return nil, refused
	})
	if _, err := pgx.ConnectConfig(t.Context(), config.ConnConfig); !errors.Is(err, refused) || dialled != "example-core:europe-west3:example-data" {
		t.Errorf("connect = %v, dialled %q; want the connector dialling the instance", err, dialled)
	}
}

// S2.1: after a write, serve's copy of the listing reads the rows the write
// touched and no other. A row changed behind the listing's back (no write,
// so no version) stays as the copy held it, which a whole read would not.
func TestProjectionListingCatchesUpByTheRowsAWriteTouched(t *testing.T) {
	ctx := projectedDatabase(t)
	store, err := listingIn(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	row := func(locator, title, date string) pgprojection.Document {
		c := indexedConversation{Document: searchdomain.Document{Source: "slack", Title: title, Locator: locator, Markdown: "---\ndate: " + date + "\n---\nwords"}, Kind: intakedomain.SourceKindSlack}
		d, err := conversationListingRow(c, pgprojection.ClassConversation)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	if err := store.ReplayDocuments(ctx, listingClasses, []pgprojection.Document{row("a", "A", "2026-11-01"), row("b", "B", "2026-11-02")}); err != nil {
		t.Fatal(err)
	}
	titles := func(corpus *indexedCorpus) []string {
		var out []string
		for _, c := range corpus.Conversations {
			out = append(out, c.Title)
		}
		return out
	}
	var copied listingCorpus
	first, _, err := copied.load(ctx, store)
	if err != nil || !slices.Equal(titles(first), []string{"B", "A"}) {
		t.Fatalf("first load = %v, %v; want [B A]", titles(first), err)
	}

	admin, err := pgx.Connect(ctx, os.Getenv(envCorpusDatabaseURL))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = admin.Close(ctx) }()
	if _, err := admin.Exec(ctx, `UPDATE `+pgprojection.Schema+`.document SET item = jsonb_set(item, '{title}', '"tampered"') WHERE locator = 'b'`); err != nil {
		t.Fatal(err)
	}
	if err := store.WriteDocuments(ctx, pgprojection.DocumentChange{Put: []pgprojection.Document{row("c", "C", "2026-11-03")}, Remove: []string{"a"}}); err != nil {
		t.Fatal(err)
	}
	second, digest, err := copied.load(ctx, store)
	if err != nil || !slices.Equal(titles(second), []string{"C", "B"}) {
		t.Fatalf("after a write = %v, %v; want [C B], b as the copy held it", titles(second), err)
	}
	if version, _ := store.Version(ctx); digest != fmt.Sprintf("listing:%d", version) {
		t.Errorf("digest %q; want the version caught up to, %d", digest, version)
	}
	if again, _, err := copied.load(ctx, store); err != nil || again != second {
		t.Errorf("a load with no write since = %p, %v; want the copy held, %p", again, err, second)
	}
}

// S2.1 and G1: under sql serve lists from the document table, the attendee rule applied to what it read; a
// document's words come from its row; and a database it cannot reach is
// ErrDependencyUnavailable, never an empty or stale listing.
func TestProjectionServesTheListingFromTheDocumentTable(t *testing.T) {
	ctx := projectedDatabase(t)
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	seedAttendedRecording(t, root, "19:first-01", "first recording")
	document := assembleKey(t, ctx, root, "19:first-01").Assembled[0].Document

	t.Setenv(envCorpusProjection, "sql")
	corpus := teamCorpus{index: &corpusIndex{data: localfs.New(root)}, stderr: io.Discard}
	ada, err := corpus.List(corpusapp.WithReader(ctx, "ada@acme.example"))
	if err != nil || len(ada) != 1 || ada[0].Locator != document {
		t.Fatalf("ada's listing = %+v, %v; want her meeting %s", ada, err, document)
	}
	if eve, err := corpus.List(corpusapp.WithReader(ctx, "eve@acme.example")); err != nil || len(eve) != 0 {
		t.Errorf("eve's listing = %+v, %v; want nothing", eve, err)
	}
	shown, found, err := corpus.Fetch(corpusapp.WithReader(ctx, "ada@acme.example"), document)
	if err != nil || !found || !strings.Contains(shown.Markdown, "Soil intelligence weekly") {
		t.Errorf("ada's meeting = %v, %v, %q; want its words from the row", found, err, shown.Markdown)
	}
	// The operator's meeting search reads the same rows, never custody.
	listing, _ := listingIn(ctx, false)
	searched, err := listedMeetingDocuments(ctx, listing)
	if err != nil || len(searched) != 1 || searched[0].Locator != document || searched[0].Markdown != shown.Markdown {
		t.Errorf("meeting search's documents = %+v, %v; want the meeting with its note", searched, err)
	}

	// S2.3: a purge's target and an override's check select the meeting
	// they touch from the projection; an empty custody proves no scan.
	empty := localfs.New(t.TempDir())
	target, said := corpusAdmin{data: empty}.target(httptest.NewRequestWithContext(ctx, "POST", "/", nil), document)
	if said != "" || len(target.seeds) < 2 || target.seeds[0] != document {
		t.Fatalf("purge target = %+v, %q; want the meeting and its captures", target, said)
	}
	page := pageOverrides{port: overrideWriter{data: empty}, corpus: corpus}
	assertion := meetingapp.Assertion{Anchors: target.seeds[1:]}
	if ok, err := page.mayAssert(corpusapp.WithReader(ctx, "ada@acme.example"), assertion); err != nil || !ok {
		t.Errorf("ada may assert on her meeting = %v, %v; want true", ok, err)
	}
	if ok, err := page.mayAssert(corpusapp.WithReader(ctx, "eve@acme.example"), assertion); err != nil || ok {
		t.Errorf("eve may assert on ada's meeting = %v, %v; want false", ok, err)
	}

	t.Setenv(envCorpusDatabaseURL, "host=127.0.0.1 port=1 user=nobody dbname=none sslmode=disable connect_timeout=1")
	unreachable := withProjection(context.Background())
	if _, err := page.mayAssert(corpusapp.WithReader(unreachable, "ada@acme.example"), assertion); !errors.Is(err, corpusapp.ErrDependencyUnavailable) {
		t.Errorf("an unreachable override check = %v; want ErrDependencyUnavailable", err)
	}
	if listed, err := corpus.List(corpusapp.WithReader(unreachable, "ada@acme.example")); !errors.Is(err, corpusapp.ErrDependencyUnavailable) || listed != nil {
		t.Errorf("an unreachable listing = %v, %v; want ErrDependencyUnavailable and nothing", listed, err)
	}
}

// The pass writes only its rows that changed, by value: a row jsonb gave
// back respaced and reordered is the same row, a capture is the pass's to
// write, and a meeting row never is.
func TestProjectionListingChangesAreOnlyTheSearchableRowsThatDiffer(t *testing.T) {
	row := func(locator, class, body, item string) pgprojection.Document {
		return pgprojection.Document{Locator: locator, Class: class, Kind: "slack", Body: body, Item: json.RawMessage(item), Provenance: json.RawMessage(`{}`)}
	}
	held := []pgprojection.Document{
		row("same", "conversation", "w", `{"a": 1, "b": "x"}`),
		row("edited", "conversation", "old", `{}`),
		row("gone", "library", "w", `{}`),
	}
	gathered := []pgprojection.Document{
		row("same", "conversation", "w", `{"b":"x","a":1}`),
		row("edited", "conversation", "new", `{}`),
		row("new", "library", "w", `{}`),
		row("m", "meeting", "w", `{}`),
		row("c", "capture", "", `{}`),
	}
	change := listingChanges(gathered, held)
	var put []string
	for _, d := range change.Put {
		put = append(put, d.Locator)
	}
	if !slices.Equal(put, []string{"edited", "new", "c"}) || !slices.Equal(change.Remove, []string{"gone"}) {
		t.Fatalf("put %v, removed %v; want edited, new and the capture put, gone removed", put, change.Remove)
	}
}

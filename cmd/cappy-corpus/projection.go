package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"strings"
	"sync"
	"time"

	"cloud.google.com/go/cloudsqlconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// envCorpusDatabaseURL is the meeting projection's database, a pgx DSN whose
// host is the Cloud SQL instance's connection name (the deployment's Terraform
// core/corpus sets it on serve and the sweep); unset, nothing is projected
// and the transcript check reads Projector as before, said once at start as
// not consulted rather than as empty.
const envCorpusDatabaseURL = "CAPPY_CORPUS_DATABASE_URL"

// envCorpusProjection is which answer the transcript check serves: "shadow"
// (the default) serves Projector's and logs where the projection's differs;
// "sql" serves the projection's alone, failing closed; "off" consults no
// projection. The switch to sql is a person's, after a clean comparison
// (`cappy-corpus corpus projection`) and a quiet shadow log.
const envCorpusProjection = "CAPPY_CORPUS_PROJECTION"

// The roles ws-infra's grants contract names beside the migrating one (serve's,
// which owns the schema): the sweep writes, the agents' read-only role reads.
// Named by the migrating user's own domain, and granted only where the role
// exists, so a local database grants nobody.
const (
	sweepRole  = "mario-meeting-sweep"
	readerRole = "mario-corpus-sql-reader"
)

type projectionKey struct{}

// corpusProjection is the projection a process opens on first use and keeps,
// carried by the root context so every command and serve's handlers reach
// the same pool without a global.
type corpusProjection struct {
	dsn     string
	mu      sync.Mutex
	migrate bool
	p       *meetingapp.Projected
	store   *pgprojection.Store
	err     error
}

// withProjection is ctx carrying the projection $CAPPY_CORPUS_DATABASE_URL
// names, or none where it is unset.
func withProjection(ctx context.Context) context.Context {
	dsn := strings.TrimSpace(os.Getenv(envCorpusDatabaseURL))
	if dsn == "" {
		return ctx
	}
	return context.WithValue(ctx, projectionKey{}, &corpusProjection{dsn: dsn})
}

// projectionFrom is dst carrying src's projection and serve's mark
// (withServedArrivals), where src carries them.
func projectionFrom(dst, src context.Context) context.Context {
	if held, ok := src.Value(projectionKey{}).(*corpusProjection); ok {
		dst = context.WithValue(dst, projectionKey{}, held)
	}
	if servedArrival(src) {
		dst = withServedArrivals(dst)
	}
	return dst
}

// projectionMode is $CAPPY_CORPUS_PROJECTION, shadow where unset.
func projectionMode() string {
	switch mode := strings.TrimSpace(os.Getenv(envCorpusProjection)); mode {
	case "sql", "off":
		return mode
	default:
		return "shadow"
	}
}

// projectionIn is ctx's projection, nil where none is configured or the mode
// is off. migrate is serve's alone: it owns the schema, and the sweep, which
// may not create it, refuses one behind its migrations instead.
func projectionIn(ctx context.Context, migrate bool) (*meetingapp.Projected, error) {
	held, _ := ctx.Value(projectionKey{}).(*corpusProjection)
	if held == nil || projectionMode() == "off" {
		return nil, nil
	}
	held.mu.Lock()
	defer held.mu.Unlock()
	// One that would not open is tried again on the next use, as the
	// migrating process if it ever was one: a database down at start is
	// not down for serve's lifetime.
	held.migrate = held.migrate || migrate
	if held.p == nil {
		held.p, held.store, held.err = openProjection(context.WithoutCancel(ctx), held.dsn, held.migrate)
	}
	return held.p, held.err
}

// listingIn is ctx's projection store, which holds the corpus listing, nil
// where none is configured or the mode is off; projectionIn's otherwise.
func listingIn(ctx context.Context, migrate bool) (*pgprojection.Store, error) {
	if _, err := projectionIn(ctx, migrate); err != nil {
		return nil, err
	}
	held, _ := ctx.Value(projectionKey{}).(*corpusProjection)
	if held == nil || projectionMode() == "off" {
		return nil, nil
	}
	held.mu.Lock()
	defer held.mu.Unlock()
	return held.store, nil
}

// openServedProjection opens serve's projection at start, migrating it, and
// says which answer the transcript check serves. A projection that will not
// open is an ERROR and serve stays up: shadow then serves Projector's answer,
// sql refuses each check as unavailable.
func openServedProjection(ctx context.Context) {
	if _, configured := ctx.Value(projectionKey{}).(*corpusProjection); !configured {
		slog.InfoContext(ctx, "meeting projection: not consulted; $"+envCorpusDatabaseURL+" is unset")
		return
	}
	if _, err := projectionIn(ctx, true); err != nil {
		slog.ErrorContext(ctx, "meeting projection: unavailable", "mode", projectionMode(), "err", err)
		return
	}
	slog.InfoContext(ctx, "meeting projection: open", "mode", projectionMode())
}

// viaConnector dials config's host, an instance connection name, through
// dial. pgx resolves a host before it dials, so the lookup answers the name
// itself: DNS knows no project:region:instance.
func viaConnector(config *pgxpool.Config, dial func(context.Context, string) (net.Conn, error)) {
	instance := config.ConnConfig.Host
	config.ConnConfig.LookupFunc = func(context.Context, string) ([]string, error) { return []string{instance}, nil }
	config.ConnConfig.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) { return dial(ctx, instance) }
}

func openProjection(ctx context.Context, dsn string, migrate bool) (*meetingapp.Projected, *pgprojection.Store, error) {
	config, err := pgprojection.Config(dsn)
	if err != nil {
		return nil, nil, fmt.Errorf("$%s: %w", envCorpusDatabaseURL, err)
	}
	// A host that is an instance connection name (project:region:instance)
	// is dialled through the Cloud SQL connector as the runtime's own
	// identity, IAM database auth and no password; anything else, a local
	// or test server, directly.
	if instance := config.ConnConfig.Host; strings.Count(instance, ":") == 2 && net.ParseIP(instance) == nil {
		dialer, err := cloudsqlconn.NewDialer(ctx, cloudsqlconn.WithIAMAuthN())
		if err != nil {
			return nil, nil, fmt.Errorf("cloud sql connector: %w", err)
		}
		viaConnector(config, func(ctx context.Context, instance string) (net.Conn, error) {
			return dialer.Dial(ctx, instance)
		})
	}
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, nil, err
	}
	store := pgprojection.New(pool)
	// The pool and dialer live as long as the process; opening them is
	// bounded, so an unreachable database is said within a request's time.
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	if migrate {
		var user string
		if err := pool.QueryRow(ctx, "SELECT current_user").Scan(&user); err != nil {
			return nil, nil, err
		}
		domain := ""
		if at := strings.LastIndex(user, "@"); at >= 0 {
			domain = user[at:]
		}
		err = store.Migrate(ctx, []string{sweepRole + domain}, []string{readerRole + domain})
	} else {
		err = store.Ready(ctx)
	}
	if err != nil {
		pool.Close()
		return nil, nil, fmt.Errorf("meeting projection: %w", err)
	}
	store.SetOnDocuments(pgprojection.EnqueueSearch)
	if data, err := dataStore(); err == nil {
		store.SetMeetingListing(meetingListing(data))
	}
	projected := meetingapp.NewProjected(store)
	return &projected, store, nil
}

// projectionOpen marks, before a writer changes custody, the captures whose
// meetings it is about to change (app.ProjectionStore.Pending); 0 where no
// projection is configured or the mark could not be written, which is an
// ERROR: the change is then projected unmarked.
func projectionOpen(ctx context.Context, captures []string, via string) int64 {
	projected, err := projectionIn(ctx, false)
	if projected == nil {
		if err != nil {
			slog.ErrorContext(ctx, "meeting projection: unavailable; this write is not projected", "via", via, "err", err)
		}
		return 0
	}
	id, err := projected.Pending(ctx, captures, via)
	if err != nil {
		slog.ErrorContext(ctx, "meeting projection: a write could not be marked open", "via", via, "err", err)
	}
	return id
}

// projectWrite applies one write to the projection where one is configured:
// the documents it wrote, the ones it removed, and the override records the
// bucket holds now. Custody is written already and is the record, so a
// failure here never fails the write: it is an ERROR, the projection stays
// behind for that meeting (its open mark, where one was made, keeps the
// meeting's reads failing closed), and a replay recovers it.
func projectWrite(ctx context.Context, data objectstore.Store, written []meetingdomain.StoredMeeting, removed []string, pending int64) error {
	projected, err := projectionIn(ctx, false)
	if projected == nil {
		return err
	}
	held, err := overridestore.New(data).List(ctx)
	if err != nil {
		return fmt.Errorf("meeting projection: read overrides: %w", err)
	}
	change := meetingapp.ProjectionChange{Written: written, Removed: removed, Overrides: held}
	if pending != 0 {
		change.Pending = []int64{pending}
	}
	return projected.Apply(ctx, change)
}

// projectOrLog is projectWrite with its failure logged, for a write that
// must not fail on it.
func projectOrLog(ctx context.Context, data objectstore.Store, written []meetingdomain.StoredMeeting, removed []string, pending int64, via string) {
	if err := projectWrite(ctx, data, written, removed, pending); err != nil {
		slog.ErrorContext(ctx, "meeting projection: a write is not projected; `cappy-corpus corpus projection --replay` recovers it", "via", via, "err", err)
	}
}

// projectingDocuments is a document store that keeps what it was handed, so
// an assembly's written documents are projected exactly as stored.
type projectingDocuments struct {
	documentStore
	written []meetingdomain.StoredMeeting
}

func (p *projectingDocuments) Put(ctx context.Context, document []byte) (string, bool, error) {
	hash, created, err := p.documentStore.Put(ctx, document)
	if err != nil {
		return hash, created, err
	}
	if stored, decodeErr := contract.Decode(hash, document); decodeErr == nil {
		p.written = append(p.written, stored)
	}
	return hash, created, err
}

// captureHashes is captures' content hashes, a Pending mark's scope.
func captureHashes(captures []meetingdomain.Capture) []string {
	out := make([]string, 0, len(captures))
	for _, capture := range captures {
		if capture.ContentHash != "" {
			out = append(out, capture.ContentHash)
		}
	}
	return out
}

// storedDocuments is every stored meeting document and the override records,
// a replay's and a comparison's input, read from the bucket once: the
// documents as decoded, and Projector's projection of the same bytes.
func storedDocuments(ctx context.Context, data objectstore.Store) (meetingapp.Projection, []meetingdomain.StoredMeeting, []meetingdomain.Override, error) {
	reader := documentReader{docstore.New(data)}
	held, err := overridestore.New(data).List(ctx)
	if err != nil {
		return meetingapp.Projection{}, nil, nil, err
	}
	read, stored, err := readStored(ctx, reader)
	if err != nil {
		return meetingapp.Projection{}, nil, nil, err
	}
	projection, err := meetingapp.NewProjector(read, staticOverrides(held)).Project(ctx)
	return projection, stored, held, err
}

// readStored reads every stored document one at a time, which paces a
// replay's reads, keeping those that decode as a replay does.
func readStored(ctx context.Context, reader documentReader) (readOnce, []meetingdomain.StoredMeeting, error) {
	hashes, err := reader.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	read := readOnce{}
	var stored []meetingdomain.StoredMeeting
	for _, hash := range hashes {
		bytes, err := reader.Read(ctx, hash)
		if err != nil {
			return nil, nil, err
		}
		read[hash] = bytes
		if document, err := contract.Decode(hash, bytes); err == nil {
			stored = append(stored, document)
		}
	}
	return read, stored, nil
}

// rebuildProjection is `corpus rebuild`'s: it replays the meeting
// projection into a shadow beside the active one, catches the shadow up by a
// reconcile, cuts over, then reconciles the active for a write between the
// two. A command's alone; no request, arrival or schedule reaches it. false
// where no projection is configured.
func rebuildProjection(ctx context.Context, data objectstore.Store) (bool, error) {
	store, err := listingIn(ctx, false)
	if err != nil || store == nil {
		return false, err
	}
	projected, err := projectionIn(ctx, false)
	if err != nil {
		return false, err
	}
	err = store.Rebuild(ctx, func(ctx context.Context, shadow *pgprojection.Store) error {
		listed, err := listedObjects(ctx, data)
		if err != nil {
			return err
		}
		held, err := overridestore.New(data).List(ctx)
		if err != nil {
			return err
		}
		_, stored, err := readStored(ctx, documentReader{docstore.New(data)})
		if err != nil {
			return err
		}
		inShadow := meetingapp.NewProjected(shadow)
		if err := inShadow.Replay(ctx, stored, held, mergedDigests(listed)); err != nil {
			return err
		}
		_, err = reconcileProjection(ctx, &inShadow, data)
		return err
	})
	if err != nil {
		return true, err
	}
	_, err = reconcileProjection(ctx, projected, data)
	return true, err
}

// readOnce and staticOverrides serve what storedDocuments read once.
type readOnce map[string][]byte

func (h readOnce) List(context.Context) ([]string, error) {
	out := make([]string, 0, len(h))
	for hash := range h {
		out = append(out, hash)
	}
	return out, nil
}

func (h readOnce) Read(_ context.Context, hash string) ([]byte, error) {
	if bytes, ok := h[hash]; ok {
		return bytes, nil
	}
	return nil, objectstore.ErrNotFound
}

type staticOverrides []meetingdomain.Override

func (s staticOverrides) List(context.Context) ([]meetingdomain.Override, error) { return s, nil }

// projectionResultVersion versions this payload inside the console envelope.
const projectionResultVersion = 1

func newProjectionCmd() *cobra.Command {
	var replay, reconcile, asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-projection")
	cmd.Long = `Compare the meeting projection in Postgres ($` + envCorpusDatabaseURL + `) with
the meeting documents custody holds, read through Projector as the transcript
check read them before: every current meeting held on one side only, or with
other captures or participants. Then compare the corpus listing it holds,
every source, with the corpus index serve reads where one is held, else
with a gather of custody: every document listed on one side only, or drawn
as another entry. Exit 1 where any differs.

The projection is derived and disposable. With --replay it is first rebuilt
from what custody holds, the meetings and the listing each in one
transaction, and the listing compared with that gather: how a new database
is filled and how a projection a writer left behind is recovered. With
--reconcile the meetings are first repaired as serve repairs them every
quarter hour: custody's meeting documents and override records are listed
with their digests, and only those that differ from what the projection was
written from are read and written through the per-document path.`
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return compareProjection(cmd.Context(), replay, reconcile, asJSON, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&replay, "replay", false, "Rebuild the projection from custody before comparing")
	cmd.Flags().BoolVar(&reconcile, "reconcile", false, "Repair what writers left behind, from a listing of custody's keys and digests, before comparing")
	cmd.Flags().BoolVar(&asJSON, "json", false, "Write one versioned result object to stdout instead of a human summary")
	return cmd
}

type projectionResult struct {
	SchemaVersion int                   `json:"schemaVersion"`
	Replayed      bool                  `json:"replayed"`
	Documents     int                   `json:"documents"`
	Current       int                   `json:"current"`
	Mismatches    []meetingapp.Mismatch `json:"mismatches"`
	// Listed is the listing's documents, ListingReference what they were
	// compared with: "custody", a gather of every source afresh.
	Listed            int               `json:"listed"`
	ListingReference  string            `json:"listingReference"`
	ListingMismatches []listingMismatch `json:"listingMismatches"`
	Drift             *meetingapp.Drift `json:"drift,omitempty"`
}

// mergedDigests is listed's digests in one map by hash: documents and
// override records are both named by sha256, so they never collide.
func mergedDigests(listed meetingapp.Objects) map[string]string {
	out := make(map[string]string, len(listed.Documents)+len(listed.Overrides))
	for hash, digest := range listed.Documents {
		out[hash] = digest
	}
	for hash, digest := range listed.Overrides {
		out[hash] = digest
	}
	return out
}

func compareProjection(ctx context.Context, replay, reconcile, asJSON bool, stdout, stderr io.Writer) error {
	sides, err := openProjectionSides(ctx, stderr)
	if err != nil {
		return err
	}
	drift, err := sides.repair(ctx, replay, reconcile)
	if err != nil {
		return err
	}
	result, summary, err := sides.compare(ctx, replay, drift)
	if err != nil {
		return err
	}
	if err := reportProjection(ctx, result, summary, asJSON, stdout, stderr); err != nil {
		return err
	}
	if len(result.Mismatches)+len(result.ListingMismatches) > 0 {
		return cli.NewExitError(exitCapabilityFailure, fmt.Errorf("the projection differs on %d meetings and %d listed documents", len(result.Mismatches), len(result.ListingMismatches)))
	}
	return nil
}

// projectionSides is what compareProjection holds side by side: the
// projection and its listing, and custody's stored documents and the
// listing's reference.
type projectionSides struct {
	projected     *meetingapp.Projected
	listing       *pgprojection.Store
	data          objectstore.Store
	projection    meetingapp.Projection
	stored        []meetingdomain.StoredMeeting
	held          []meetingdomain.Override
	reference     *indexedCorpus
	referenceName string
}

// openProjectionSides opens the projection, custody's stored documents, the
// listing and its reference, in that order.
func openProjectionSides(ctx context.Context, stderr io.Writer) (projectionSides, error) {
	var sides projectionSides
	if _, configured := ctx.Value(projectionKey{}).(*corpusProjection); !configured {
		return sides, cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("$%s is unset: there is no meeting projection to compare", envCorpusDatabaseURL))
	}
	var err error
	if sides.projected, err = projectionIn(ctx, false); err != nil {
		return sides, cli.NewExitError(exitDependencyUnavailable, err)
	}
	if sides.data, err = dataStore(); err != nil {
		return sides, err
	}
	if sides.projection, sides.stored, sides.held, err = storedDocuments(ctx, sides.data); err != nil {
		return sides, err
	}
	if sides.listing, err = listingIn(ctx, false); err != nil {
		return sides, cli.NewExitError(exitDependencyUnavailable, err)
	}
	sides.reference, sides.referenceName, err = listingReference(ctx, sides.data, stderr)
	return sides, err
}

// repair replays the meetings and the listing from custody where replay
// asks, then reconciles the meetings where reconcile asks, answering the
// drift it repaired, nil where it was not asked.
func (s projectionSides) repair(ctx context.Context, replay, reconcile bool) (*meetingapp.Drift, error) {
	if replay {
		listed, err := listedObjects(ctx, s.data)
		if err != nil {
			return nil, err
		}
		if err := s.projected.Replay(ctx, s.stored, s.held, mergedDigests(listed)); err != nil {
			return nil, cli.NewExitError(exitDependencyUnavailable, err)
		}
		if err := replayListing(ctx, s.listing, s.reference); err != nil {
			return nil, err
		}
	}
	if !reconcile {
		return nil, nil
	}
	drift, err := reconcileProjection(ctx, s.projected, s.data)
	if err != nil {
		return nil, cli.NewExitError(exitDependencyUnavailable, err)
	}
	return &drift, nil
}

// compare compares the meetings and the listing with custody, answering
// the result and its one-line summary.
func (s projectionSides) compare(ctx context.Context, replay bool, drift *meetingapp.Drift) (projectionResult, string, error) {
	mismatches, err := s.projected.Compare(ctx, s.projection.Rows)
	if err != nil {
		return projectionResult{}, "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	listed, listingMismatches, err := compareListing(ctx, s.listing, s.reference)
	if err != nil {
		return projectionResult{}, "", cli.NewExitError(exitDependencyUnavailable, err)
	}
	result := projectionResult{
		SchemaVersion: projectionResultVersion, Replayed: replay, Documents: len(s.stored), Current: len(s.projection.Rows), Mismatches: mismatches,
		Listed: listed, ListingReference: s.referenceName, ListingMismatches: listingMismatches, Drift: drift,
	}
	summary := fmt.Sprintf("%d documents, %d current meetings, %d differ; %d listed, %d differ from the %s", result.Documents, result.Current, len(mismatches), listed, len(listingMismatches), s.referenceName)
	if drift != nil {
		summary += fmt.Sprintf("; reconciled %d read, %d gone, overrides changed: %t", len(drift.Read), len(drift.Gone), drift.Overrides)
	}
	return result, summary, nil
}

// reportProjection writes result as one console object to stdout, or as
// themed lines to stderr: the summary, then a caution for each mismatch.
func reportProjection(ctx context.Context, result projectionResult, summary string, asJSON bool, stdout, stderr io.Writer) error {
	if asJSON {
		status := console.StatusOK
		if len(result.Mismatches)+len(result.ListingMismatches) > 0 {
			status = console.StatusPartial
		}
		return console.Result{Operation: "corpus-projection", Status: status, Summary: summary, Data: result}.WriteJSON(stdout)
	}
	out, lines := theme.NewWriter(stderr), cliLines(ctx, stderr)
	cli.Writef(out, "%s\n", lines.Result("cappy-corpus", summary, ""))
	for _, mismatch := range result.Mismatches {
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", mismatch.Meeting+": "+mismatch.Reason))
	}
	for _, mismatch := range result.ListingMismatches {
		cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", "listing "+mismatch.Locator+": "+mismatch.Reason))
	}
	return nil
}

// listingReference is what the listing is compared with, and a replay
// loads: a gather of every source afresh.
func listingReference(ctx context.Context, data objectstore.Store, stderr io.Writer) (*indexedCorpus, string, error) {
	gathered, err := gatherCorpusIndex(ctx, data, stderr)
	return gathered, "custody", err
}

// replayListing replaces the listing whole with corpus, a gather of every
// source: how a new database is filled, a command's and never a request's.
func replayListing(ctx context.Context, listing *pgprojection.Store, corpus *indexedCorpus) error {
	rows, err := listingRows(corpus)
	if err != nil {
		return err
	}
	if err := listing.ReplayDocuments(ctx, listingClasses, rows); err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	return nil
}

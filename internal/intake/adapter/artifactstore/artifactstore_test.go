package artifactstore_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

const (
	teamsLocator = "MSMjMCMjMGE1ZjJmZjMtNGRjMy00*0*transcript"
	firstIntake  = domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	secondIntake = domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8b0")
	runID        = domain.RunRef("019fda81-83cf-72d1-bd4a-f55b6715f8af")
)

func request(body string, opts ...func(*artifactstore.Request)) artifactstore.Request {
	req := artifactstore.Request{
		IntakeID:     firstIntake,
		RunID:        runID,
		Source:       domain.Source{Kind: domain.SourceKindTeams, Locator: teamsLocator},
		ArtifactKind: "transcript",
		MediaType:    "text/vtt",
		CapturedAt:   time.Date(2026, 8, 12, 6, 15, 0, 0, time.UTC),
		Association: domain.Association{
			PairKey:             "00000000-0000-4000-8000-000000000001",
			OccurredAt:          time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC),
			OccurredAtSource:    domain.DateSourceProvided,
			OccurredAtPrecision: domain.DatePrecisionDateTime,
			Title:               "Acme trial interpretation",
		},
		Body: strings.NewReader(body),
	}
	for _, opt := range opts {
		opt(&req)
	}
	return req
}

func onChanged(policy artifactstore.OnChanged) func(*artifactstore.Request) {
	return func(r *artifactstore.Request) { r.OnChanged = policy }
}

func intakeID(id domain.IntakeID) func(*artifactstore.Request) {
	return func(r *artifactstore.Request) { r.IntakeID = id }
}

func TestPutStoresBytesAndSidecarTogether(t *testing.T) {
	root := t.TempDir()

	result, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), request("WEBVTT\r\n\r\n"))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}

	if result.Outcome != artifactstore.OutcomeCreated {
		t.Errorf("Outcome = %q, want created", result.Outcome)
	}
	if data, err := os.ReadFile(result.Path); err != nil || string(data) != "WEBVTT\r\n\r\n" {
		t.Errorf("stored bytes = %q, %v; want the body verbatim", data, err)
	}

	var sidecar map[string]any
	data, err := os.ReadFile(result.Path + ".intake.json")
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}
	if err := json.Unmarshal(data, &sidecar); err != nil {
		t.Fatalf("decode sidecar: %v", err)
	}
	if sidecar["runId"] != string(runID) {
		t.Errorf("sidecar runId = %v, want the capturing run", sidecar["runId"])
	}
	if result.Intake.Association.Title != "Acme trial interpretation" {
		t.Errorf("Association.Title = %q, want it carried through", result.Intake.Association.Title)
	}

	// The bytes land under the data root's intake/<kind> directory, which is
	// what makes the store one place rather than one per connector.
	if want := filepath.Join(root, "intake", "teams"); filepath.Dir(result.Path) != want {
		t.Errorf("stored under %q, want %q", filepath.Dir(result.Path), want)
	}
	// The extension keeps the store browsable; the identity is the hash.
	if filepath.Ext(result.Path) != ".vtt" {
		t.Errorf("stored path = %q, want a .vtt extension", result.Path)
	}
}

// The whole point of the daily refresh: the second run of an unchanged
// transcript must write nothing at all.
// A Teams recording has no hash Graph states, so the store measures one over
// the bytes as they stream past — the key a drive sweep later compares its own
// items against. The value is Graph's for a five-byte file reading "UTF-8".
func TestPutMeasuresTheQuickXorHashWhenAsked(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)
	result, err := store.Put(context.Background(),
		request("UTF-8", func(r *artifactstore.Request) { r.MeasureQuickXorHash = true }))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if got, want := result.Intake.Artifact.QuickXorHash, "VaCCEVqAAwAAAAAABQAAAAAAAAA="; got != want {
		t.Errorf("QuickXorHash = %q, want %q measured over the bytes", got, want)
	}

	read, err := store.Capture(context.Background(), result.Key)
	if err != nil {
		t.Fatalf("Capture() error = %v, want nil", err)
	}
	if read.Artifact.QuickXorHash != result.Intake.Artifact.QuickXorHash {
		t.Errorf("sidecar QuickXorHash = %q, want %q", read.Artifact.QuickXorHash, result.Intake.Artifact.QuickXorHash)
	}
}

// A drive item's hash is Graph's statement, recorded as stated; nothing asked
// for is nothing recorded.
func TestPutRecordsAStatedQuickXorHashAndNothingUnasked(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	stated, err := store.Put(context.Background(), request("UTF-8", func(r *artifactstore.Request) {
		r.QuickXorHash = "OIlJ82bZ6RHxc9Jm3jELvysT8Ko="
	}))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if stated.Intake.Artifact.QuickXorHash != "OIlJ82bZ6RHxc9Jm3jELvysT8Ko=" {
		t.Errorf("QuickXorHash = %q, want the stated value", stated.Intake.Artifact.QuickXorHash)
	}

	unasked, err := store.Put(context.Background(), request("WEBVTT\r\n\r\n", func(r *artifactstore.Request) {
		r.Source.Locator = "another"
	}))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if unasked.Intake.Artifact.QuickXorHash != "" {
		t.Errorf("QuickXorHash = %q, want none recorded", unasked.Intake.Artifact.QuickXorHash)
	}
}

func TestPutOnIdenticalBytesIsANoOp(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)

	first, err := store.Put(context.Background(), request("WEBVTT\r\n\r\n"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	before := snapshot(t, root)

	second, err := store.Put(context.Background(), request("WEBVTT\r\n\r\n", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	if second.Outcome != artifactstore.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged", second.Outcome)
	}
	if second.Path != first.Path {
		t.Errorf("Path = %q, want the already-stored %q", second.Path, first.Path)
	}
	// The first capture's identity survives: re-storing would rewrite the id and
	// the time, losing the record of when cappy actually took custody.
	if second.Intake.ID != firstIntake {
		t.Errorf("Intake.ID = %q, want the original capture's id", second.Intake.ID)
	}
	if after := snapshot(t, root); after != before {
		t.Errorf("the store changed on an unchanged re-fetch:\nbefore %s\nafter  %s", before, after)
	}
}

// Fail-closed is the default because the alternatives are discarding a
// corrected transcript or silently doubling an artifact.
func TestPutRefusesChangedBytesWithoutAPolicy(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	if _, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal")); err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	_, err := store.Put(context.Background(), request("WEBVTT\r\n\r\ncorrected", intakeID(secondIntake)))
	if !errors.Is(err, artifactstore.ErrChanged) {
		t.Errorf("Put() error = %v, want ErrChanged", err)
	}
}

func TestPutSkipRetainsTheStoredBytes(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	first, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	second, err := store.Put(context.Background(),
		request("WEBVTT\r\n\r\ncorrected", intakeID(secondIntake), onChanged(artifactstore.OnChangedSkip)))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	if second.Outcome != artifactstore.OutcomeSkipped {
		t.Errorf("Outcome = %q, want skipped", second.Outcome)
	}
	if data, _ := os.ReadFile(first.Path); string(data) != "WEBVTT\r\n\r\noriginal" {
		t.Errorf("stored bytes = %q, want the original retained", data)
	}
}

func TestPutCapturePublishesBesideTheOriginal(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)

	first, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	second, err := store.Put(context.Background(),
		request("WEBVTT\r\n\r\ncorrected", intakeID(secondIntake), onChanged(artifactstore.OnChangedCapture)))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	if second.Outcome != artifactstore.OutcomeCaptureNew {
		t.Errorf("Outcome = %q, want captured-new", second.Outcome)
	}
	if second.Path == first.Path {
		t.Fatal("the corrected capture overwrote the original's name")
	}
	if data, _ := os.ReadFile(first.Path); string(data) != "WEBVTT\r\n\r\noriginal" {
		t.Errorf("original bytes = %q, want them untouched", data)
	}
	if data, _ := os.ReadFile(second.Path); string(data) != "WEBVTT\r\n\r\ncorrected" {
		t.Errorf("new bytes = %q, want the corrected capture", data)
	}
	// Content-derived, so the name states which bytes it holds.
	if !strings.HasSuffix(second.Path, strings.TrimPrefix(second.Intake.Artifact.ContentHash, "sha256:")) {
		t.Errorf("Path = %q, want it to end in the content hash", second.Path)
	}
}

// Capture-as-new twice over the same corrected bytes must converge, not
// accumulate: the content-derived name is already taken by identical bytes.
func TestPutCaptureTwiceOverTheSameBytesConverges(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)

	if _, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal")); err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	if _, err := store.Put(context.Background(),
		request("WEBVTT\r\n\r\ncorrected", intakeID(secondIntake), onChanged(artifactstore.OnChangedCapture))); err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}
	before := snapshot(t, root)

	third, err := store.Put(context.Background(),
		request("WEBVTT\r\n\r\ncorrected", intakeID(secondIntake), onChanged(artifactstore.OnChangedCapture)))
	if err != nil {
		t.Fatalf("third Put() error = %v, want nil", err)
	}

	if third.Outcome != artifactstore.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged", third.Outcome)
	}
	if after := snapshot(t, root); after != before {
		t.Errorf("re-capturing the same corrected bytes changed the store:\nbefore %s\nafter  %s", before, after)
	}
}

// Two Graph locators that differ only in characters a filename cannot hold
// must not collide: one would look like a changed version of the other, and
// capture-as-new would file a whole second artifact under the first one's name.
func TestPutKeepsSimilarLocatorsApart(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	first, err := store.Put(context.Background(), request("first"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}

	other := func(r *artifactstore.Request) {
		r.Source.Locator = strings.ReplaceAll(teamsLocator, "*", "+")
		r.IntakeID = secondIntake
	}
	second, err := store.Put(context.Background(), request("second", other))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	if second.Path == first.Path {
		t.Fatalf("two locators collided on %q", first.Path)
	}
	if second.Outcome != artifactstore.OutcomeCreated {
		t.Errorf("Outcome = %q, want created — the second locator is a different artifact", second.Outcome)
	}
}

func TestPutRejectsAnUndecodableSidecar(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)

	first, err := store.Put(context.Background(), request("WEBVTT\r\n\r\n"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	if err := os.WriteFile(first.Path+".intake.json", []byte("{not json"), 0o644); err != nil {
		t.Fatalf("corrupt sidecar: %v", err)
	}

	// Bytes whose provenance cannot be read are not "nothing stored": treating
	// them that way would publish over an artifact cappy can no longer describe.
	if _, err := store.Put(context.Background(), request("WEBVTT\r\n\r\n")); err == nil {
		t.Error("Put() error = nil, want a refusal to act on an unreadable sidecar")
	}
}

// Two hosted refreshes can overlap, and the loser of the race must converge on
// the winner's capture rather than file its own. Both see no sidecar, both stage
// identical bytes, and one of them finds the name taken by the time it writes.
func TestPutConvergesWhenAnotherRunWonTheRace(t *testing.T) {
	root := t.TempDir()
	inner := localfs.New(root)

	// The other refresh, run inside the window between this one's look and its
	// write — which is the whole window the bug lived in.
	twin := func() {
		if _, err := artifactstore.New(inner, nil).Put(context.Background(), request("WEBVTT\r\n\r\nshared")); err != nil {
			t.Errorf("the other run's Put() error = %v, want nil", err)
		}
	}
	store := artifactstore.New(&racing{Store: inner, during: twin}, nil)

	raced, err := store.Put(context.Background(), request("WEBVTT\r\n\r\nshared", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}

	if raced.Outcome != artifactstore.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged: these bytes were already stored", raced.Outcome)
	}
	if raced.Intake.ID != firstIntake {
		t.Errorf("IntakeID = %q, want the winning run's %q — one artifact has one capture record", raced.Intake.ID, firstIntake)
	}

	held := strings.Fields(snapshot(t, root))
	if len(held) != 2 {
		t.Errorf("the store holds %v, want only the winner's bytes and sidecar", held)
	}
	for _, name := range held {
		if strings.Contains(name, strings.TrimPrefix(raced.Intake.Artifact.ContentHash, "sha256:")) {
			t.Errorf("%s duplicates the artifact under the content-addressed name", name)
		}
	}
}

// The deterministic test above covers a loser arriving after the winner has
// written both objects. Genuine concurrency also produces a loser arriving
// between them, which reads no sidecar, cannot tell an in-flight pair from an
// abandoned one, and opens a second lineage under the content-addressed name.
//
// What fits through that window is bounded at two, because these bytes have
// exactly two names and every run after the second converges on one of them.
// That bound is what this test pins. Excluding the second run outright is not
// something this package can do — two runs that have both read no sidecar have
// both already decided — and it is not where the decision belongs:
// internal/platform/lease excludes them for a whole refresh, which is where
// cmd/cappy-worker takes it. Asserting one capture here would assert a property this
// package does not have.
func TestPutUnderConcurrencyIsBoundedToTwoNames(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)

	const runs = 8
	results := make([]artifactstore.Result, runs)
	errs := make([]error, runs)

	var ready, done sync.WaitGroup
	ready.Add(runs)
	done.Add(runs)
	start := make(chan struct{})
	for i := range runs {
		go func() {
			defer done.Done()
			// Every run distinct, so a converged result names which one won.
			req := request("WEBVTT\r\n\r\nshared", intakeID(nthIntake(i)))
			ready.Done()
			<-start
			results[i], errs[i] = store.Put(context.Background(), req)
		}()
	}
	ready.Wait()
	close(start)
	done.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("run %d Put() error = %v, want nil", i, err)
		}
	}

	// Two pairs at the very most, whatever the number of runs.
	held := strings.Fields(snapshot(t, root))
	if len(held) > 4 {
		t.Errorf("%d runs left %d objects, want at most two artifacts and their sidecars:\n%s",
			runs, len(held), strings.Join(held, "\n"))
	}

	filed := make(map[domain.IntakeID]bool, runs)
	for _, result := range results {
		filed[result.Intake.ID] = true
		// Whatever came through the window holds the same bytes, which is what
		// lets the meeting layer merge the two into one meeting
		// (internal/meeting/domain). A second *hash* would be a
		// different failure entirely.
		if result.Intake.Artifact.ContentHash != results[0].Intake.Artifact.ContentHash {
			t.Fatalf("ContentHash = %q and %q from identical bytes",
				result.Intake.Artifact.ContentHash, results[0].Intake.Artifact.ContentHash)
		}
	}
	if len(filed) > 2 {
		t.Errorf("%d runs filed %d distinct captures, want at most 2", runs, len(filed))
	}
}

func nthIntake(n int) domain.IntakeID {
	return domain.IntakeID(string(firstIntake)[:len(firstIntake)-1] + strconv.FormatInt(int64(n), 16))
}

// Bytes with no sidecar are the leftovers of a run interrupted mid-pair. What
// they hold cannot be known without downloading them, so they are stepped over
// rather than adopted.
func TestPutStepsOverBytesWithNoSidecar(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	interrupted, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	if err := os.Remove(interrupted.Path + ".intake.json"); err != nil {
		t.Fatalf("remove the sidecar: %v", err)
	}

	repaired, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	if repaired.Outcome != artifactstore.OutcomeCreated {
		t.Errorf("Outcome = %q, want created", repaired.Outcome)
	}
	if repaired.Path == interrupted.Path {
		t.Error("the repair wrote a sidecar beside bytes nobody checked")
	}
	if !strings.HasSuffix(repaired.Path, strings.TrimPrefix(repaired.Intake.Artifact.ContentHash, "sha256:")) {
		t.Errorf("Path = %q, want the content-addressed name", repaired.Path)
	}
}

// racing runs during, once, just before the first artifact write goes out. The
// sidecar writes are left alone: it is the artifact create that has to cope with
// finding its name taken.
type racing struct {
	objectstore.Store
	during func()
	once   sync.Once
}

func (r *racing) Create(ctx context.Context, key string, body io.Reader) error {
	if !strings.HasSuffix(key, ".intake.json") {
		r.once.Do(r.during)
	}
	return r.Store.Create(ctx, key, body)
}

func TestPutHonoursACanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := artifactstore.New(localfs.New(t.TempDir()), nil).Put(ctx, request("WEBVTT")); !errors.Is(err, context.Canceled) {
		t.Errorf("Put() error = %v, want it to wrap context.Canceled", err)
	}
}

// snapshot renders every file under root with its size, so a test can assert
// that a run wrote nothing — including that it left no staging debris.
func snapshot(t *testing.T, root string) string {
	t.Helper()

	var out []string
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		out = append(out, rel+":"+strconv.FormatInt(info.Size(), 10))
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return strings.Join(out, " ")
}

// TestHeldAnswersFromTheSidecarWithoutTheBytes is the fix for a re-read of an
// archive documented as frozen and demonstrably not: the legacy archive has lost 47 of the
// 425 files its own group records reference, every one of them a recording
// already in cappy's custody from the first import.
//
// Put cannot answer that. It hashes a body to decide, and there is no body when
// the source file is gone — so an importer re-run failed on bytes the store was
// already holding.
func TestHeldAnswersFromTheSidecarWithoutTheBytes(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)
	ctx := context.Background()

	stored, err := store.Put(ctx, request("WEBVTT\r\n\r\nthe words"))
	if err != nil {
		t.Fatalf("Put: %v", err)
	}

	// The same request minus the body — all a caller has left when the source
	// has gone.
	lookup := request("")
	lookup.Body = nil

	held, ok, err := store.Held(ctx, lookup)
	if err != nil {
		t.Fatalf("Held: %v", err)
	}
	if !ok {
		t.Fatal("Held reported nothing for bytes the store holds; a re-run would fail on its own custody")
	}
	if held.Outcome != artifactstore.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged: nothing was written", held.Outcome)
	}
	if held.Intake.ID != stored.Intake.ID {
		t.Errorf("ID = %q, want the original capture's %q — the record of when custody was taken",
			held.Intake.ID, stored.Intake.ID)
	}
	if held.Intake.Artifact.ContentHash != stored.Intake.Artifact.ContentHash {
		t.Errorf("ContentHash = %q, want the hash cappy computed itself: %q",
			held.Intake.Artifact.ContentHash, stored.Intake.Artifact.ContentHash)
	}
	if held.Key != stored.Key || held.Path != stored.Path {
		t.Errorf("Held located %q/%q, want the stored %q/%q", held.Key, held.Path, stored.Key, stored.Path)
	}
}

// TestHeldReportsNothingForALocatorNeverCaptured keeps the fallback narrow.
// Bytes that reached no store exist nowhere cappy can read, and a caller must
// be able to tell that from custody it actually has.
func TestHeldReportsNothingForALocatorNeverCaptured(t *testing.T) {
	t.Parallel()

	store := artifactstore.New(localfs.New(t.TempDir()), nil)
	ctx := context.Background()

	if _, err := store.Put(ctx, request("WEBVTT\r\n\r\nthe words")); err != nil {
		t.Fatalf("Put: %v", err)
	}

	absent := request("")
	absent.Body = nil
	absent.Source.Locator = "never-captured"

	if _, ok, err := store.Held(ctx, absent); err != nil || ok {
		t.Errorf("Held on an unknown locator = %v, %v; want a miss and no error", ok, err)
	}
}

// List names the captures of one kind, and a kind nothing has swept is an
// empty list rather than a failure.
func TestListNamesEveryCaptureOfOneKind(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)
	ctx := context.Background()

	first, err := store.Put(ctx, request("one", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C1/messages/1"}
	}))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if _, err := store.Put(ctx, request("two", func(r *artifactstore.Request) {
		r.IntakeID = secondIntake
		r.Source = domain.Source{Kind: domain.SourceKindHubSpot, Locator: "hubspot/threads/7/messages/2"}
	})); err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	keys, err := store.List(ctx, domain.SourceKindSlack)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(keys) != 1 || keys[0] != first.Key {
		t.Errorf("List(slack) = %v, want [%s]", keys, first.Key)
	}

	empty, err := store.List(ctx, domain.SourceKindOneDrive)
	if err != nil {
		t.Fatalf("List() over an unswept kind error = %v, want nil", err)
	}
	if len(empty) != 0 {
		t.Errorf("List(onedrive) = %v, want nothing", empty)
	}
}

// The sidecars and not the bytes, which is what keeps an interrupted capture
// off a reader's screen: the pair is written bytes-first, so an artifact with
// no sidecar is something cappy has no record of taking custody of.
func TestListNamesNoArtifactThatHasNoSidecar(t *testing.T) {
	root := t.TempDir()
	objects := localfs.New(root)
	store := artifactstore.New(objects, nil)
	ctx := context.Background()

	if err := objects.Create(ctx, "intake/slack/orphan.json", strings.NewReader("{}")); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	keys, err := store.List(ctx, domain.SourceKindSlack)
	if err != nil {
		t.Fatalf("List() error = %v", err)
	}
	if len(keys) != 0 {
		t.Errorf("List() = %v, want nothing: those bytes have no capture record", keys)
	}
}

// Proposed names only the captures a proposal sits beside.
func TestProposedNamesTheCapturesAProposalSitsBeside(t *testing.T) {
	objects := localfs.New(t.TempDir())
	store := artifactstore.New(objects, nil)
	ctx := context.Background()

	first, err := store.Put(ctx, request("one", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C1/messages/1"}
	}))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if _, err := store.Put(ctx, request("two", func(r *artifactstore.Request) {
		r.IntakeID = secondIntake
		r.Source = domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C1/messages/2"}
	})); err != nil {
		t.Fatalf("Put() error = %v", err)
	}
	if err := objects.Create(ctx, artifactstore.ProposalKey(first.Key), strings.NewReader("{}")); err != nil {
		t.Fatalf("Create() error = %v", err)
	}

	keys, err := store.Proposed(ctx, domain.SourceKindSlack)
	if err != nil {
		t.Fatalf("Proposed() error = %v", err)
	}
	if len(keys) != 1 || keys[0] != first.Key {
		t.Errorf("Proposed(slack) = %v, want [%s]", keys, first.Key)
	}
}

// Capture is the read half of Put and reads back what Put wrote, including the
// association only the fetch could have known.
func TestCaptureReadsBackWhatPutRecorded(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)
	ctx := context.Background()

	stored, err := store.Put(ctx, request("one", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindSlack, Locator: "slack/channels/C1/messages/1"}
	}))
	if err != nil {
		t.Fatalf("Put() error = %v", err)
	}

	intake, err := store.Capture(ctx, stored.Key)
	if err != nil {
		t.Fatalf("Capture() error = %v", err)
	}
	if intake.ID != stored.Intake.ID || intake.Source != stored.Intake.Source {
		t.Errorf("Capture() = %+v, want the capture Put recorded %+v", intake, stored.Intake)
	}
	if !intake.Association.OccurredAt.Equal(stored.Intake.Association.OccurredAt) {
		t.Errorf("occurredAt = %v, want %v", intake.Association.OccurredAt, stored.Intake.Association.OccurredAt)
	}
}

// A key with no sidecar is an error and never a zero Intake: a caller given
// one could not tell "mario holds no record of this" from "the record says
// nothing".
func TestCaptureRefusesAKeyWithNoSidecar(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	if _, err := store.Capture(context.Background(), "intake/slack/nothing.json"); err == nil {
		t.Fatal("Capture() error = nil, want a refusal")
	}
}

// The one removal custody allows takes a drive capture's sidecar and bytes, and
// refuses any other source's key outright, whatever the caller believed.
func TestRemoveDriveTwinTakesOnlyADriveCapture(t *testing.T) {
	objects := objectstoretest.NewMemory()
	store := artifactstore.New(objects, nil)
	drive, err := store.Put(context.Background(), request("mp4", func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindOneDrive, Locator: "01NT6JLH22DZFPVUYJCZCLOS5QANJJ7IWT"}
	}))
	if err != nil {
		t.Fatalf("Put(drive) error = %v", err)
	}
	teams, err := store.Put(context.Background(), request("mp4", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("Put(teams) error = %v", err)
	}

	if err := store.RemoveDriveTwin(context.Background(), teams.Key); err == nil {
		t.Error("RemoveDriveTwin(teams) error = nil, want a refusal")
	}
	if err := store.RemoveDriveTwin(context.Background(), drive.Key); err != nil {
		t.Fatalf("RemoveDriveTwin(drive) error = %v, want nil", err)
	}

	keys, err := objects.List(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{teams.Key, artifactstore.SidecarKey(teams.Key)}
	if strings.Join(keys, ",") != strings.Join(want, ",") {
		t.Errorf("store holds %v, want only the Teams pair %v", keys, want)
	}
}

// An agent session's own sidecar lands beside its bytes, the first capture's
// and a changed capture's alike, before the intake sidecar that makes either
// a capture.
func TestPutWritesAnAgentSessionSidecarBesideTheBytes(t *testing.T) {
	root := t.TempDir()
	store := artifactstore.New(localfs.New(root), nil)
	session := func(body, sidecar string) artifactstore.Request {
		return request(body, onChanged(artifactstore.OnChangedCapture), func(r *artifactstore.Request) {
			r.Source = domain.Source{Kind: domain.SourceKindSessions, Locator: "/Users/operator/.claude/projects/p/s.jsonl"}
			r.ArtifactKind, r.MediaType = "session", "application/jsonl"
			r.AgentSession = []byte(sidecar)
		})
	}
	for _, tt := range []struct{ body, sidecar string }{{"{}\n", `{"first":true}`}, {"{}\n{}\n", `{"second":true}`}} {
		result, err := store.Put(context.Background(), session(tt.body, tt.sidecar))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(artifactstore.AgentSessionKey(result.Key)))); err != nil || string(got) != tt.sidecar {
			t.Errorf("agent-session sidecar beside %s = %q, %v; want %q", result.Key, got, err, tt.sidecar)
		}
	}
}

// A repaired capture fetched again, its orphan still in the way, steps over
// onto the content-addressed name and finds a complete pair there: the
// capture already held, by its own id, and nothing written.
func TestPutOverAStillOrphanedNameConvergesOnTheRepair(t *testing.T) {
	store := artifactstore.New(localfs.New(t.TempDir()), nil)

	interrupted, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal"))
	if err != nil {
		t.Fatalf("first Put() error = %v, want nil", err)
	}
	if err := os.Remove(interrupted.Path + ".intake.json"); err != nil {
		t.Fatalf("remove the sidecar: %v", err)
	}
	repaired, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal", intakeID(secondIntake)))
	if err != nil {
		t.Fatalf("second Put() error = %v, want nil", err)
	}

	again, err := store.Put(context.Background(), request("WEBVTT\r\n\r\noriginal", intakeID(nthIntake(3))))
	if err != nil {
		t.Fatalf("third Put() error = %v, want nil", err)
	}
	if again.Outcome != artifactstore.OutcomeUnchanged {
		t.Errorf("Outcome = %q, want unchanged", again.Outcome)
	}
	if again.Key != repaired.Key || again.Intake.ID != secondIntake {
		t.Errorf("third Put() = %s as %s, want %s as %s", again.Key, again.Intake.ID, repaired.Key, secondIntake)
	}
}

// An agent-session sidecar an interrupted run already left beside these bytes
// is kept, never rewritten, and does not stop the capture completing.
func TestPutKeepsAnAgentSessionSidecarAlreadyThere(t *testing.T) {
	session := func(r *artifactstore.Request) {
		r.Source = domain.Source{Kind: domain.SourceKindSessions, Locator: "/Users/operator/.claude/projects/p/s.jsonl"}
		r.ArtifactKind, r.MediaType = "session", "application/jsonl"
		r.AgentSession = []byte(`{"retried":true}`)
	}
	probe, err := artifactstore.New(localfs.New(t.TempDir()), nil).Put(context.Background(), request("{}\n", session))
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	left := filepath.Join(root, filepath.FromSlash(artifactstore.AgentSessionKey(probe.Key)))
	if err := os.MkdirAll(filepath.Dir(left), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(left, []byte(`{"interrupted":true}`), 0o600); err != nil {
		t.Fatal(err)
	}

	result, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), request("{}\n", session))
	if err != nil {
		t.Fatalf("Put() error = %v, want nil", err)
	}
	if result.Outcome != artifactstore.OutcomeCreated || result.Key != probe.Key {
		t.Errorf("Put() = %s at %s, want created at %s", result.Outcome, result.Key, probe.Key)
	}
	if got, err := os.ReadFile(left); err != nil || string(got) != `{"interrupted":true}` {
		t.Errorf("agent-session sidecar = %q, %v; want the interrupted run's kept", got, err)
	}
}

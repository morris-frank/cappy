package onedrive_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/progress"
)

// berlin is the operator's zone in summer, spelled as a fixed offset rather
// than loaded by name: what these tests are about is that a zone is applied at
// all, and depending on the host's zone database to prove it would make them
// fail on a machine that has none.
var berlin = time.FixedZone("CEST", 2*60*60)

var organizers = []onedrive.Organizer{
	{ID: "user-fraser", UPN: "fraser@acme.test", Name: "Mara Fraser"},
	{ID: "user-vos", UPN: "vos@acme.test", Name: "Tess Vos"},
}

// drive is a fixture-backed stand-in for one tenant's OneDrive.
//
// It is a *German* tenant, because that is the one cappy is for: the drive root
// holds "Aufnahmen", and a connector that addresses /Recordings by path
// finds nothing here. Only user-fraser has ever recorded a meeting, and
// user-vos's drive is empty of folders — which is the ordinary shape.
type drive struct {
	*httptest.Server
	t *testing.T

	// fail, when set for an account id, is the status their drive answers with
	// instead of a fixture.
	fail map[string]int
	// noDrive, when set for an account id, 404s everything: an account that has
	// never been given a OneDrive at all.
	noDrive map[string]bool
	// pages, when set, answers the recordings folder with items cut from a
	// real drive's delta pages rather than recordings.json: two pages joined
	// by @odata.nextLink, every item carrying the hash Graph stated for it.
	pages bool
}

func newDrive(t *testing.T) *drive {
	t.Helper()

	d := &drive{t: t, fail: map[string]int{}, noDrive: map[string]bool{}}
	d.Server = httptest.NewServer(http.HandlerFunc(d.serve))
	t.Cleanup(d.Close)
	return d
}

func (d *drive) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path

	account := ""
	if parts := strings.Split(strings.Trim(path, "/"), "/"); len(parts) >= 2 && parts[0] == "users" {
		account = parts[1]
	}

	if status, forced := d.fail[account]; forced {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, `{"error":{"code":"Forced","message":"fixture failure"}}`)
		return
	}
	if d.noDrive[account] {
		d.notFound(w)
		return
	}

	switch {
	case strings.HasSuffix(path, "/content"):
		_, _ = io.WriteString(w, "\x00\x00\x00\x18ftypmp42 fixture recording "+filepath.Base(filepath.Dir(path)))
	case strings.HasSuffix(path, "/drive/root/children"):
		if account != "user-fraser" {
			// A drive with no folders at all. Not an error — it is an answer,
			// and it is the answer most accounts give.
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"value":[]}`)
			return
		}
		d.write(w, "root.json")
	case strings.HasSuffix(path, "/drive/items/folder-recordings/children") && d.pages:
		d.write(w, "delta.page-001.json")
	case strings.HasSuffix(path, "/root/delta"):
		d.write(w, "delta.page-002.json")
	case strings.HasSuffix(path, "/drive/items/folder-recordings/children"):
		d.write(w, "recordings.json")
	default:
		d.notFound(w)
	}
}

func (d *drive) write(w http.ResponseWriter, name string) {
	d.t.Helper()

	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "onedrive", name))
	if err != nil {
		d.t.Fatalf("read fixture: %v", err)
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(strings.ReplaceAll(string(data), "GRAPH", d.URL)))
}

func (d *drive) notFound(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusNotFound)
	_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"not found"}}`)
}

// heldToken is a refresh token the fixture login server takes at its word.
type heldToken struct{}

func (heldToken) Read(context.Context) (string, bool, error) { return "fixture-refresh", true, nil }
func (heldToken) Write(context.Context, string) error        { return nil }

func newConnector(t *testing.T, d *drive, opts ...onedrive.Option) *onedrive.Connector {
	t.Helper()

	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fixture-token","expires_in":3600}`)
	}))
	t.Cleanup(login.Close)

	return onedrive.New(msgraph.New(
		msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: heldToken{}},
		msgraph.WithBaseURL(d.URL),
		msgraph.WithLoginURL(login.URL),
	), berlin, opts...)
}

func collect(t *testing.T, d *drive, since time.Time) []onedrive.AccountResult {
	t.Helper()

	results, err := newConnector(t, d).Collect(context.Background(), organizers, since)
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	return results
}

func found(t *testing.T, results []onedrive.AccountResult) map[string]onedrive.Discovered {
	t.Helper()

	byLocator := make(map[string]onedrive.Discovered)
	for _, result := range results {
		for _, artifact := range result.Discovered {
			byLocator[artifact.Locator] = artifact
		}
	}
	return byLocator
}

// The filename is the whole of the evidence a drive item carries, so this is
// the test that says what cappy is willing to conclude from it.
func TestARecordingIsDatedAndTitledFromItsFilename(t *testing.T) {
	artifacts := found(t, collect(t, newDrive(t), time.Time{}))

	briefing, ok := artifacts["drive-recording-partner-briefing"]
	if !ok {
		t.Fatalf("the partner briefing was not discovered; found %v", locators(artifacts))
	}

	if briefing.Kind != onedrive.KindRecording || briefing.MediaType != "video/mp4" {
		t.Errorf("Kind/MediaType = %q/%q, want recording/video/mp4", briefing.Kind, briefing.MediaType)
	}

	association := briefing.Association
	// 15:00 in the operator's zone, which is 13:00 UTC. Reading the stamp as
	// UTC would file an evening meeting under the following day.
	if want := time.Date(2026, 8, 6, 13, 0, 0, 0, time.UTC); !association.OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want the filename stamp resolved in the operator's zone %v",
			association.OccurredAt, want)
	}
	if association.OccurredAtSource != domain.DateSourceFilenameParsed {
		t.Errorf("OccurredAtSource = %q, want filename-parsed", association.OccurredAtSource)
	}
	// The stamp states when the recording started, not when the meeting did,
	// and it states no offset of its own. The day survives that; the instant
	// does not.
	if association.OccurredAtPrecision != domain.DatePrecisionDate {
		t.Errorf("OccurredAtPrecision = %q, want date", association.OccurredAtPrecision)
	}

	// Everything before the stamp is the subject. What follows it is localised
	// per tenant — this fixture's is German — and matching it would find
	// nothing outside an English tenant.
	if association.Title != "Partner briefing — inoculant supply" {
		t.Errorf("Title = %q, want the subject before the stamp", association.Title)
	}
	if !strings.HasSuffix(association.SourceURL, "partner-briefing.mp4") {
		t.Errorf("SourceURL = %q, want the item's webUrl", association.SourceURL)
	}
}

// Teams stamps newer recordings with a trailing UTC, and the two forms sit side
// by side in one folder — a live tenant had ten of sixty-two in the newer form.
// Both halves of this are real regressions: the original pattern required a
// hyphen straight after the digits and so skipped those ten outright, and the
// suffix changes what the digits mean — read as the organizer's wall clock,
// this late-evening recording lands on the day before the one it happened on.
func TestAUTCStampedRecordingIsReadInUTC(t *testing.T) {
	artifacts := found(t, collect(t, newDrive(t), time.Time{}))

	leadership, ok := artifacts["drive-recording-late-leadership"]
	if !ok {
		t.Fatalf("the UTC-stamped recording was not discovered; found %v", locators(artifacts))
	}

	if want := time.Date(2026, 8, 7, 22, 30, 0, 0, time.UTC); !leadership.Association.OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want the stamp read in UTC %v (read as Berlin it is a day earlier)",
			leadership.Association.OccurredAt, want)
	}
	if leadership.Association.Title != "Weekly leadership" {
		t.Errorf("Title = %q, want the subject before the stamp", leadership.Association.Title)
	}
}

// Graph states a QuickXorHash for every file in a business drive, and it is the
// one fact about the bytes a sweep has before downloading them — which is what
// lets it recognise a recording cappy already holds. Read from real delta
// pages, across the nextLink that joins them.
func TestADriveRecordingCarriesTheQuickXorHashGraphStated(t *testing.T) {
	d := newDrive(t)
	d.pages = true
	artifacts := found(t, collect(t, d, time.Time{}))

	for locator, want := range map[string]string{
		"01S7LZVMFW3QQZ2SL7EJAYGXZPZV7GI67G": "fsjvTYG0fLgi655zNfjHox3+Xac=",
		"01S7LZVMF7IQCDRBZKLJB3KBIZZ5V54L7B": "bCS1wdETFBm3sO7smrO9TeMyVIQ=",
		"01S7LZVMABU6WBBLIBZFBLKDNBPROFDOQ2": "F7GdnvHy/MrZVPN3DH5e7cUpgsk=",
	} {
		artifact, ok := artifacts[locator]
		if !ok {
			t.Errorf("%s was not discovered; found %v", locator, locators(artifacts))
			continue
		}
		if artifact.QuickXorHash != want {
			t.Errorf("%s QuickXorHash = %q, want Graph's %q", locator, artifact.QuickXorHash, want)
		}
	}
}

// A drive item states no meeting identifiers. Deriving one from the filename
// would be precisely the heuristic merge the hard identifiers forbid, so the
// only thing this recording can ever merge on is its bytes.
func TestADriveRecordingAssertsNoMeetingIdentifiers(t *testing.T) {
	artifacts := found(t, collect(t, newDrive(t), time.Time{}))

	association := artifacts["drive-recording-trial-review"].Association
	if association.PairKey != "" || association.OccurrenceKey != "" || association.SeriesKey != "" {
		t.Errorf("identifiers = %q/%q/%q, want none: the drive asserts no meeting identity",
			association.PairKey, association.OccurrenceKey, association.SeriesKey)
	}
}

// A drive holds whatever its owner put in it. A file with no stamp has no date,
// and capturing it would produce one quarantined meeting per stray document.
func TestFilesThatAreNotRecordingsAreLeftAlone(t *testing.T) {
	artifacts := found(t, collect(t, newDrive(t), time.Time{}))

	for _, unwanted := range []string{"drive-field-notes", "drive-archive-folder"} {
		if _, ok := artifacts[unwanted]; ok {
			t.Errorf("%s was captured; only a file cappy can date is a recording", unwanted)
		}
	}
	if len(artifacts) != 3 {
		t.Errorf("captured %v, want only the three recordings", locators(artifacts))
	}
}

// The cutoff is what makes the daily refresh cheap. It reads the item's own
// createdDateTime — when the recording appeared — not the day in its name,
// which can be months earlier for a file somebody re-uploaded.
func TestItemsOlderThanTheCutoffAreNotDiscovered(t *testing.T) {
	since := time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC)
	artifacts := found(t, collect(t, newDrive(t), since))

	if _, ok := artifacts["drive-recording-trial-review"]; ok {
		t.Error("a recording created before the cutoff was discovered again")
	}
	if _, ok := artifacts["drive-recording-partner-briefing"]; !ok {
		t.Errorf("the recording after the cutoff was lost; found %v", locators(artifacts))
	}
}

// The regression this package exists to not have: Teams names the recordings
// folder in the drive's own language, and the target tenant is German. A
// connector that addresses /Recordings by path 404s on every account here, and
// a 404 is an ordinary "nothing recorded" — so the whole tenant reports empty
// and the run still exits 0.
func TestTheRecordingsFolderIsFoundInTheDrivesOwnLanguage(t *testing.T) {
	artifacts := found(t, collect(t, newDrive(t), time.Time{}))

	if len(artifacts) == 0 {
		t.Fatal("a German drive yielded nothing: the folder is being addressed by an English name")
	}
	if _, ok := artifacts["drive-recording-trial-review"]; !ok {
		t.Errorf("found %v, want the recordings inside Aufnahmen", locators(artifacts))
	}
}

// Most accounts in a tenant have never recorded a meeting, so their drive holds
// no such folder. Reporting that as a failure would make an ordinary tenant
// look broken and hold the watermark back for everyone — but it must say what
// it looked for, because the other thing an empty answer can mean is a language
// nobody has added yet.
func TestAnAccountWithNoRecordingsFolderIsSkippedAndSaysWhatItLookedFor(t *testing.T) {
	for _, result := range collect(t, newDrive(t), time.Time{}) {
		if result.Organizer.ID != "user-vos" {
			continue
		}
		if result.Status != onedrive.StatusSkipped {
			t.Errorf("Status = %q (%s), want skipped", result.Status, result.Reason)
		}
		for _, name := range []string{"Recordings", "Aufnahmen"} {
			if !strings.Contains(result.Reason, name) {
				t.Errorf("Reason = %q, want it to name %q as one of the folders cappy looked for",
					result.Reason, name)
			}
		}
	}
}

// A file called "Recordings" is a file. Only the folder facet makes something a
// folder, and listing a file's children is a 400 cappy would report as a
// failure for an account that is perfectly fine.
func TestAFileNamedLikeTheFolderIsNotTheFolder(t *testing.T) {
	// The fixture drive root holds both "Aufnahmen" (a folder) and
	// "Recordings" (a text file). Matching on name alone would find two.
	for _, result := range collect(t, newDrive(t), time.Time{}) {
		if result.Organizer.ID == "user-fraser" && result.Status != onedrive.StatusOK {
			t.Errorf("Status = %q (%s), want ok: the file named Recordings was listed as a folder",
				result.Status, result.Reason)
		}
	}
}

// An account with no OneDrive at all is a different fact from one whose drive
// holds no recordings, and both are skips rather than failures.
func TestAnAccountWithNoDriveIsSkipped(t *testing.T) {
	d := newDrive(t)
	d.noDrive["user-vos"] = true

	for _, result := range collect(t, d, time.Time{}) {
		if result.Organizer.ID != "user-vos" {
			continue
		}
		if result.Status != onedrive.StatusSkipped || !strings.Contains(result.Reason, "no drive") {
			t.Errorf("Status/Reason = %q/%q, want a skip naming the missing drive", result.Status, result.Reason)
		}
	}
}

func TestOneThrottledDrivePreservesTheOthers(t *testing.T) {
	d := newDrive(t)
	d.fail["user-vos"] = http.StatusTooManyRequests

	var failed, ok int
	for _, result := range collect(t, d, time.Time{}) {
		switch result.Status {
		case onedrive.StatusFailed:
			failed++
			if len(result.Discovered) != 0 {
				t.Errorf("a failed drive reported %d recordings; unknown is not empty", len(result.Discovered))
			}
			if strings.Contains(result.Reason, "Bearer") || strings.Contains(result.Reason, "$select") {
				t.Errorf("Reason = %q, want no credential or query detail", result.Reason)
			}
		case onedrive.StatusOK:
			ok++
			if len(result.Discovered) == 0 {
				t.Error("the working drive lost its recordings")
			}
		}
	}

	if failed != 1 || ok != 1 {
		t.Errorf("failed = %d, ok = %d; want one of each", failed, ok)
	}
}

func TestFetchStreamsTheRecordingBytes(t *testing.T) {
	d := newDrive(t)
	connector := newConnector(t, d)

	artifacts := found(t, collect(t, d, time.Time{}))
	body, err := connector.Fetch(context.Background(), artifacts["drive-recording-trial-review"])
	if err != nil {
		t.Fatalf("Fetch() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	// Fetched through the Graph item endpoint rather than the item's own
	// pre-authenticated downloadUrl, which would have expired mid-sweep.
	if !strings.Contains(string(data), "drive-recording-trial-review") {
		t.Errorf("body = %q, want the item's own bytes", data)
	}
}

func locators(artifacts map[string]onedrive.Discovered) []string {
	out := make([]string, 0, len(artifacts))
	for locator := range artifacts {
		out = append(out, locator)
	}
	return out
}

// recordingSweep keeps what a sweep reported. Drives are read concurrently, so
// this holds a mutex for the same reason the real reporter does.
type recordingSweep struct {
	mu       sync.Mutex
	total    int
	accounts []progress.Account
}

func (r *recordingSweep) Accounts(total int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.total += total
}

func (r *recordingSweep) AccountRead(account progress.Account) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts = append(r.accounts, account)
}

// The drive sweep reports the same facts the Teams sweep does, through the same
// port — which is what lets one reporter count both without a wrapper between
// them. This asserts the report matches the result it came from.
func TestCollectReportsEveryAccountThroughTheSharedPort(t *testing.T) {
	reporter := &recordingSweep{}

	results, err := newConnector(t, newDrive(t), onedrive.WithProgress(reporter)).
		Collect(context.Background(), organizers, time.Time{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	if reporter.total != len(results) {
		t.Errorf("Accounts(total) summed to %d, want %d", reporter.total, len(results))
	}
	if len(reporter.accounts) != len(results) {
		t.Fatalf("AccountRead called %d times, want %d — one per account", len(reporter.accounts), len(results))
	}

	reported := make(map[string]progress.Account, len(reporter.accounts))
	for _, account := range reporter.accounts {
		reported[account.UPN] = account
	}
	for _, result := range results {
		got, ok := reported[result.Organizer.UPN]
		if !ok {
			t.Fatalf("no report for %s", result.Organizer.UPN)
		}
		if got.Status != progress.Status(result.Status) {
			t.Errorf("%s reported status %q, want %q", got.UPN, got.Status, result.Status)
		}
		if got.Reason != result.Reason {
			t.Errorf("%s reported reason %q, want %q", got.UPN, got.Reason, result.Reason)
		}
		if got.Found != len(result.Discovered) {
			t.Errorf("%s reported %d found, want %d", got.UPN, got.Found, len(result.Discovered))
		}
	}
}

// TestStatusMatchesTheProgressVocabulary keeps the two spellings of the same
// three outcomes in step. The connector converts one to the other by value, so a
// fourth value added here and not there would reach a reporter as a status
// nothing recognises.
func TestStatusMatchesTheProgressVocabulary(t *testing.T) {
	for _, pair := range []struct {
		own    onedrive.Status
		shared progress.Status
	}{
		{onedrive.StatusOK, progress.StatusOK},
		{onedrive.StatusSkipped, progress.StatusSkipped},
		{onedrive.StatusFailed, progress.StatusFailed},
	} {
		if string(pair.own) != string(pair.shared) {
			t.Errorf("onedrive.Status %q is not progress.Status %q", pair.own, pair.shared)
		}
	}
}

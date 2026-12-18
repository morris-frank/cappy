package jamie_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "jamie", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// fakeJamie answers the two meeting procedures from testdata/jamie under the
// route set the key's scope names, the listing paged by its cursor, and
// records what was asked. A key on the other route set is Jamie's 403.
type fakeJamie struct {
	t       *testing.T
	mu      sync.Mutex
	asked   []string
	listed  []map[string]any
	fetched []string
}

// routes is the route set each fixture key is scoped to, as Jamie's API docs
// name them: a personal key /me, a workspace key /workspace.
var routes = map[string]string{"personal-key": "/me/", "workspace-key": "/workspace/"}

func (f *fakeJamie) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	prefix, ok := routes[r.Header.Get("x-api-key")]
	if r.Method != http.MethodGet || !ok {
		http.Error(w, "unexpected request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.asked = append(f.asked, r.URL.Path)
	procedure, scoped := strings.CutPrefix(r.URL.Path, prefix)
	if !scoped {
		w.WriteHeader(http.StatusForbidden)
		if prefix == "/workspace/" {
			_, _ = w.Write(fixture(f.t, "workspace-key.json"))
		}
		return
	}
	var input struct {
		JSON map[string]any `json:"json"`
	}
	if err := json.Unmarshal([]byte(r.URL.Query().Get("input")), &input); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	switch procedure {
	case "meetings.list":
		f.listed = append(f.listed, input.JSON)
		page := "meetings-list-1.json"
		if input.JSON["cursor"] != nil {
			page = "meetings-list-2.json"
		}
		_, _ = w.Write(fixture(f.t, page))
	case "meetings.get":
		id, _ := input.JSON["meetingId"].(string)
		f.fetched = append(f.fetched, id)
		_, _ = w.Write(fixture(f.t, "meeting-"+id+".json"))
	default:
		http.NotFound(w, r)
	}
}

func serve(t *testing.T) (*fakeJamie, *jamie.Client) {
	t.Helper()
	return serveKey(t, "personal-key")
}

func serveKey(t *testing.T, key string) (*fakeJamie, *jamie.Client) {
	t.Helper()
	fake := &fakeJamie{t: t}
	server := httptest.NewServer(fake)
	t.Cleanup(server.Close)
	return fake, jamie.NewClient(key, jamie.WithBaseURL(server.URL), jamie.WithHTTPClient(server.Client()))
}

func heldOf(ids ...string) func(string) (bool, error) {
	return func(id string) (bool, error) {
		for _, held := range ids {
			if held == id {
				return true, nil
			}
		}
		return false, nil
	}
}

func TestAFirstPassReadsEveryPageAndFetchesEachMeetingOnce(t *testing.T) {
	fake, client := serve(t)

	sweep, err := jamie.Collect(t.Context(), client, time.Time{}, heldOf())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"mtg_01JBX3QK7Z", "mtg_01JBVA2M4C", "mtg_01JBQ9W1DX"}; !reflect.DeepEqual(fake.fetched, want) {
		t.Errorf("fetched %v, want each listed meeting once: %v", fake.fetched, want)
	}
	if len(fake.listed) != 2 || fake.listed[0]["startDate"] != nil {
		t.Errorf("listed %v, want two pages and no startDate on a first pass", fake.listed)
	}
	if want := time.Date(2026, 10, 28, 9, 0, 0, 0, time.UTC); !sweep.Newest.Equal(want) {
		t.Errorf("Newest = %v, want the latest startTime listed, %v", sweep.Newest, want)
	}
	var meeting struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(sweep.Meetings[0].Body, &meeting); err != nil || meeting.ID != "mtg_01JBX3QK7Z" {
		t.Errorf("Body = %s, want meetings.get's result.data.json itself", sweep.Meetings[0].Body)
	}
}

// The watermark is the listing's startDate, and a page whose every meeting is
// held ends the pass: nothing behind it is asked for.
func TestAPageWithNoUnseenMeetingStopsThePass(t *testing.T) {
	fake, client := serve(t)
	since := time.Date(2026, 10, 27, 14, 0, 0, 0, time.UTC)

	sweep, err := jamie.Collect(t.Context(), client, since, heldOf("mtg_01JBX3QK7Z", "mtg_01JBVA2M4C"))
	if err != nil {
		t.Fatal(err)
	}
	if len(fake.listed) != 1 {
		t.Errorf("listed %d pages, want one: the first brought nothing unseen", len(fake.listed))
	}
	if fake.listed[0]["startDate"] != "2026-10-27T14:00:00Z" {
		t.Errorf("startDate = %v, want the watermark", fake.listed[0]["startDate"])
	}
	if len(fake.fetched) != 0 || len(sweep.Meetings) != 0 {
		t.Errorf("fetched %v, want no held meeting asked for again", fake.fetched)
	}
}

func TestAPageWithOneUnseenMeetingReadsTheNext(t *testing.T) {
	fake, client := serve(t)

	if _, err := jamie.Collect(t.Context(), client, time.Time{}, heldOf("mtg_01JBVA2M4C")); err != nil {
		t.Fatal(err)
	}
	if want := []string{"mtg_01JBX3QK7Z", "mtg_01JBQ9W1DX"}; len(fake.listed) != 2 || !reflect.DeepEqual(fake.fetched, want) {
		t.Errorf("listed %d pages and fetched %v, want two pages and %v", len(fake.listed), fake.fetched, want)
	}
}

// A workspace key is refused /me as user-scoped, and the same pass reads
// Jamie's /workspace routes instead, once told: the refusal is asked once.
func TestAWorkspaceKeyReadsTheWorkspaceRoutes(t *testing.T) {
	fake, client := serveKey(t, "workspace-key")

	sweep, err := jamie.Collect(t.Context(), client, time.Time{}, heldOf())
	if err != nil {
		t.Fatalf("Collect() error = %v, want a workspace key read", err)
	}
	if want := []string{"mtg_01JBX3QK7Z", "mtg_01JBVA2M4C", "mtg_01JBQ9W1DX"}; !reflect.DeepEqual(fake.fetched, want) || len(sweep.Meetings) != 3 {
		t.Errorf("fetched %v, want each listed meeting once: %v", fake.fetched, want)
	}
	want := []string{
		"/me/meetings.list",
		"/workspace/meetings.list", "/workspace/meetings.get", "/workspace/meetings.get",
		"/workspace/meetings.list", "/workspace/meetings.get",
	}
	if !reflect.DeepEqual(fake.asked, want) {
		t.Errorf("asked %v, want /me once and the workspace routes after: %v", fake.asked, want)
	}
}

// A personal key never leaves /me.
func TestAPersonalKeyAsksOnlyTheMeRoutes(t *testing.T) {
	fake, client := serve(t)

	if _, err := jamie.Collect(t.Context(), client, time.Time{}, heldOf()); err != nil {
		t.Fatal(err)
	}
	for _, path := range fake.asked {
		if !strings.HasPrefix(path, "/me/") {
			t.Errorf("asked %s, want a personal key on /me alone", path)
		}
	}
}

// Any other refusal is Jamie's, and no route set is tried in its place.
func TestAnotherForbiddenIsAnError(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":"Access denied. You do not have access to this meeting."}`))
	}))
	t.Cleanup(server.Close)
	client := jamie.NewClient("personal-key", jamie.WithBaseURL(server.URL), jamie.WithHTTPClient(server.Client()))

	_, err := jamie.Collect(t.Context(), client, time.Time{}, heldOf())
	var refusal *jamie.Error
	if !errors.As(err, &refusal) || refusal.StatusCode != http.StatusForbidden || refusal.Path != "me/meetings.list" {
		t.Fatalf("Collect() error = %v, want Jamie's 403 on me/meetings.list", err)
	}
}

// An address grants, whatever its case; a name never does, even one carrying
// an address Jamie appended to it.
func TestReadersAreTheParticipantsAddresses(t *testing.T) {
	var envelope struct {
		Result struct {
			Data struct {
				JSON json.RawMessage `json:"json"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(fixture(t, "meeting-mtg_01JBX3QK7Z.json"), &envelope); err != nil {
		t.Fatal(err)
	}
	meeting, err := jamie.Decode(envelope.Result.Data.JSON)
	if err != nil {
		t.Fatal(err)
	}
	intake := domain.Intake{Association: meeting.Association()}

	if want := []string{"mara@example.com", "ada@partner.example"}; !reflect.DeepEqual(intake.Readers(slackid.Directory{}), want) {
		t.Errorf("Readers() = %v, want %v", intake.Readers(slackid.Directory{}), want)
	}
	if !intake.MayRead("ADA@partner.example", slackid.Directory{}) {
		t.Error("MayRead(ada) = false, want an attendee's address to grant")
	}
	for _, reader := range []string{"guest@elsewhere.example", "Guest Without Address", "Ada Example"} {
		if intake.MayRead(reader, slackid.Directory{}) {
			t.Errorf("MayRead(%q) = true, want a name, and an address only a name carries, to grant nothing", reader)
		}
	}
	var names, roles []string
	for _, p := range intake.Association.Participants {
		names = append(names, p.DisplayName)
		roles = append(roles, p.Role)
	}
	// The user whose Jamie recorded it is its recorder, already an attendee or not.
	if want := []string{"recorder", "attendee", "attendee"}; !reflect.DeepEqual(roles, want) {
		t.Errorf("roles = %v, want the recording user's %v", roles, want)
	}
	if want := []string{"Mara Field", "Ada Example", "Guest Without Address"}; !reflect.DeepEqual(names, want) {
		t.Errorf("names = %v, want each without its trailing address: %v", names, want)
	}
	if intake.Association.Title != "Trial readout: maize nitrogen" || intake.Association.OccurrenceKey != "jamie/meetings/mtg_01JBX3QK7Z" {
		t.Errorf("Association = %+v, want Jamie's title and the meeting's own key", intake.Association)
	}
}

// Jamie's API answers a blank line around each `######` line (meeting
// 1lpfigpifkn8, 2026-10-31), which the first sweep refused.
func TestTurnsReadsBlankLinesAroundTheTiming(t *testing.T) {
	turns, err := jamie.Turns("Mara Field\n\n###### 00:00 - 00:06\n\nGood morning.\n\nSpeaker -1\n\n###### 00:06 - 01:09\n\nJa, ja.\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []jamie.Turn{
		{Speaker: "Mara Field", Start: 0, End: 6 * time.Second, Text: "Good morning."},
		{Speaker: "Speaker -1", Start: 6 * time.Second, End: time.Minute + 9*time.Second, Text: "Ja, ja."},
	}
	if !reflect.DeepEqual(turns, want) {
		t.Errorf("Turns() = %+v, want %+v", turns, want)
	}
}

func TestTurnsReadsJamiesTranscript(t *testing.T) {
	turns, err := jamie.Turns("Mara Field <mara@example.com>\n###### 00:00 - 00:14\nGood morning.\n\n" +
		"Ada Example\n###### 00:14 - 1:01:02\nTwo lines\nof text.\n")
	if err != nil {
		t.Fatal(err)
	}
	want := []jamie.Turn{
		{Speaker: "Mara Field", Start: 0, End: 14 * time.Second, Text: "Good morning."},
		{Speaker: "Ada Example", Start: 14 * time.Second, End: time.Hour + time.Minute + 2*time.Second, Text: "Two lines\nof text."},
	}
	if !reflect.DeepEqual(turns, want) {
		t.Errorf("Turns() = %+v, want %+v", turns, want)
	}
	if _, err := jamie.Turns("words nobody said\n\nMara\n###### 00:00 - 00:01\nhi"); err == nil {
		t.Error("Turns() accepted words before any timed turn")
	}
}

// The port reads, and a write would need a method on it first.
func TestTheAPIPortHasOnlyTheTwoReads(t *testing.T) {
	port := reflect.TypeFor[jamie.API]()
	var got []string
	for i := range port.NumMethod() {
		got = append(got, port.Method(i).Name)
	}
	if want := []string{"Meeting", "Meetings"}; !reflect.DeepEqual(got, want) {
		t.Errorf("API methods = %v, want exactly %v", got, want)
	}
}

// meetings.get's tasks decode as Jamie states them, a null assignee as none,
// and a meeting without the field as no tasks rather than an error.
func TestDecodeReadsTheTasksJamieExtracted(t *testing.T) {
	meeting, err := jamie.Decode(heldBody(t, "jamie-tasks", "meeting-mtg_tasks.json"))
	if err != nil {
		t.Fatal(err)
	}
	want := []jamie.Task{
		{Content: "Send the site three soil chemistry to the trial lead", Assignee: &jamie.Participant{Name: "Ada Example", Email: "ada@example.com"}},
		{Content: "Book the follow-up readout", Completed: true, Assignee: &jamie.Participant{Name: "Mara Field", Email: "mara@example.com"}},
		{Content: "Check whether site two's sampling protocol matched the other sites"},
	}
	if !reflect.DeepEqual(meeting.Tasks, want) {
		t.Errorf("Tasks = %+v, want %+v", meeting.Tasks, want)
	}
	none, err := jamie.Decode(heldBody(t, "jamie-tasks", "meeting-mtg_notasks.json"))
	if err != nil || none.Tasks != nil {
		t.Errorf("Decode(no tasks field) = %+v, %v; want no tasks and no error", none.Tasks, err)
	}
}

// heldBody is a fixture's meetings.get answer as custody holds it: the
// result.data.json Jamie wraps it in, unwrapped.
func heldBody(t *testing.T, dir, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", dir, name))
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Result struct {
			Data struct {
				JSON json.RawMessage `json:"json"`
			} `json:"data"`
		} `json:"result"`
	}
	if err := json.Unmarshal(data, &envelope); err != nil {
		t.Fatal(err)
	}
	return envelope.Result.Data.JSON
}

// listing answers one page from memory, and fetches nothing it did not list.
type listing struct {
	page    jamie.Page
	fetched []string
}

func (l *listing) Meetings(context.Context, string, time.Time) (jamie.Page, error) {
	return l.page, nil
}

func (l *listing) Meeting(_ context.Context, id string) (json.RawMessage, error) {
	l.fetched = append(l.fetched, id)
	return json.RawMessage(`{}`), nil
}

// A meeting still being recorded has no endTime and no transcript yet: it is
// not fetched, and the watermark stops at its start so a later pass takes it
// once it has ended (1mdfn6umqjcp, held empty from mid-meeting).
func TestAMeetingStillBeingRecordedIsLeftForALaterPass(t *testing.T) {
	ended := time.Date(2026, 11, 5, 10, 40, 0, 0, time.UTC)
	running := time.Date(2026, 11, 5, 10, 33, 28, 0, time.UTC)
	api := &listing{page: jamie.Page{Meetings: []jamie.Listed{
		{ID: "after", StartTime: ended.Add(-time.Minute), EndTime: &ended},
		{ID: "running", StartTime: running},
	}}}

	sweep, err := jamie.Collect(t.Context(), api, running.Add(-time.Hour), heldOf())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"after"}; !reflect.DeepEqual(api.fetched, want) {
		t.Errorf("fetched %v, want only the ended meeting %v", api.fetched, want)
	}
	if !sweep.Newest.Equal(running) {
		t.Errorf("Newest = %v, want the running meeting's start %v", sweep.Newest, running)
	}
}

// pages answers a listing in pages by cursor, and a 404 for every meeting
// gone names.
type pages struct {
	pages   []jamie.Page
	gone    map[string]bool
	fetched []string
}

func (p *pages) Meetings(_ context.Context, cursor string, since time.Time) (jamie.Page, error) {
	if !since.IsZero() {
		return jamie.Page{}, errors.New("a withdrawal check lists everything")
	}
	if cursor == "" {
		return p.pages[0], nil
	}
	return p.pages[1], nil
}

func (p *pages) Meeting(_ context.Context, id string) (json.RawMessage, error) {
	p.fetched = append(p.fetched, id)
	if p.gone[id] {
		return nil, &jamie.Error{StatusCode: http.StatusNotFound, Path: "me/meetings.get"}
	}
	return json.RawMessage(`{}`), nil
}

// A held meeting is withdrawn only when the whole listing lacks it and Jamie
// answers 404 for it: one merely missing from the listing is still served.
func TestWithdrawnIsAHeldMeetingJamieNoLongerServes(t *testing.T) {
	api := &pages{
		pages: []jamie.Page{
			{Meetings: []jamie.Listed{{ID: "listed-1"}}, NextCursor: "next"},
			{Meetings: []jamie.Listed{{ID: "listed-2"}}},
		},
		gone: map[string]bool{"deleted": true},
	}
	gone, err := jamie.Withdrawn(t.Context(), api, []string{"listed-1", "listed-2", "deleted", "unlisted"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"deleted"}; !reflect.DeepEqual(gone, want) {
		t.Errorf("Withdrawn = %v, want %v", gone, want)
	}
	if want := []string{"deleted", "unlisted"}; !reflect.DeepEqual(api.fetched, want) {
		t.Errorf("asked for %v, want only the unlisted held meetings %v", api.fetched, want)
	}
}

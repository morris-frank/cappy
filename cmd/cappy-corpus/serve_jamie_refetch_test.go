package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// fakeJamieAPI is Jamie as a map of meetings.get answers: a listing that
// names nothing, a meeting in gone answered 404, and fail, where set, every
// meetings.get's answer.
type fakeJamieAPI struct {
	mu       sync.Mutex
	meetings map[string]json.RawMessage
	gone     map[string]bool
	fail     error
	fetched  []string
}

func (f *fakeJamieAPI) Meetings(context.Context, string, time.Time) (jamie.Page, error) {
	return jamie.Page{}, nil
}

func (f *fakeJamieAPI) Meeting(_ context.Context, id string) (json.RawMessage, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.fetched = append(f.fetched, id)
	switch {
	case f.fail != nil:
		return nil, f.fail
	case f.gone[id]:
		return nil, &jamie.Error{StatusCode: http.StatusNotFound, Path: "/me/meetings.get"}
	}
	return f.meetings[id], nil
}

func (f *fakeJamieAPI) answer(id string, body json.RawMessage) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.meetings[id] = body
}

// refetchedMeeting is the fixture Mara attends alone.
const refetchedMeeting = "mtg_01JBVA2M4C"

// jamieAnswer is the fixture meeting's meetings.get answer, its words said.
func jamieAnswer(t *testing.T, words string) json.RawMessage {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "jamie", "meeting-"+refetchedMeeting+".json"))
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
	if err := json.Unmarshal(raw, &envelope); err != nil {
		t.Fatal(err)
	}
	return json.RawMessage(strings.Replace(string(envelope.Result.Data.JSON), "Just me today.", words, 1))
}

// refetchRig is serve behind IAP over a data root holding the one Jamie
// meeting, its page's meeting locator, and Jamie as api.
type refetchRig struct {
	root, addr, meeting string
	keys                *iapKeys
	api                 *fakeJamieAPI
}

func newRefetchRig(t *testing.T) *refetchRig {
	t.Helper()
	root := clitest.IsolatedStore(t)
	writeSearchConfig(t, root, "[search]\npublic = [\"slack\"]\n")
	t.Setenv(envVaultDir, t.TempDir())
	api := &fakeJamieAPI{meetings: map[string]json.RawMessage{refetchedMeeting: jamieAnswer(t, "Just me today.")}}
	if _, err := captureJamieTo(t.Context(), api, os.Getenv(envVaultDir), "test", []string{refetchedMeeting}, newMeetingsProgress(io.Discard, false, theme.PlainWords())); err != nil {
		t.Fatalf("hold the meeting: %v", err)
	}
	rig := &refetchRig{root: root, api: api, keys: newIAPKeys(t)}
	rig.meeting = rig.only(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	rig.addr = startServeWith(t, corpusServeOptions{iapKeysURL: rig.keys.url, jamie: api})
	return rig
}

// only is the one meeting the data root projects.
func (r *refetchRig) only(t *testing.T) string {
	t.Helper()
	rows := projectedRows(t, r.root)
	if len(rows) != 1 {
		t.Fatalf("projected %d meetings, want the one Jamie meeting", len(rows))
	}
	hash, _ := rows[0]["meetingHash"].(string)
	return hash
}

// heldJamie is every capture custody holds of the refetched meeting.
func (r *refetchRig) heldJamie(t *testing.T) []string {
	t.Helper()
	held, err := filepath.Glob(filepath.Join(r.root, "intake", "jamie", refetchedMeeting+"-*.intake.json"))
	if err != nil {
		t.Fatal(err)
	}
	return held
}

func (r *refetchRig) post(t *testing.T, reader string) (int, string) {
	t.Helper()
	return overridePost(t, r.addr, "/jamie/refetch", url.Values{"meeting": {r.meeting}}, r.keys.assertion(t, reader))
}

func (r *refetchRig) show(t *testing.T, reader, meeting string) string {
	t.Helper()
	status, _, body := pageGet(t, r.addr, "/show?locator="+meeting, r.keys.assertion(t, reader))
	if status != http.StatusOK {
		t.Fatalf("%s's page of %s = %d", reader, meeting, status)
	}
	return body
}

const refetchAction = "Fetch again from Jamie"

// A reader who may correct a Jamie meeting is offered the fetch; it replaces
// the held capture with Jamie's current answer, alone, and the meeting is
// re-projected over it.
func TestRefetchFromJamieReplacesTheHeldCapture(t *testing.T) {
	rig := newRefetchRig(t)
	if body := rig.show(t, "mara@example.com", rig.meeting); !strings.Contains(body, refetchAction) {
		t.Fatalf("mara's page of her Jamie meeting offers no %q", refetchAction)
	}
	before := rig.heldJamie(t)
	if len(before) != 1 {
		t.Fatalf("custody holds %d captures of the meeting, want one", len(before))
	}

	rig.api.answer(refetchedMeeting, jamieAnswer(t, "Soil moisture is up this week."))
	rig.api.fetched = nil
	status, body := rig.post(t, "mara@example.com")
	if status != http.StatusCreated {
		t.Fatalf("mara's fetch = %d %s, want 201", status, body)
	}
	if len(rig.api.fetched) == 0 || rig.api.fetched[len(rig.api.fetched)-1] != refetchedMeeting {
		t.Errorf("Jamie was asked for %v, want the meeting", rig.api.fetched)
	}
	after := rig.heldJamie(t)
	if len(after) != 1 || after[0] == before[0] {
		t.Fatalf("custody holds %v after the fetch, want Jamie's current answer alone in place of %v", after, before)
	}
	replaced := rig.only(t)
	if replaced == rig.meeting {
		t.Fatal("the meeting was not re-projected")
	}
	page := rig.show(t, "mara@example.com", replaced)
	if !strings.Contains(page, "Soil moisture is up this week.") || strings.Contains(page, "Just me today.") {
		t.Errorf("the re-projected meeting does not read Jamie's current words alone")
	}
}

// Jamie answering 404 changes nothing: the copy is kept and the reader is
// told, in words, that Jamie no longer has the meeting. Any other failure is
// a failure, never "gone".
func TestRefetchFromJamieKeepsTheCopyWhereJamieNoLongerHasIt(t *testing.T) {
	rig := newRefetchRig(t)
	before := rig.heldJamie(t)

	rig.api.gone = map[string]bool{refetchedMeeting: true}
	status, body := rig.post(t, "mara@example.com")
	if status != http.StatusOK || !strings.Contains(body, "Jamie no longer has this meeting") {
		t.Fatalf("the fetch of a meeting Jamie deleted = %d, want 200 saying so; body = %s", status, body)
	}
	if after := rig.heldJamie(t); len(after) != 1 || after[0] != before[0] {
		t.Errorf("custody holds %v, want the copy %v kept", after, before)
	}
	if rig.only(t) != rig.meeting {
		t.Error("the meeting changed though Jamie no longer has it")
	}

	rig.api.gone, rig.api.fail = nil, &jamie.Error{StatusCode: http.StatusBadGateway, Path: "/me/meetings.get"}
	status, body = rig.post(t, "mara@example.com")
	if status < 500 || strings.Contains(body, "no longer has") {
		t.Errorf("a failing Jamie = %d %s, want a 5xx that never says the meeting is gone", status, body)
	}
	if rig.only(t) != rig.meeting {
		t.Error("the meeting changed though Jamie failed")
	}
}

// A reader who may not correct the meeting is neither offered the fetch nor
// answered one: 404, as reading it is.
func TestRefetchFromJamieRefusesAReaderWhoMayNotCorrectIt(t *testing.T) {
	rig := newRefetchRig(t)
	rig.api.answer(refetchedMeeting, jamieAnswer(t, "Soil moisture is up this week."))
	rig.api.fetched = nil
	if status, body := rig.post(t, "bob@acme.example"); status != http.StatusNotFound {
		t.Errorf("bob's fetch of mara's meeting = %d %s, want 404", status, body)
	}
	if len(rig.api.fetched) != 0 {
		t.Errorf("Jamie was asked %v for a reader who may not correct the meeting", rig.api.fetched)
	}
	if rig.only(t) != rig.meeting {
		t.Error("bob's refused fetch changed the meeting")
	}
}

// A meeting held from no Jamie capture offers no fetch, and a post naming
// one is 404.
func TestRefetchFromJamieIsNotOfferedForAnotherSourcesMeeting(t *testing.T) {
	adaMeeting, _ := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	t.Setenv(envVaultDir, t.TempDir())
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	api := &fakeJamieAPI{}
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url, jamie: api})
	_, _, body := pageGet(t, addr, "/show?locator="+adaMeeting, keys.assertion(t, "ada@acme.example"))
	if !strings.Contains(body, "nitrogen with ada") {
		t.Fatalf("ada's page of her own meeting does not draw it")
	}
	if strings.Contains(body, refetchAction) {
		t.Errorf("a Teams meeting's page offers %q", refetchAction)
	}
	if status, _ := overridePost(t, addr, "/jamie/refetch", url.Values{"meeting": {adaMeeting}}, keys.assertion(t, "ada@acme.example")); status != http.StatusNotFound {
		t.Errorf("a fetch of a Teams meeting = %d, want 404", status)
	}
	if len(api.fetched) != 0 {
		t.Errorf("Jamie was asked %v for a meeting it never held", api.fetched)
	}
}

// A fetch waits for the webhook's pass running, and the pass queued behind
// it waits for the fetch: one Jamie pass at a time in serve.
func TestRefetchFromJamieRunsOnePassAtATime(t *testing.T) {
	capture := &fakeJamieCapture{entered: make(chan struct{}, 1), release: make(chan struct{})}
	passes := newJamiePasses(t.Context(), capture.capture, slog.New(slog.DiscardHandler))
	passes.start()
	<-capture.entered
	done := make(chan error, 1)
	go func() {
		done <- passes.exclusive(t.Context(), func(context.Context) error { return errors.New("ran") })
	}()
	select {
	case <-done:
		t.Fatal("the fetch ran beside the webhook's pass")
	case <-time.After(50 * time.Millisecond):
	}
	close(capture.release)
	if err := <-done; err == nil || err.Error() != "ran" {
		t.Errorf("exclusive = %v, want the fetch's own answer", err)
	}
	passes.wait()
}

package teams_test

import (
	"context"
	"fmt"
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
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/progress"
)

// tenant is a fixture-backed stand-in for Graph as the signed-in operator
// sees it. It answers the request shapes cappy makes and counts them, so a
// test can assert what cappy asked as well as what it concluded.
type tenant struct {
	*httptest.Server
	t *testing.T

	// mu guards the two maps below: the fake is a shared server like the
	// real one.
	mu sync.Mutex

	// requests counts by path, which is how request volume is checked:
	// nothing in the returned data would reveal a breach of it.
	requests map[string]int

	// fail, when set for a meeting id, is the status its transcripts and
	// recordings answer with instead of a fixture.
	fail map[string]int
}

func newTenant(t *testing.T) *tenant {
	t.Helper()

	tn := &tenant{t: t, requests: map[string]int{}, fail: map[string]int{}}
	tn.Server = httptest.NewServer(http.HandlerFunc(tn.serve))
	t.Cleanup(tn.Close)
	return tn
}

func (tn *tenant) serve(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	parts := strings.Split(strings.Trim(path, "/"), "/")

	tn.mu.Lock()
	tn.requests[path]++
	status, forced := 0, false
	if len(parts) == 4 && parts[1] == "onlineMeetings" {
		status, forced = tn.fail[parts[2]]
	}
	tn.mu.Unlock()

	if forced {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = fmt.Fprintf(w, `{"error":{"code":"Forced","message":"fixture failure %d"}}`, status)
		return
	}

	switch {
	case path == "/me":
		tn.write(w, "me.json")
	case path == "/me/calendarView" && !strings.Contains(r.URL.Query().Get("$select"), "isOnlineMeeting"):
		// Measured against a real tenant on 2026-10-26: without isOnlineMeeting
		// in $select, Graph answers every event's onlineMeeting as null.
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"value":[{"isOrganizer":true,"onlineMeeting":null}]}`)
	case path == "/me/calendarView":
		tn.write(w, "calendar.json")
	case path == "/me/onlineMeetings":
		tn.lookup(w, r.URL.Query().Get("$filter"))
	case strings.HasSuffix(path, "/content"):
		w.Header().Set("Content-Type", r.Header.Get("Accept"))
		_, _ = io.WriteString(w, "WEBVTT\r\n\r\n00:00:01.000 --> 00:00:04.000\r\n<v Mara Fraser>Bytes for "+filepath.Base(filepath.Dir(path))+"</v>\r\n")
	case len(parts) == 4:
		// /me/onlineMeetings/<id>/transcripts|recordings; none held is empty.
		name := parts[2] + "." + parts[3] + ".json"
		if _, err := os.Stat(fixture(name)); err != nil {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"value":[]}`)
			return
		}
		tn.write(w, name)
	default:
		tn.write(w, "")
	}
}

// lookup answers a JoinWebUrl filter with the meeting its link names, or
// with none where no fixture holds it — a meeting Graph no longer knows.
func (tn *tenant) lookup(w http.ResponseWriter, filter string) {
	_, link, _ := strings.Cut(filter, "meetup-join/")
	data, err := os.ReadFile(fixture(strings.TrimSuffix(link, "'") + ".json"))
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		_, _ = io.WriteString(w, `{"value":[]}`)
		return
	}
	_, _ = fmt.Fprintf(w, `{"value":[%s]}`, data)
}

func fixture(name string) string {
	return filepath.Join("..", "..", "..", "..", "testdata", "teams", name)
}

func (tn *tenant) write(w http.ResponseWriter, name string) {
	tn.t.Helper()

	data, err := os.ReadFile(fixture(name))
	if name == "" || err != nil {
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"no fixture"}}`)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	// The fixtures cannot know the sandbox's port, so they name the host
	// symbolically and it is substituted here.
	_, _ = w.Write([]byte(strings.ReplaceAll(string(data), "GRAPH", tn.URL)))
}

// heldToken is a refresh token the fixture login server takes at its word.
type heldToken struct{}

func (heldToken) Read(context.Context) (string, bool, error) { return "fixture-refresh", true, nil }
func (heldToken) Write(context.Context, string) error        { return nil }

func newConnector(t *testing.T, tn *tenant, opts ...teams.Option) *teams.Connector {
	t.Helper()

	login := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"access_token":"fixture-token","expires_in":3600}`)
	}))
	t.Cleanup(login.Close)

	return teams.New(msgraph.New(
		msgraph.Credentials{TenantID: "tenant", ClientID: "client", Tokens: heldToken{}},
		msgraph.WithBaseURL(tn.URL),
		msgraph.WithLoginURL(login.URL),
	), opts...)
}

func collect(t *testing.T, tn *tenant) []teams.AccountResult {
	t.Helper()

	results, err := newConnector(t, tn).Collect(context.Background(), teams.Cutoffs{})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}
	return results
}

func TestAppOnlyAdHocReadersAndFailures(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusNotFound, http.StatusForbidden} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; {
				case strings.HasSuffix(path, "/token"):
					_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
				case path == "/users":
					_, _ = io.WriteString(w, `{"value":[{"id":"initiator","userPrincipalName":"initiator@example.com","accountEnabled":true}]}`)
				case strings.Contains(path, "/onlineMeetings/getAll"):
					_, _ = io.WriteString(w, `{"value":[]}`)
				case strings.Contains(path, "/adhocCalls/getAllTranscripts"):
					_, _ = fmt.Fprintf(w, `{"value":[
						{"id":"old","createdDateTime":"2026-07-01T10:00:00Z","transcriptContentUrl":"http://%s/old"},
						{"id":"call-transcript","callId":"call","createdDateTime":"2026-08-04T10:00:00Z","transcriptContentUrl":"http://%s/content"}]}`, r.Host, r.Host)
				case path == "/communications/callRecords/call/participants_v2":
					w.WriteHeader(status)
					_, _ = io.WriteString(w, `{"value":[{"identity":{"user":{"id":"initiator"}}},{"identity":{"user":{"id":"attendee"}}}]}`)
				case path == "/users/attendee":
					_, _ = io.WriteString(w, `{"id":"attendee","userPrincipalName":"attendee@example.com","displayName":"Attendee"}`)
				default:
					t.Errorf("unexpected app-only read: %s", path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)
			client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", AppOnly: true},
				msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
			results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{
				Transcripts: time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC),
			})
			if err != nil || len(results) != 1 {
				t.Fatalf("Collect() = %+v, %v", results, err)
			}
			result := results[0]
			if status == http.StatusForbidden || status == http.StatusNotFound {
				if result.Status != teams.StatusFailed || len(result.Discovered) != 0 {
					t.Fatalf("unreadable call readers must fail the account: %+v", result)
				}
				return
			}
			if result.Status != teams.StatusOK || len(result.Discovered) != 1 {
				t.Fatalf("want one in-window transcript: %+v", result)
			}
			readers := result.Discovered[0].Association.Participants
			if len(readers) == 0 || readers[0].Handle != "initiator@example.com" {
				t.Fatalf("missing initiator: %+v", readers)
			}
			if status == http.StatusOK && (len(readers) != 2 || readers[1].Handle != "attendee@example.com") {
				t.Fatalf("missing call-record attendee: %+v", readers)
			}
		})
	}
}

func TestAppOnlyRejectsUnresolvedCallReaders(t *testing.T) {
	for _, tc := range []struct {
		name, organizer, call, participants string
		missingUser                         bool
	}{
		{"organizer without address", `{"id":"owner","accountEnabled":true}`, "call", `[]`, false},
		{"call without ID", `{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}`, "", `[]`, false},
		{"empty call roster", `{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}`, "call", `[]`, false},
		{"participant without ID", `{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}`, "call", `[{"identity":{"user":{}}}]`, false},
		{"participant without address", `{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}`, "call", `[{"identity":{"user":{"id":"attendee"}}}]`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; {
				case strings.HasSuffix(path, "/token"):
					_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
				case path == "/users":
					_, _ = fmt.Fprintf(w, `{"value":[%s]}`, tc.organizer)
				case strings.Contains(path, "/onlineMeetings/getAll"):
					_, _ = io.WriteString(w, `{"value":[]}`)
				case strings.Contains(path, "/adhocCalls/getAllTranscripts"):
					_, _ = fmt.Fprintf(w, `{"value":[{"id":"transcript","callId":%q,"createdDateTime":"2026-08-04T10:00:00Z","transcriptContentUrl":"http://%s/content"}]}`, tc.call, r.Host)
				case path == "/communications/callRecords/call/participants_v2":
					_, _ = fmt.Fprintf(w, `{"value":%s}`, tc.participants)
				case path == "/users/attendee" && !tc.missingUser:
					_, _ = io.WriteString(w, `{"id":"attendee"}`)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			t.Cleanup(server.Close)
			client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "fixture", AppOnly: true},
				msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
			results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{})
			if err != nil || len(results) != 1 || results[0].Status != teams.StatusFailed || len(results[0].Discovered) != 0 {
				t.Fatalf("unresolved readers must prevent capture: %+v, %v", results, err)
			}
		})
	}
}

func TestAppOnlyKeepsAParticipantOutsideTheTenantByNameOnly(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch path := r.URL.Path; {
		case strings.HasSuffix(path, "/token"):
			_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
		case path == "/users":
			_, _ = io.WriteString(w, `{"value":[{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}]}`)
		case strings.Contains(path, "/onlineMeetings/getAll"):
			_, _ = io.WriteString(w, `{"value":[]}`)
		case strings.Contains(path, "/adhocCalls/getAllTranscripts"):
			_, _ = fmt.Fprintf(w, `{"value":[{"id":"transcript","callId":"call","createdDateTime":"2026-08-04T10:00:00Z","transcriptContentUrl":"http://%s/content"}]}`, r.Host)
		case path == "/communications/callRecords/call/participants_v2":
			_, _ = io.WriteString(w, `{"value":[{"identity":{"user":{"id":"gone","displayName":"Gone"}}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(server.Close)
	client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "fixture", AppOnly: true},
		msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
	results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{})
	if err != nil || len(results) != 1 || results[0].Status != teams.StatusOK || len(results[0].Discovered) != 1 {
		t.Fatalf("Collect() = %+v, %v", results, err)
	}
	participants := results[0].Discovered[0].Association.Participants
	if len(participants) != 2 || participants[1].DisplayName != "Gone" || participants[1].Handle != "" {
		t.Fatalf("participant outside the tenant must be kept by name, without an address: %+v", participants)
	}
}

func TestAppOnlyDoesNotSkipFailedListings(t *testing.T) {
	for _, listing := range []string{"/onlineMeetings/getAllTranscripts", "/onlineMeetings/getAllRecordings", "/adhocCalls/getAllTranscripts"} {
		t.Run(listing, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; {
				case strings.HasSuffix(path, "/token"):
					_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
				case path == "/users":
					_, _ = io.WriteString(w, `{"value":[{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}]}`)
				case strings.Contains(path, listing):
					w.WriteHeader(http.StatusNotFound)
				case strings.Contains(path, "/onlineMeetings/getAllTranscripts"):
					_, _ = fmt.Fprintf(w, `{"value":[{"id":"transcript","meetingId":"meeting","createdDateTime":"2026-08-04T10:00:00Z","transcriptContentUrl":"http://%s/content"}]}`, r.Host)
				case strings.Contains(path, "/onlineMeetings/getAllRecordings"):
					_, _ = io.WriteString(w, `{"value":[]}`)
				case path == "/users/owner/onlineMeetings/meeting":
					_, _ = io.WriteString(w, `{"id":"meeting","participants":{"organizer":{"upn":"owner@example.com"}}}`)
				default:
					t.Errorf("unexpected app-only read: %s", path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", AppOnly: true},
				msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
			results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{})
			if err != nil || len(results) != 1 {
				t.Fatalf("Collect() = %+v, %v", results, err)
			}
			wantFound, wantStatus := 0, teams.StatusFailed
			if strings.Contains(listing, "adhocCalls") {
				wantFound, wantStatus = 1, teams.StatusSkipped
			}
			if result := results[0]; result.Status != wantStatus || (wantFound == 0 && !strings.Contains(result.Reason, "404")) || len(result.Discovered) != wantFound {
				t.Fatalf("failed listing must be retried, retaining safe scheduled items: %+v", result)
			} else if wantFound == 1 && result.Discovered[0].Locator != "transcript" {
				t.Fatalf("scheduled transcript was not retained: %+v", result.Discovered)
			}
		})
	}
}

func TestAppOnlyRetriesRecordsMissingIdentityOrDate(t *testing.T) {
	for _, listing := range []string{"/onlineMeetings/getAllTranscripts", "/onlineMeetings/getAllRecordings", "/adhocCalls/getAllTranscripts"} {
		for _, record := range []struct{ name, json, reason string }{
			{"missing date", `{"id":"artifact"}`, "createdDateTime"},
			{"null date", `{"id":"artifact","createdDateTime":null}`, "createdDateTime"},
			{"missing ID before cutoff", `{"createdDateTime":"2026-07-01T10:00:00Z"}`, ""},
			{"missing ID in window", `{"createdDateTime":"2026-08-04T10:00:00Z"}`, "no ID"},
		} {
			t.Run(listing+"/"+record.name, func(t *testing.T) {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					switch path := r.URL.Path; {
					case strings.HasSuffix(path, "/token"):
						_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
					case path == "/users":
						_, _ = io.WriteString(w, `{"value":[{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}]}`)
					case strings.Contains(path, listing):
						_, _ = fmt.Fprintf(w, `{"value":[%s]}`, record.json)
					case strings.Contains(path, "/onlineMeetings/getAll"), strings.Contains(path, "/adhocCalls/getAllTranscripts"):
						_, _ = io.WriteString(w, `{"value":[]}`)
					default:
						t.Errorf("unexpected app-only read: %s", path)
						w.WriteHeader(http.StatusNotFound)
					}
				}))
				defer server.Close()
				client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", AppOnly: true},
					msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
				cutoff := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
				results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{Transcripts: cutoff, Recordings: cutoff})
				if err != nil || len(results) != 1 {
					t.Fatalf("Collect() = %+v, %v", results, err)
				}
				result := results[0]
				if record.reason == "" {
					if result.Status != teams.StatusOK || len(result.Discovered) != 0 {
						t.Fatalf("an older record should be ignored: %+v", result)
					}
					return
				}
				if result.Status != teams.StatusFailed || !strings.Contains(result.Reason, record.reason) || len(result.Discovered) != 0 {
					t.Fatalf("incomplete record must be retried: %+v", result)
				}
			})
		}
	}
}

func TestAppOnlyRetriesTranscriptsWhoseMetadataIsIncomplete(t *testing.T) {
	for _, tc := range []struct {
		name       string
		contentURL bool
	}{
		{name: "missing content URL"},
		{name: "unreadable meeting details", contentURL: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch path := r.URL.Path; {
				case strings.HasSuffix(path, "/token"):
					_, _ = io.WriteString(w, `{"access_token":"app-token","expires_in":3600}`)
				case path == "/users":
					_, _ = io.WriteString(w, `{"value":[{"id":"owner","userPrincipalName":"owner@example.com","accountEnabled":true}]}`)
				case strings.Contains(path, "/onlineMeetings/getAllTranscripts"):
					content := ""
					if tc.contentURL {
						content = "http://" + r.Host + "/content"
					}
					_, _ = fmt.Fprintf(w, `{"value":[{"id":"transcript","meetingId":"meeting","createdDateTime":"2026-08-04T10:00:00Z","transcriptContentUrl":%q}]}`, content)
				case strings.Contains(path, "/onlineMeetings/getAllRecordings"):
					_, _ = io.WriteString(w, `{"value":[]}`)
				case path == "/users/owner/onlineMeetings/meeting":
					w.WriteHeader(http.StatusForbidden)
				case strings.Contains(path, "/adhocCalls/getAllTranscripts"):
					_, _ = io.WriteString(w, `{"value":[]}`)
				default:
					t.Errorf("unexpected app-only read: %s", path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer server.Close()
			client := msgraph.New(msgraph.Credentials{TenantID: "tenant", ClientID: "client", ClientSecret: "secret", AppOnly: true},
				msgraph.WithBaseURL(server.URL), msgraph.WithLoginURL(server.URL))
			results, err := teams.New(client, teams.WithAppOnly()).Collect(t.Context(), teams.Cutoffs{})
			if err != nil || len(results) != 1 {
				t.Fatalf("Collect() = %+v, %v", results, err)
			}
			if results[0].Status != teams.StatusFailed || len(results[0].Discovered) != 0 {
				t.Fatalf("incomplete metadata must prevent capture and watermark advancement: %+v", results[0])
			}
		})
	}
}

// Delegated, the one account read is the operator who signed in.
func TestTheOneAccountIsTheSignedInOperator(t *testing.T) {
	results := collect(t, newTenant(t))

	if len(results) != 1 || results[0].Organizer.UPN != "fraser@acme.test" {
		t.Errorf("accounts = %+v, want the signed-in operator alone", results)
	}
}

func TestCollectMapsTheTeamsAssociationRules(t *testing.T) {
	results := collect(t, newTenant(t))

	found := discoveredByLocator(t, results)
	transcript, ok := found["transcript-trial-review"]
	if !ok {
		t.Fatalf("transcript-trial-review not discovered; found %v", keys(found))
	}

	association := transcript.Association
	if association.PairKey != "pair-trial-review-0804" {
		t.Errorf("PairKey = %q, want contentCorrelationId", association.PairKey)
	}
	if association.OccurrenceKey != "call-trial-review-0804" {
		t.Errorf("OccurrenceKey = %q, want callId", association.OccurrenceKey)
	}
	if association.SeriesKey != "meeting-trial-review-series" {
		t.Errorf("SeriesKey = %q, want meetingId", association.SeriesKey)
	}
	if transcript.MediaType != "text/vtt" {
		t.Errorf("MediaType = %q, want text/vtt", transcript.MediaType)
	}

	// The meeting's own start time, not the transcript's createdDateTime: a
	// transcript is published minutes after the meeting ends, so filing it under
	// its creation time dates an hour-long meeting by when Teams finished
	// processing it.
	if want := time.Date(2026, 8, 4, 9, 30, 0, 0, time.UTC); !association.OccurredAt.Equal(want) {
		t.Errorf("OccurredAt = %v, want the meeting start %v", association.OccurredAt, want)
	}
	if association.OccurredAtSource != domain.DateSourceProvided {
		t.Errorf("OccurredAtSource = %q, want source-provided", association.OccurredAtSource)
	}
	if association.OccurredAtPrecision != domain.DatePrecisionDateTime {
		t.Errorf("OccurredAtPrecision = %q, want datetime once the real start is known", association.OccurredAtPrecision)
	}
	if association.Title != "Soil trial interpretation — Lower Saxony block" {
		t.Errorf("Title = %q, want the meeting subject", association.Title)
	}
	if len(association.Participants) != 3 || association.Participants[0].Role != "organizer" {
		t.Errorf("Participants = %+v, want the organizer first and both attendees", association.Participants)
	}
}

// A meeting's listing takes no date, and a recurring meeting's holds every
// occurrence's artifacts. This fixture serves everything it has, so a cutoff
// only bites here if the adapter applies it to what came back.
func TestTheCutoffIsAppliedToWhatTheServerReturned(t *testing.T) {
	since := time.Date(2026, 8, 11, 0, 0, 0, 0, time.UTC)

	results, err := newConnector(t, newTenant(t)).Collect(context.Background(),
		teams.Cutoffs{Transcripts: since, Recordings: since})
	if err != nil {
		t.Fatalf("Collect() error = %v, want nil", err)
	}

	found := discoveredByLocator(t, results)
	for _, older := range []string{"transcript-trial-review", "transcript-standup-0805", "recording-trial-review"} {
		if _, ok := found[older]; ok {
			t.Errorf("%s predates the cutoff and was collected anyway", older)
		}
	}
	if _, ok := found["transcript-standup-0812"]; !ok {
		t.Errorf("the artifact inside the window was lost; found %v", keys(found))
	}
}

// A weekly standup emits one meetingId for every occurrence. Merging on it
// would collapse a quarter of standups into a single note, so it is recorded
// as the series and never as an identity.
func TestSeriesKeyIsSharedAcrossOccurrences(t *testing.T) {
	found := discoveredByLocator(t, collect(t, newTenant(t)))

	first, second := found["transcript-standup-0805"], found["transcript-standup-0812"]
	if first.Association.SeriesKey != second.Association.SeriesKey {
		t.Fatalf("series keys differ: %q and %q", first.Association.SeriesKey, second.Association.SeriesKey)
	}
	if first.Association.OccurrenceKey == second.Association.OccurrenceKey {
		t.Errorf("occurrence keys are identical (%q); two standups would merge", first.Association.OccurrenceKey)
	}
	if first.Association.PairKey == second.Association.PairKey {
		t.Errorf("pair keys are identical (%q); two standups would merge", first.Association.PairKey)
	}
}

// The same series detail describes both standups, and its startDateTime is the
// first occurrence's. Applying it to the second would date a quarter of weekly
// standups to the Wednesday the series began.
func TestASeriesStartDoesNotDateALaterOccurrence(t *testing.T) {
	found := discoveredByLocator(t, collect(t, newTenant(t)))

	first := found["transcript-standup-0805"].Association
	if want := time.Date(2026, 8, 5, 8, 0, 0, 0, time.UTC); !first.OccurredAt.Equal(want) {
		t.Errorf("first occurrence OccurredAt = %v, want the series start %v", first.OccurredAt, want)
	}
	if first.OccurredAtPrecision != domain.DatePrecisionDateTime {
		t.Errorf("first occurrence precision = %q, want datetime", first.OccurredAtPrecision)
	}

	// The second keeps its own createdDateTime, at date precision: the stated
	// fallback when only an artifact timestamp is retrievable.
	second := found["transcript-standup-0812"].Association
	if second.OccurredAt.Day() != 12 {
		t.Errorf("second occurrence OccurredAt = %v, want it on the 12th", second.OccurredAt)
	}
	if second.OccurredAtPrecision != domain.DatePrecisionDate {
		t.Errorf("second occurrence precision = %q, want date: the series start is not its start",
			second.OccurredAtPrecision)
	}
	// The series-level facts still apply to both — a subject and a roster do not
	// belong to one occurrence.
	if second.Title != "Weekly standup" {
		t.Errorf("second occurrence Title = %q, want the series subject", second.Title)
	}
}

// A recurring meeting's occurrences are on the calendar once each, and share
// one onlineMeeting: it is looked up and listed once, not per occurrence.
func TestARecurringMeetingIsListedOnce(t *testing.T) {
	tn := newTenant(t)
	collect(t, tn)

	tn.mu.Lock()
	defer tn.mu.Unlock()
	if got := tn.requests["/me/onlineMeetings/meeting-weekly-standup-series/transcripts"]; got != 1 {
		t.Errorf("standup transcript listings = %d, want 1", got)
	}
	if got := tn.requests["/me/onlineMeetings"]; got != 4 {
		t.Errorf("meeting lookups = %d, want one per distinct join link (4)", got)
	}
}

// A join link Graph no longer resolves is a meeting with nothing to read, not
// a failure: the account is read, and what the others held is kept.
func TestAMeetingGraphNoLongerHoldsIsPassedOver(t *testing.T) {
	results := collect(t, newTenant(t))

	if results[0].Status != teams.StatusOK {
		t.Errorf("Status = %q (%s), want ok", results[0].Status, results[0].Reason)
	}
	if len(results[0].Discovered) != 4 {
		t.Errorf("found %d artifacts, want the 4 the readable meetings hold", len(results[0].Discovered))
	}
}

// Whether an attendee may read a meeting's artifacts is not the operator's
// to grant: a refusal there is counted and said, and the run stays whole.
func TestAnAttendedMeetingsRefusalIsCountedNotFailed(t *testing.T) {
	tn := newTenant(t)
	tn.fail["meeting-partner-review"] = http.StatusForbidden

	result := collect(t, tn)[0]
	if result.Status != teams.StatusOK || !strings.Contains(result.Reason, "1 attended meetings refused") {
		t.Errorf("result = %q %q, want ok, saying one attended meeting refused", result.Status, result.Reason)
	}
}

// A meeting of the operator's own that cannot be read leaves the account's
// content unknown, not empty — and what was read before it is held.
func TestAnUnreadableOwnMeetingFailsTheAccountAndKeepsWhatWasRead(t *testing.T) {
	tn := newTenant(t)
	tn.fail["meeting-weekly-standup-series"] = http.StatusTooManyRequests

	result := collect(t, tn)[0]
	if result.Status != teams.StatusFailed {
		t.Fatalf("Status = %q, want failed", result.Status)
	}
	// msgraph redacts before the error leaves the adapter, and this is the
	// string that reaches the operator's terminal and the JSON result.
	if strings.Contains(result.Reason, "Bearer") || strings.Contains(result.Reason, "$filter") {
		t.Errorf("Reason = %q, want no credential or query detail", result.Reason)
	}
	if _, ok := discoveredByLocator(t, []teams.AccountResult{result})["transcript-trial-review"]; !ok {
		t.Error("the meeting read before the failure was dropped")
	}
}

func TestFetchStreamsTheArtifactAsWebVTT(t *testing.T) {
	tn := newTenant(t)
	connector := newConnector(t, tn)

	found := discoveredByLocator(t, collect(t, tn))
	body, err := connector.Fetch(context.Background(), found["transcript-trial-review"])
	if err != nil {
		t.Fatalf("Fetch() error = %v, want nil", err)
	}
	defer func() { _ = body.Close() }()

	data, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if !strings.HasPrefix(string(data), "WEBVTT") {
		t.Errorf("body = %q, want WebVTT — Accept must ask for text/vtt, not Graph's JSON form", data)
	}
}

// The window is what makes the daily refresh cheap, and the overlap is what
// stops it losing a transcript Graph published after the last run ended.
func TestCutoffsFrom(t *testing.T) {
	now := time.Date(2026, 8, 12, 6, 0, 0, 0, time.UTC)

	first := teams.CutoffsFrom(now, time.Time{}, false)
	if want := now.Add(-teams.InitialTranscriptWindow); !first.Transcripts.Equal(want) {
		t.Errorf("first-run transcripts cutoff = %v, want %v", first.Transcripts, want)
	}
	// Recordings are hundreds of megabytes each; a 30-day first run would pull
	// the lot before anybody had decided they wanted them.
	if want := now.Add(-teams.InitialRecordingWindow); !first.Recordings.Equal(want) {
		t.Errorf("first-run recordings cutoff = %v, want %v", first.Recordings, want)
	}

	watermark := now.Add(-6 * time.Hour)
	next := teams.CutoffsFrom(now, watermark, false)
	if want := watermark.Add(-teams.WatermarkOverlap); !next.Transcripts.Equal(want) {
		t.Errorf("incremental cutoff = %v, want the watermark less the overlap %v", next.Transcripts, want)
	}

	forced := teams.CutoffsFrom(now, watermark, true)
	if !forced.Transcripts.Equal(first.Transcripts) {
		t.Errorf("--force cutoff = %v, want the initial window %v", forced.Transcripts, first.Transcripts)
	}
}

// A calendar Graph answers 404 for is an answer — nothing here to read — and
// the only one that skips rather than fails the account.
func TestACalendarGraphDoesNotHoldIsSkippedNotFailed(t *testing.T) {
	me, err := os.ReadFile(fixture("me.json"))
	if err != nil {
		t.Fatal(err)
	}
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/me" {
			_, _ = w.Write(me)
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"no calendar"}}`)
	}))
	t.Cleanup(graph.Close)

	tn := &tenant{t: t, requests: map[string]int{}, fail: map[string]int{}, Server: graph}
	result := collect(t, tn)[0]
	if result.Status != teams.StatusSkipped || result.Reason != "no meeting content for this organizer" {
		t.Errorf("result = %q %q, want skipped, saying there is no meeting content", result.Status, result.Reason)
	}
	if result.Discovered != nil {
		t.Errorf("Discovered = %+v, want none", result.Discovered)
	}
}

func TestCollectStopsOnAnUnreadableAccount(t *testing.T) {
	graph := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"code":"Authorization_RequestDenied","message":"denied"}}`)
	}))
	t.Cleanup(graph.Close)

	tn := &tenant{t: t, requests: map[string]int{}, fail: map[string]int{}, Server: graph}
	// Not a partial failure: cappy does not know who signed in, so reporting
	// an empty successful run would claim the operator has no meetings.
	if _, err := newConnector(t, tn).Collect(context.Background(), teams.Cutoffs{}); err == nil {
		t.Error("Collect() error = nil, want the /me failure to stop the run")
	}
}

func discoveredByLocator(t *testing.T, results []teams.AccountResult) map[string]teams.Discovered {
	t.Helper()

	found := make(map[string]teams.Discovered)
	for _, result := range results {
		for _, artifact := range result.Discovered {
			found[artifact.Locator] = artifact
		}
	}
	return found
}

func keys(m map[string]teams.Discovered) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}

// recordingSweep keeps what a sweep reported.
type recordingSweep struct {
	total    int
	accounts []progress.Account
}

func (r *recordingSweep) Accounts(total int) { r.total += total }

func (r *recordingSweep) AccountRead(account progress.Account) {
	r.accounts = append(r.accounts, account)
}

// A sweep of a real tenant takes minutes, so what it reports as it goes is the
// only difference between a slow run and a hung one. This asserts the report
// says the same thing the returned result does: same account, same outcome, same
// count. Nothing tested the reporting side of either connector before U12.
func TestCollectReportsEveryAccountThroughTheSharedPort(t *testing.T) {
	reporter := &recordingSweep{}

	results, err := newConnector(t, newTenant(t), teams.WithProgress(reporter)).
		Collect(context.Background(), teams.Cutoffs{})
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
// nothing recognises — and the reporter's only branch is "is this the good one".
func TestStatusMatchesTheProgressVocabulary(t *testing.T) {
	for _, pair := range []struct {
		own    teams.Status
		shared progress.Status
	}{
		{teams.StatusOK, progress.StatusOK},
		{teams.StatusSkipped, progress.StatusSkipped},
		{teams.StatusFailed, progress.StatusFailed},
	} {
		if string(pair.own) != string(pair.shared) {
			t.Errorf("teams.Status %q is not progress.Status %q", pair.own, pair.shared)
		}
	}
}

// A per-user capture reads only the meetings its gate admitted: an unadmitted
// meeting is never resolved, so none of its artifacts is even listed.
func TestWithMeetingsReadsOnlyTheAdmittedMeetings(t *testing.T) {
	tn := newTenant(t)
	admitted := "https://teams.microsoft.example/l/meetup-join/meeting-trial-review-series"
	results, err := newConnector(t, tn, teams.WithMeetings(func(joinURL string) bool { return joinURL == admitted })).
		Collect(context.Background(), teams.Cutoffs{})
	if err != nil {
		t.Fatal(err)
	}

	found := discoveredByLocator(t, results)
	if _, ok := found["transcript-trial-review"]; !ok {
		t.Errorf("the admitted meeting's transcript was not collected; found %v", keys(found))
	}
	for locator, artifact := range found {
		if artifact.Association.SeriesKey != "meeting-trial-review-series" {
			t.Errorf("%s belongs to an unadmitted meeting", locator)
		}
	}
	tn.mu.Lock()
	defer tn.mu.Unlock()
	if n := tn.requests["/me/onlineMeetings/meeting-weekly-standup-series/transcripts"]; n != 0 {
		t.Errorf("an unadmitted meeting's transcripts were listed %d times", n)
	}
}

// A meetingId is base64 of "1*<organizer>*0**<thread>", the shape Graph
// answers, and SeriesKey makes the same bytes from the two.
func TestSeriesKeyIsTheMeetingIDGraphAnswers(t *testing.T) {
	const meetingID = "MSo1ZjNkOWE0Mi0xYjJjLTRkNWUtOGY3YS05YjBjMWQyZTNmNGEqMCoqMTk6bWVldGluZ19aR1U0WWpOa05EVUB0aHJlYWQudjI="
	got := teams.SeriesKey("5f3d9a42-1b2c-4d5e-8f7a-9b0c1d2e3f4a", "19:meeting_ZGU4YjNkNDU@thread.v2")
	if got != meetingID {
		t.Errorf("SeriesKey() = %q, want %q", got, meetingID)
	}
}

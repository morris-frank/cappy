package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	automationapp "github.com/morris-frank/cappy/internal/automation/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// registeredTenant serves testdata/teams/capture: each registered user's
// Graph as their own /me, told apart by the access token the fixture login
// minted from their refresh token. Ada organises an internal review (admitted)
// and a customer call (an external invitee), and is invited to Bob's sync,
// which only Bob's turn may capture. Carol's token is dead.
type registeredTenant struct {
	graph, login *httptest.Server

	mu     sync.Mutex
	paths  []string // "user path", every Graph request
	scopes []string // every scope a redemption asked for
}

func newRegisteredTenant(t *testing.T) *registeredTenant {
	t.Helper()
	fixtures, err := filepath.Abs(filepath.Join("..", "..", "testdata", "teams", "capture"))
	if err != nil {
		t.Fatal(err)
	}
	tn := &registeredTenant{}
	tn.login = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		tn.mu.Lock()
		tn.scopes = append(tn.scopes, r.PostForm.Get("scope"))
		tn.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		user := r.PostForm.Get("refresh_token")
		if user == "carol" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"AADSTS700082: the refresh token has expired"}`)
			return
		}
		_, _ = fmt.Fprintf(w, `{"access_token":"as-%s","refresh_token":"%s","expires_in":3600}`, user, user)
	}))
	t.Cleanup(tn.login.Close)

	tn.graph = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer as-")
		tn.mu.Lock()
		tn.paths = append(tn.paths, user+" "+r.URL.Path)
		tn.mu.Unlock()

		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		name := ""
		switch {
		case r.URL.Path == "/me":
			name = filepath.Join(user, "me.json")
		case r.URL.Path == "/me/calendarView":
			name = filepath.Join(user, "calendar.json")
		case r.URL.Path == "/me/onlineMeetings":
			_, link, _ := strings.Cut(r.URL.Query().Get("$filter"), "meetup-join/")
			data, err := os.ReadFile(filepath.Join(fixtures, "meetings", strings.TrimSuffix(link, "'")+".json"))
			if err != nil {
				data = nil
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"value":[%s]}`, bytes.TrimSpace(data))
			return
		case strings.HasSuffix(r.URL.Path, "/content"):
			w.Header().Set("Content-Type", "text/vtt")
			_, _ = io.WriteString(w, "WEBVTT\r\n\r\n00:00:01.000 --> 00:00:04.000\r\n<v Ada Lovelace>Bytes for "+parts[2]+"</v>\r\n")
			return
		case len(parts) == 4 && parts[3] == "transcripts":
			name = filepath.Join("meetings", parts[2]+".transcripts.json")
		case len(parts) == 4:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"value":[]}`)
			return
		}
		data, err := os.ReadFile(filepath.Join(fixtures, name))
		if name == "" || err != nil {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"code":"itemNotFound","message":"no fixture"}}`)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(data)
	}))
	t.Cleanup(tn.graph.Close)
	return tn
}

func (tn *registeredTenant) requested(fragment string) []string {
	tn.mu.Lock()
	defer tn.mu.Unlock()
	var matched []string
	for _, p := range tn.paths {
		if strings.Contains(p, fragment) {
			matched = append(matched, p)
		}
	}
	return matched
}

type fixtureRegister []automationapp.Registrant

func (r fixtureRegister) Registered(context.Context) ([]automationapp.Registrant, error) {
	return r, nil
}

// registeredGraphFor is the per-user pass over tn, each user's client built
// as the hosted client builds it, over HostedScopes and their own token.
func registeredGraphFor(tn *registeredTenant) *registeredGraph {
	return &registeredGraph{
		tenant:  "fixture-tenant",
		domains: []string{"acme.test"},
		register: fixtureRegister{
			{ID: "ada", UPN: "ada@acme.test"},
			{ID: "bob", UPN: "bob@acme.test"},
			{ID: "carol", UPN: "carol@acme.test"},
		},
		client: func(userID string, opts ...msgraph.Option) *msgraph.Client {
			creds := msgraph.Credentials{TenantID: "fixture-tenant", ClientID: "fixture-client", Scopes: msgraph.HostedScopes, Tokens: &heldToken{token: userID}}
			return msgraph.New(creds, append(opts, msgraph.WithBaseURL(tn.graph.URL), msgraph.WithLoginURL(tn.login.URL))...)
		},
	}
}

func TestRegisteredPassCapturesOnlyAdmittedMeetingsEachAsItsOrganizer(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv(runtime.EnvProfile, "")
	t.Setenv(envBucket, "")
	tn := newRegisteredTenant(t)

	result, err := refreshMeetings(t.Context(), meetingsRun{
		vault:      t.TempDir(),
		since:      time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC),
		progress:   newMeetingsProgress(io.Discard, false, theme.PlainWords()),
		registered: registeredGraphFor(tn),
	})
	if err != nil {
		t.Fatalf("refreshMeetings = %v", err)
	}

	statuses := map[string]string{}
	for _, account := range result.Accounts {
		statuses[account.Account] = account.Status
	}
	want := map[string]string{"ada@acme.test": accountOK, "bob@acme.test": accountOK, "carol@acme.test": accountFailed}
	for upn, status := range want {
		if statuses[upn] != status {
			t.Errorf("%s = %q, want %q; accounts = %+v", upn, statuses[upn], status, result.Accounts)
		}
	}
	if result.Artifacts["transcript"] != 2 {
		t.Errorf("artifacts = %v, want the internal review's and Bob's sync's transcripts", result.Artifacts)
	}

	// The customer call never reached its transcripts, and Ada's turn never
	// resolved Bob's sync: an attendee captures nothing as the organizer.
	if got := tn.requested("customer-call"); len(got) != 0 {
		t.Errorf("the customer call was read: %v", got)
	}
	if got := tn.requested("ada /me/onlineMeetings/bobs-sync"); len(got) != 0 {
		t.Errorf("Ada's token read Bob's sync: %v", got)
	}
	if got := tn.requested("bob /me/onlineMeetings/bobs-sync/transcripts/transcript-bobs-sync/content"); len(got) != 1 {
		t.Errorf("Bob's sync transcript fetched %v, want once as Bob", got)
	}
	// Carol's dead token reached no Graph read.
	if got := tn.requested("carol "); len(got) != 0 {
		t.Errorf("a dead token read Graph: %v", got)
	}
	tn.mu.Lock()
	defer tn.mu.Unlock()
	for _, scope := range tn.scopes {
		if scope != msgraph.HostedScopes {
			t.Errorf("a redemption asked for %q, want HostedScopes alone", scope)
		}
	}
	if !slices.Contains(tn.scopes, msgraph.HostedScopes) {
		t.Error("no token was redeemed")
	}
}

// Off until configured: with neither the internal domains nor [teams_signin]
// set, --registered says so, exit 0, and reads nothing.
func TestRegisteredPassIsANoOpUntilConfigured(t *testing.T) {
	env := newFixtureTenant(t)
	t.Setenv(envRecordingDomains, "")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--registered", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}
	result := decodeMeetingsResult(t, stdout.Bytes())
	if result.Disabled == "" || len(result.Accounts) != 0 {
		t.Errorf("result = %+v, want disabled with a reason and no account", result)
	}
	if n := env.tenant.requests(); n != 0 {
		t.Errorf("a disabled pass made %d Graph requests", n)
	}
}

package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/iap"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

func sliceGet(t *testing.T, addr, query, assertion string) (int, []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+slicePath+"?"+query, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(iap.Header, assertion)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, body
}

// The slice reader naming an owner is answered what MayRead grants that
// owner — their meetings and the captures those cite — and never another's,
// nor their slack or hubspot; anybody else naming an owner is refused in
// words.
func TestTheSliceReaderFetchesOnlyWhatMayReadGrantsTheOwnerItNames(t *testing.T) {
	store := clitest.IsolatedStore(t)
	cited := func(name, handle string) (key, hash string) {
		body := `{"text":"` + name + `'s transcript"}`
		key = storeConversation(t, store, intakedomain.SourceKindTeams, "teams/meetings/"+name+"/1", body,
			func(a *intakedomain.Association) {
				a.Participants = []intakedomain.Participant{{DisplayName: name, Handle: handle, Role: "attendee"}}
			})
		return key, contenthash.String(body)
	}
	adaCapture, adaHash := cited("ada", "ada@acme.example")
	bobCapture, bobHash := cited("bob", "bob@acme.example")
	storeConversation(t, store, intakedomain.SourceKindHubSpot, "hubspot/threads/7/messages/2", `{"text":"ada's deal"}`,
		func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "sender"}}
		})
	adaMeeting := storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) {
		c.ContentHash = adaHash
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}}
	}))
	bobMeeting := storeMeeting(t, store, meetingCapture("bb", func(c *meetingdomain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af"
		c.OccurredAt = c.OccurredAt.Add(2 * time.Hour)
		c.ContentHash = bobHash
		c.Participants = []meetingdomain.Participant{{DisplayName: "Bob", Handle: "bob@acme.example", Role: "organizer"}}
	}))
	writeSearchConfig(t, store, "[search]\npublic = [\"hubspot\"]\n\n[serve]\nslice_reader = \"Mario-Worker@example-project.iam.gserviceaccount.com\"\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	worker := keys.accountAssertion(t, vaultReader)

	slice := func(owner string) (captures, documents []string) {
		t.Helper()
		status, body := sliceGet(t, addr, "owner="+url.QueryEscape(owner), worker)
		var held corpusapp.Holdings
		if err := json.Unmarshal(body, &held); status != http.StatusOK || err != nil {
			t.Fatalf("the slice of %s = %d %s (%v), want its listing", owner, status, body, err)
		}
		for _, c := range held.Captures {
			captures = append(captures, c.Key)
		}
		for _, d := range held.Documents {
			documents = append(documents, d.Hash)
		}
		slices.Sort(captures)
		return captures, documents
	}
	if captures, documents := slice("Ada@Acme.example"); !slices.Equal(captures, []string{adaCapture}) || !slices.Equal(documents, []string{adaMeeting}) {
		t.Errorf("ada's slice = %v and %v, want her meeting and its transcript alone", captures, documents)
	}

	for _, key := range []string{adaMeeting, adaCapture, adaCapture + ".intake.json"} {
		if status, body := sliceGet(t, addr, "owner=ada@acme.example&key="+url.QueryEscape(key), worker); status != http.StatusOK || len(body) == 0 {
			t.Errorf("ada's %s = %d, want its bytes", key, status)
		}
	}
	for _, key := range []string{bobMeeting, bobCapture, "intake/../config.toml"} {
		if status, _ := sliceGet(t, addr, "owner=ada@acme.example&key="+url.QueryEscape(key), worker); status != http.StatusNotFound {
			t.Errorf("ada's slice reading %s = %d, want 404", key, status)
		}
	}

	for name, assertion := range map[string]string{
		"an employee":     keys.assertion(t, "ada@acme.example"),
		"another account": keys.accountAssertion(t, "someone@example-project.iam.gserviceaccount.com"),
	} {
		status, body := sliceGet(t, addr, "owner=bob@acme.example", assertion)
		if want := map[string]int{"an employee": http.StatusForbidden, "another account": http.StatusUnauthorized}[name]; status != want {
			t.Errorf("%s naming an owner = %d, want %d", name, status, want)
		}
		if name == "an employee" && !strings.Contains(string(body), "slice_reader") {
			t.Errorf("an employee naming an owner was refused with %q, want the reason in words", body)
		}
	}
	if status, _ := readerGet(t, addr, "/v1/custody", worker); status != http.StatusUnauthorized {
		t.Errorf("the slice reader's own custody = %d, want 401: it is admitted at %s alone", status, slicePath)
	}
}

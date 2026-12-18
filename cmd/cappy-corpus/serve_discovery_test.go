package main

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// Behind IAP, discovery names only the participants of meetings the verified
// reader may read under MayRead — never another meeting's — and an
// unidentified request is refused before it is asked anything.
func TestServeDiscoveryNamesOnlyTheReadersReadableParticipants(t *testing.T) {
	store := clitest.IsolatedStore(t)
	storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) {
		c.Participants = []meetingdomain.Participant{
			{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"},
			{DisplayName: "Bo", Handle: "bo@acme.example", Role: "attendee"},
		}
	}))
	storeMeeting(t, store, meetingCapture("bb", func(c *meetingdomain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af"
		c.OccurredAt = c.OccurredAt.Add(2 * time.Hour)
		c.Participants = []meetingdomain.Participant{{DisplayName: "Cy", Handle: "cy@acme.example", Role: "organizer"}}
	}))
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	status, body := readerGet(t, addr, corpusapp.DiscoveryPath+"?field=participant", keys.assertion(t, "ada@acme.example"))
	fields, _ := body["fields"].(map[string]any)
	if got := fmt.Sprint(fields["participant"]); status != http.StatusOK || got != "[ada@acme.example bo@acme.example]" {
		t.Errorf("ada's participants = %d %v, want ada and bo and never cy", status, body)
	}
	if status, _ := readerGet(t, addr, corpusapp.DiscoveryPath, ""); status != http.StatusUnauthorized {
		t.Errorf("an unidentified discovery = %d, want 401", status)
	}
}

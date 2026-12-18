package slack_test

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
)

// directoryServer answers conversations.list and users.list from
// testdata/slack, each in two pages joined by Slack's cursor.
func directoryServer(t *testing.T) *httptest.Server {
	t.Helper()
	fixtures := filepath.Join("..", "..", "..", "..", "testdata", "slack")
	server := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/api/")
		if name != "conversations.list" && name != "users.list" {
			t.Errorf("unexpected request %s", r.URL.RequestURI())
			rw.WriteHeader(http.StatusNotFound)
			return
		}
		if r.URL.Query().Get("cursor") != "" {
			name += ".page-2"
		}
		body, err := os.ReadFile(filepath.Join(fixtures, name+".json"))
		if err != nil {
			t.Fatalf("read fixture: %v", err)
		}
		_, _ = rw.Write(body)
	}))
	t.Cleanup(server.Close)
	return server
}

func TestDirectoryNamesEveryChannelAndPersonAcrossBothPages(t *testing.T) {
	t.Parallel()
	server := directoryServer(t)

	names, err := slack.NewClient("xoxb-test", slack.WithBaseURL(server.URL)).Directory(t.Context())
	if err != nil {
		t.Fatalf("Directory() error = %v", err)
	}

	if got := names.Channel("C0INTAKE"); got != "#customer-intake (C0INTAKE)" {
		t.Errorf("Channel(C0INTAKE), from the second page = %q", got)
	}
	if got := names.Channel("C0GENERAL"); got != "#general (C0GENERAL)" {
		t.Errorf("Channel(C0GENERAL) = %q", got)
	}
	if got, _ := names.User("U0OTTO"); got != "Otto Example (U0OTTO)" {
		t.Errorf("User(U0OTTO), from the second page = %q", got)
	}
	if got, _ := names.User("U0TILLY"); got != "Tilly Example (U0TILLY)" {
		t.Errorf("User(U0TILLY) = %q, want the real name before the display name", got)
	}
	// An id neither listing named is drawn alone, never blank or guessed.
	if got := names.Channel("C0TRIALS"); got != "C0TRIALS" {
		t.Errorf("Channel(C0TRIALS), unlisted = %q, want the id alone", got)
	}
	if got, ok := names.User("U0HUGO"); ok {
		t.Errorf("User(U0HUGO), unlisted = %q, want no name", got)
	}
}

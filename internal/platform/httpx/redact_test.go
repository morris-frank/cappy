package httpx

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// secrets is every place a credential can ride in a URL. None of them may
// reach a redacted URL or an error string built from one.
var secrets = []string{"hunter2", "alice", "sig-secret", "api-key-secret", "token-secret", "frag-secret"}

const leaky = "https://alice:hunter2@storage.example/v1.0/users/ada/content?sig=sig-secret&api_key=api-key-secret&access_token=token-secret#frag-secret"

func assertNoSecret(t *testing.T, what, got string) {
	t.Helper()
	for _, secret := range secrets {
		if strings.Contains(got, secret) {
			t.Errorf("%s = %q, carries %q", what, got, secret)
		}
	}
}

func TestRedactURLKeepsThePathAndDropsEveryCredential(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ raw, want string }{
		{leaky, "https://storage.example/v1.0/users/ada/content"},
		// Slack's: the query names the channel, the cursor and the window.
		{"https://slack.com/api/conversations.history?channel=C0123&cursor=abc", "https://slack.com/api/conversations.history"},
		{"https://example.com/path?", "https://example.com/path"},
		{"https://example.com/path", "https://example.com/path"},
		{"://not a url", "[unparseable url]"},
	} {
		got := RedactURL(tc.raw)
		if got != tc.want {
			t.Errorf("RedactURL(%q) = %q, want %q", tc.raw, got, tc.want)
		}
		assertNoSecret(t, "RedactURL", got)
	}
}

// A transport failure stringifies through *url.Error, which quotes the URL
// whole; RedactErr's string keeps the path and none of the credentials, and
// the cause is still reachable.
func TestRedactErrKeepsNoSecretInATransportError(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Close() // Closed: the connection is refused.
	target := strings.Replace(leaky, "https://storage.example", "http://"+server.Listener.Addr().String(), 1)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
	if err != nil {
		t.Fatalf("NewRequest: %v", err)
	}
	resp, err := New(WithRetry(1, 0)).Do(req)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatal("Get() error = nil, want a refused connection")
	}
	if !strings.Contains(err.Error(), "token-secret") {
		t.Fatalf("unredacted error = %q, want the fixture to show the leak RedactErr closes", err)
	}

	redacted := RedactErr(err)
	assertNoSecret(t, "RedactErr", redacted.Error())
	if !strings.Contains(redacted.Error(), "/v1.0/users/ada/content") {
		t.Errorf("RedactErr = %q, want the path retained", redacted)
	}
	if errors.Unwrap(redacted) == nil {
		t.Errorf("RedactErr = %q, want the transport cause wrapped", redacted)
	}

	plain := errors.New("not a transport error")
	if got := RedactErr(plain); !errors.Is(got, plain) {
		t.Errorf("RedactErr(plain) = %v, want it unchanged", got)
	}
}

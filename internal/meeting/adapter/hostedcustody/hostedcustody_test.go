package hostedcustody

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// listener answers each read by its key, and each upload by the status the
// key names, checking the bearer token on every request.
func listener(t *testing.T) Client {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer ada-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch key := r.URL.Query().Get("key"); {
		case r.Method == http.MethodGet && key == "held":
			_, _ = io.WriteString(w, `{"ok":true,"data":{"key":"held"}}`)
		case r.Method == http.MethodGet && key == "theirs":
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodGet:
			w.WriteHeader(http.StatusNotFound)
		case key == "new":
			w.WriteHeader(http.StatusCreated)
		case key == "held":
			w.WriteHeader(http.StatusConflict)
			_, _ = io.WriteString(w, "nothing was overwritten\n")
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "not yours")
		}
	}))
	t.Cleanup(server.Close)
	return New(server.URL, "ada-token")
}

func TestAReadUnwrapsTheEnvelopeAndSaysARefusalOrAnAbsence(t *testing.T) {
	c := listener(t)
	var got struct{ Key string }
	if err := c.Read(t.Context(), "/v1/object", map[string][]string{"key": {"held"}}, &got); err != nil || got.Key != "held" {
		t.Errorf("held: %+v, %v", got, err)
	}
	if err := c.Read(t.Context(), "/v1/object", map[string][]string{"key": {"theirs"}}, &got); !errors.Is(err, ErrRefused) {
		t.Errorf("theirs: err = %v, want ErrRefused", err)
	}
	if err := c.Read(t.Context(), "/v1/object", map[string][]string{"key": {"gone"}}, &got); !errors.Is(err, objectstore.ErrNotFound) {
		t.Errorf("gone: err = %v, want ErrNotFound", err)
	}
	if err := New(c.base, "eve-token").Read(t.Context(), "/v1/object", nil, &got); !errors.Is(err, ErrRefused) {
		t.Errorf("another identity: err = %v, want ErrRefused", err)
	}
}

func TestAnUploadSaysCreatedHeldOrRefusedInTheListenersWords(t *testing.T) {
	c := listener(t)
	upload := func(key string) error {
		return c.Upload(t.Context(), func(ctx context.Context, base string) (*http.Request, error) {
			return http.NewRequestWithContext(ctx, http.MethodPost, base+"/upload?key="+key, strings.NewReader("bytes"))
		})
	}
	if err := upload("new"); err != nil {
		t.Errorf("new: %v", err)
	}
	if err := upload("held"); !errors.Is(err, ErrHeld) || !strings.HasSuffix(err.Error(), ": nothing was overwritten") {
		t.Errorf("held: err = %v, want ErrHeld in the listener's words", err)
	}
	if err := upload("theirs"); !errors.Is(err, ErrRefused) || !strings.HasSuffix(err.Error(), ": not yours") {
		t.Errorf("theirs: err = %v, want ErrRefused in the listener's words", err)
	}
}

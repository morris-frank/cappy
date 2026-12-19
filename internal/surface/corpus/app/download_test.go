package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// heldBytes is a custody holding objects by key, whole, and media by key, as
// streams of the type given.
type heldBytes struct {
	objects map[string]string
	media   map[string]string // key to media type; the bytes are the key's
}

func (heldBytes) Holdings(context.Context) (Holdings, error)            { return Holdings{}, nil }
func (heldBytes) Kept(context.Context, []string) ([]HeldCapture, error) { return nil, nil }

func (h heldBytes) Object(_ context.Context, key string) ([]byte, bool, error) {
	body, ok := h.objects[key]
	return []byte(body), ok, nil
}

func (h heldBytes) Media(_ context.Context, key string) (Media, bool, error) {
	mediaType, ok := h.media[key]
	if !ok {
		return Media{}, false, nil
	}
	blob := objectstore.Blob{ReadSeekCloser: closed{strings.NewReader(key)}, Size: int64(len(key)), Generation: "7", Modified: time.Date(2026, 11, 2, 8, 0, 0, 0, time.UTC)}
	return Media{Blob: blob, MediaType: mediaType}, true, nil
}

// /download hands a held object or a document's markdown over as a file
// named so no header misreads it, and /media plays in place only what a
// viewer plays; anything not held is 404.
func TestDownloadAndMediaHandOverWhatIsHeld(t *testing.T) {
	custody := heldBytes{
		objects: map[string]string{"sha256:ab cd\"ef": "held bytes"},
		media:   map[string]string{"intake/web/page.html": "text/html", "intake/teams/talk.mp3": "audio/mpeg"},
	}
	corpus := &fakeCorpus{docs: []Document{{Locator: "notes/trial plan", Markdown: "# plan"}}}
	page := NewPage(NewAnswers(corpus, custody), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for _, test := range []struct {
		name, target, rangeHeader string
		status                    int
		body, contentType, disp   string
		etag                      string
	}{
		{name: "custody key", target: "/download?key=sha256:ab%20cd%22ef", status: http.StatusOK, body: "held bytes", contentType: "application/octet-stream", disp: `attachment; filename="sha256_ab_cd_ef"`},
		{name: "locator", target: "/download?locator=notes/trial%20plan", status: http.StatusOK, body: "# plan", contentType: "text/markdown; charset=utf-8", disp: `attachment; filename="trial_plan.md"`},
		{name: "unknown key", target: "/download?key=sha256:00", status: http.StatusNotFound},
		{name: "unknown locator", target: "/download?locator=notes/absent", status: http.StatusNotFound},
		{name: "neither", target: "/download", status: http.StatusNotFound},
		{name: "media key downloaded", target: "/download?key=intake/teams/talk.mp3", status: http.StatusOK, body: "intake/teams/talk.mp3", contentType: "application/octet-stream", disp: `attachment; filename="talk.mp3"`, etag: `"7"`},
		{name: "unknown media key downloaded", target: "/download?key=intake/teams/absent.mp3", status: http.StatusNotFound},
		{name: "inline media", target: "/media?key=intake/teams/talk.mp3", status: http.StatusOK, body: "intake/teams/talk.mp3", contentType: "audio/mpeg", etag: `"7"`},
		{name: "page never inline", target: "/media?key=intake/web/page.html", status: http.StatusOK, body: "intake/web/page.html", contentType: "application/octet-stream", etag: `"7"`},
		{name: "media range", target: "/media?key=intake/teams/talk.mp3", rangeHeader: "bytes=7-11", status: http.StatusPartialContent, body: "teams", contentType: "audio/mpeg", etag: `"7"`},
		{name: "media without key", target: "/media", status: http.StatusNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, test.target, nil)
			if test.rangeHeader != "" {
				req.Header.Set("Range", test.rangeHeader)
			}
			rec := httptest.NewRecorder()
			page.Handler().ServeHTTP(rec, req)
			if rec.Code != test.status {
				t.Fatalf("status = %d, want %d", rec.Code, test.status)
			}
			if test.status/100 != 2 {
				return
			}
			h := rec.Header()
			if rec.Body.String() != test.body || h.Get("Content-Type") != test.contentType || h.Get("Content-Disposition") != test.disp || h.Get("ETag") != test.etag {
				t.Errorf("got %q with %v, want %q typed %q, disposition %q, ETag %q", rec.Body.String(), h, test.body, test.contentType, test.disp, test.etag)
			}
			if h.Get("X-Content-Type-Options") != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", h.Get("X-Content-Type-Options"))
			}
		})
	}
}

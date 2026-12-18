package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// fakeWorker is the worker's API as cappy hears it: each row answers the data
// a test gave it, or refuses in words, and every request is kept. A row
// nobody set answers 404, as the worker does for a row it does not offer.
type fakeWorker struct {
	*worker
	// url is where it listens, for a test that runs cappy whole.
	url string

	mu      sync.Mutex
	data    map[string]string
	refused map[string]refusal
	heard   []heard
}

type refusal struct {
	status int
	words  string
}

// heard is one request: the row's API verb, its content type and body.
type heard struct {
	verb, contentType string
	body              []byte
}

func newFakeWorker(t *testing.T) *fakeWorker {
	t.Helper()
	f := &fakeWorker{data: map[string]string{}, refused: map[string]refusal{}}
	srv := httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(srv.Close)
	f.worker, f.url = mustWorker(t, srv.URL, ""), srv.URL
	return f
}

func (f *fakeWorker) serve(w http.ResponseWriter, r *http.Request) {
	verb := strings.TrimPrefix(r.URL.Path, surfaceapi.Prefix+"/")
	body, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.heard = append(f.heard, heard{verb: verb, contentType: r.Header.Get("Content-Type"), body: body})
	data, ok := f.data[verb]
	no, refused := f.refused[verb]
	f.mu.Unlock()
	switch {
	case refused:
		w.WriteHeader(no.status)
		_, _ = fmt.Fprintf(w, `{"operation":%q,"error":%q}`, verb, no.words)
	case ok:
		_, _ = fmt.Fprintf(w, `{"operation":%q,"status":"ok","summary":"done","data":%s}`, verb, data)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeWorker) answer(verb string, data any) {
	raw, err := json.Marshal(data)
	if err != nil {
		panic(err)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.data[verb] = string(raw)
}

func (f *fakeWorker) refuse(verb string, status int, words string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.refused[verb] = refusal{status, words}
}

// calls is every request a row heard, in order.
func (f *fakeWorker) calls(verb string) []heard {
	f.mu.Lock()
	defer f.mu.Unlock()
	var got []heard
	for _, h := range f.heard {
		if h.verb == verb {
			got = append(got, h)
		}
	}
	return got
}

// dictates answers a recording row with the words, and where the worker did
// or did not put them.
func (f *fakeWorker) dictates(verb, destination string, applied bool, text string) {
	f.answer(verb, dictated{Destination: destination, Applied: applied, Text: text})
}

// boards answers the board row with a snapshot and the desk's quota.
func (f *fakeWorker) boards(s tui.Snapshot, q launchpadapp.QuotaStatus) {
	f.answer("board", map[string]any{surfaceapi.BoardSnapshot: s, surfaceapi.BoardDesk: q})
}

// speaks answers speak and explain with audio and the script it says.
func (f *fakeWorker) speaks(verb, script string) {
	f.answer(verb, map[string]any{"audio": []byte("mp3 bytes"), "format": "mp3", "script": script})
}

// withPlayer replaces the desktop's player, and returns what it was handed.
func withPlayer(t *testing.T) *[]string {
	t.Helper()
	var opened []string
	original := openAudio
	openAudio = func(_ context.Context, path string) error {
		opened = append(opened, path)
		return nil
	}
	t.Cleanup(func() { openAudio = original })
	return &opened
}

func runCappy(t *testing.T, f *fakeWorker, args ...string) (stdout, stderr string, code int) {
	t.Helper()
	t.Setenv(envWorkerURL, f.url)
	var out, errOut bytes.Buffer
	code = execute(args, &out, &errOut)
	return out.String(), errOut.String(), code
}

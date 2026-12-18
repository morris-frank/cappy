package openrouterocr

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fakeRouter answers every POST with one fixture and records what it was sent.
type fakeRouter struct {
	status  int
	fixture string
	posts   atomic.Int32
	auth    string
	request map[string]any
}

func (f *fakeRouter) serve(t *testing.T) (*httptest.Server, *Client) {
	t.Helper()
	answer, err := os.ReadFile("testdata/" + f.fixture)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.posts.Add(1)
		f.auth = r.Header.Get("Authorization")
		if err := json.NewDecoder(r.Body).Decode(&f.request); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if f.status != 0 {
			w.WriteHeader(f.status)
		}
		_, _ = w.Write(answer)
	}))
	t.Cleanup(srv.Close)
	return srv, New("or-key", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
}

// file is the file part the request carried.
func (f *fakeRouter) file(t *testing.T) map[string]any {
	t.Helper()
	messages := f.request["messages"].([]any)
	for _, part := range messages[0].(map[string]any)["content"].([]any) {
		if p := part.(map[string]any); p["type"] == "file" {
			return p["file"].(map[string]any)
		}
	}
	t.Fatalf("no file part in %v", f.request)
	return nil
}

const pdf = "%PDF-1.7 bytes"

func TestAPDFIsSentInlineUnderMistralOCRAndItsParsedTextUnwrapped(t *testing.T) {
	fake := &fakeRouter{fixture: "answer.json"}
	_, c := fake.serve(t)

	got, err := c.Convert(context.Background(), "paper.pdf", strings.NewReader(pdf))
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if want := "# Rhizosphere nitrogen\n\nAbstract words.\n\n## Methods\n\nMore words.\n"; got.Markdown != want {
		t.Errorf("Markdown = %q, want %q: the text parts in order, the image dropped, the <file> wrapper gone", got.Markdown, want)
	}
	if got.Converter != Name {
		t.Errorf("Converter = %q, want %q", got.Converter, Name)
	}
	if fake.auth != "Bearer or-key" {
		t.Errorf("Authorization = %q", fake.auth)
	}
	plugins, _ := json.Marshal(fake.request["plugins"])
	if string(plugins) != `[{"id":"file-parser","pdf":{"engine":"mistral-ocr"}}]` {
		t.Errorf("plugins = %s, want file-parser under mistral-ocr", plugins)
	}
	if fake.request["max_tokens"] != float64(1) {
		t.Errorf("max_tokens = %v, want 1: the model's answer is never read", fake.request["max_tokens"])
	}
	file := fake.file(t)
	if want := "data:application/pdf;base64," + base64.StdEncoding.EncodeToString([]byte(pdf)); file["file_data"] != want || file["filename"] != "paper.pdf" {
		t.Errorf("file = %v, want the PDF inline as a data URL", file)
	}
}

func TestALargePDFIsHandedOverAsTheURLCustodyMinted(t *testing.T) {
	fake := &fakeRouter{fixture: "answer.json"}
	_, c := fake.serve(t)

	signed := "https://storage.googleapis.com/corpus/mario/intake/paper.pdf?X-Goog-Signature=abc"
	if _, err := c.ConvertURL(context.Background(), "paper.pdf", "application/pdf", signed); err != nil {
		t.Fatalf("ConvertURL: %v", err)
	}
	if file := fake.file(t); file["file_data"] != signed {
		t.Errorf("file_data = %v, want the signed URL", file["file_data"])
	}
}

// A model that fails after the file was parsed — a long book over its context
// — still answers the parse, under error.metadata, which is the measurement.
func TestTextParsedBeforeTheModelRefusedIsStillTheConversion(t *testing.T) {
	fake := &fakeRouter{status: http.StatusBadRequest, fixture: "parsed_then_refused.json"}
	_, c := fake.serve(t)

	got, err := c.Convert(context.Background(), "book.pdf", strings.NewReader(pdf))
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	if got.Markdown != "# A long book\n\nChapter one.\n" {
		t.Errorf("Markdown = %q", got.Markdown)
	}
}

func TestEveryRefusalIsAnErrorAndTheBillablePOSTIsNeverRetried(t *testing.T) {
	cases := []struct {
		name, fixture string
		status        int
		want          string
	}{
		{"rate limited", "rate_limited.json", http.StatusTooManyRequests, "(429)"},
		{"no parsed file", "no_annotations.json", 0, ErrNoText.Error()},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRouter{status: tc.status, fixture: tc.fixture}
			_, c := fake.serve(t)
			_, err := c.Convert(context.Background(), "paper.pdf", strings.NewReader(pdf))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Convert error = %v, want one naming %q", err, tc.want)
			}
			if fake.posts.Load() != 1 {
				t.Errorf("posts = %d, want 1", fake.posts.Load())
			}
		})
	}
}

func TestWhatMistralOCRCannotReadIsRefusedBeforeAnythingIsSpent(t *testing.T) {
	fake := &fakeRouter{fixture: "answer.json"}
	_, c := fake.serve(t)

	if _, err := c.Convert(context.Background(), "slides.pptx", strings.NewReader("PK\x03\x04")); !errors.Is(err, ErrUnsupported) {
		t.Errorf("office bytes: error = %v, want ErrUnsupported", err)
	}
	if _, err := c.ConvertURL(context.Background(), "slides.pptx", "application/zip", "https://x"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("office URL: error = %v, want ErrUnsupported", err)
	}
	oversized := append([]byte("%PDF-"), bytes.Repeat([]byte{0}, MaxInline)...)
	if _, err := c.Convert(context.Background(), "scan.pdf", bytes.NewReader(oversized)); !errors.Is(err, ErrTooLarge) {
		t.Errorf("oversized: error = %v, want ErrTooLarge", err)
	}
	if fake.posts.Load() != 0 {
		t.Errorf("posts = %d, want none", fake.posts.Load())
	}
}

func TestAConversionThatOutlivesItsDeadlineIsAnError(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c := New("or-key", WithBaseURL(srv.URL), WithHTTPClient(srv.Client()))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err := c.Convert(ctx, "paper.pdf", strings.NewReader(pdf)); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Convert error = %v, want the deadline", err)
	}
}

func TestTheClientDoesNotHoldTheDefaultClient(t *testing.T) {
	if New("k").httpClient == http.DefaultClient {
		t.Fatal("the client holds http.DefaultClient")
	}
}

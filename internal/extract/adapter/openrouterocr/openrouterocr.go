// Package openrouterocr converts a PDF to markdown through OpenRouter's
// file-parser plugin under its "mistral-ocr" engine: one chat completion whose
// message carries the PDF as a file part, whose answer is ignored, and whose
// annotations carry the parsed text. Hand-written on httpx with no SDK, as
// internal/llm/adapter/openrouter is: one POST does not earn one.
//
// The completion is a vehicle and nothing more. The model is a cheap one, asked
// for one token, and what it says is never read: the plugin parses the file
// before the model sees it, and the parse is the measurement. Mistral's own
// model is the vehicle so the document reaches no processor the OCR did not.
//
// A PDF goes inline, base64 in the request, up to MaxInline; beyond that only
// as a URL OpenRouter fetches (ConvertURL), which custody mints short-lived.
// Mistral OCR reads PDFs alone, so an office document is refused here, as
// every refusal is, as an error the caller records as "could not convert".
//
// The POST is never retried, which is httpx's rule: it is billed per page.
package openrouterocr

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/extract/domain"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// Name is what a projection's provenance calls this converter.
const Name = "openrouter/mistral-ocr"

const (
	defaultEndpoint = "https://openrouter.ai/api/v1/chat/completions"

	// defaultModel carries the request and is asked for one token it then
	// ignores. Mistral's, so the parsed text reaches no vendor besides the
	// one whose OCR produced it.
	defaultModel = "mistralai/mistral-small-3.2-24b-instruct"

	// engine is the file-parser plugin's OCR engine, priced per page by
	// OpenRouter rather than per token.
	engine = "mistral-ocr"

	// MaxInline bounds a PDF sent base64 in the request body: 20 MiB, about
	// 27 MiB encoded. A larger one goes only by URL. Zotero's scanned
	// attachments reach 50-70 MB, which is why the URL exists at all.
	MaxInline = 20 << 20

	// timeout bounds one conversion: OCR of a few hundred pages is minutes,
	// not seconds, and a hang must still end the attempt, not the pass.
	timeout = 10 * time.Minute

	// maxErrorBody bounds how much of a refusal is quoted back.
	maxErrorBody = 4 << 10
)

var (
	// ErrUnsupported is a document Mistral OCR does not read: anything but a PDF.
	ErrUnsupported = errors.New("openrouter ocr: only a PDF is converted")
	// ErrTooLarge is a PDF over MaxInline with no URL to hand over instead.
	ErrTooLarge = errors.New("openrouter ocr: too large to send inline")
	// ErrNoText is an answer that carried no parsed file.
	ErrNoText = errors.New("openrouter ocr: the answer carried no parsed text")
)

// Client converts a PDF through OpenRouter.
type Client struct {
	apiKey     string
	endpoint   string
	model      string
	httpClient *http.Client
}

// Option configures a Client.
type Option func(*Client)

// WithBaseURL redirects the endpoint; tests point it at an httptest.Server.
func WithBaseURL(endpoint string) Option { return func(c *Client) { c.endpoint = endpoint } }

// WithHTTPClient replaces the client every call is made with.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.httpClient = h } }

// New returns a client spending apiKey.
func New(apiKey string, opts ...Option) *Client {
	c := &Client{
		apiKey:     apiKey,
		endpoint:   defaultEndpoint,
		model:      defaultModel,
		httpClient: httpx.New(httpx.WithTimeout(timeout)),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// Convert sends body inline, which only a PDF under MaxInline may be.
func (c *Client) Convert(ctx context.Context, name string, body io.Reader) (domain.Conversion, error) {
	data, err := io.ReadAll(io.LimitReader(body, MaxInline+1))
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: read %s: %w", name, err)
	}
	if !bytes.HasPrefix(data, []byte("%PDF-")) {
		return domain.Conversion{}, fmt.Errorf("%w: %s is not one", ErrUnsupported, name)
	}
	if len(data) > MaxInline {
		return domain.Conversion{}, fmt.Errorf("%w: %s is over %d MiB", ErrTooLarge, name, MaxInline>>20)
	}
	return c.parse(ctx, name, "data:application/pdf;base64,"+base64.StdEncoding.EncodeToString(data))
}

// ConvertURL hands OpenRouter a URL to fetch the PDF from, whatever its size.
func (c *Client) ConvertURL(ctx context.Context, name, mediaType, url string) (domain.Conversion, error) {
	if mediaType != "application/pdf" {
		return domain.Conversion{}, fmt.Errorf("%w: %s is %s", ErrUnsupported, name, mediaType)
	}
	return c.parse(ctx, name, url)
}

type filePart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	File *struct {
		Filename string `json:"filename"`
		FileData string `json:"file_data"`
	} `json:"file,omitempty"`
}

type annotation struct {
	Type string `json:"type"`
	File struct {
		Name    string `json:"name"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	} `json:"file"`
}

// answer is what parse reads of a completion or its refusal: the annotations,
// which OpenRouter returns under error.metadata when the model failed after
// the file was parsed, and nothing the model wrote.
type answer struct {
	Choices []struct {
		Message struct {
			Annotations []annotation `json:"annotations"`
		} `json:"message"`
	} `json:"choices"`
	Error *struct {
		Message  string `json:"message"`
		Metadata struct {
			FileAnnotations []annotation `json:"file_annotations"`
		} `json:"metadata"`
	} `json:"error"`
}

func (c *Client) parse(ctx context.Context, name, fileData string) (domain.Conversion, error) {
	part := filePart{Type: "file"}
	part.File = &struct {
		Filename string `json:"filename"`
		FileData string `json:"file_data"`
	}{Filename: name, FileData: fileData}
	request, err := json.Marshal(map[string]any{
		"model":      c.model,
		"max_tokens": 1,
		"messages": []map[string]any{{
			"role":    "user",
			"content": []filePart{{Type: "text", Text: "."}, part},
		}},
		"plugins": []map[string]any{{"id": "file-parser", "pdf": map[string]string{"engine": engine}}},
	})
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: build the request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(request))
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: build the request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+c.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.httpClient.Do(req)
	if err != nil {
		// A URL is never quoted: a signed one is a bearer credential until it
		// expires. net/url's error names only the endpoint.
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: convert %s: %w", name, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: read the answer for %s: %w", name, err)
	}

	var got answer
	decodeErr := json.Unmarshal(raw, &got)
	var annotations []annotation
	if decodeErr == nil {
		for _, choice := range got.Choices {
			annotations = append(annotations, choice.Message.Annotations...)
		}
		if got.Error != nil {
			annotations = append(annotations, got.Error.Metadata.FileAnnotations...)
		}
	}
	if markdown := text(annotations); markdown != "" {
		return domain.Conversion{Markdown: markdown, Converter: Name}, nil
	}
	if resp.StatusCode != http.StatusOK {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: %s refused (%d): %s", name, resp.StatusCode, snippet(raw))
	}
	if decodeErr != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: decode the answer for %s: %w", name, decodeErr)
	}
	if got.Error != nil {
		return domain.Conversion{}, fmt.Errorf("openrouter ocr: %s refused: %s", name, got.Error.Message)
	}
	return domain.Conversion{}, fmt.Errorf("%w: %s", ErrNoText, name)
}

// fileWrapper is the element OpenRouter wraps a parsed file's text in.
var fileWrapper = regexp.MustCompile(`(?s)^\s*<file\b[^>]*>\n?(.*?)\n?</file>\s*$`)

// text is the parsed markdown of the first file annotation: its text parts in
// order, unwrapped. An image part is dropped, its words already in the text.
func text(annotations []annotation) string {
	for _, a := range annotations {
		if a.Type != "file" {
			continue
		}
		var parts []string
		for _, part := range a.File.Content {
			if part.Type == "text" && strings.TrimSpace(part.Text) != "" {
				parts = append(parts, part.Text)
			}
		}
		joined := strings.Join(parts, "\n\n")
		if m := fileWrapper.FindStringSubmatch(joined); m != nil {
			joined = m[1]
		}
		if strings.TrimSpace(joined) != "" {
			return strings.TrimSpace(joined) + "\n"
		}
	}
	return ""
}

func snippet(raw []byte) string {
	if len(raw) > maxErrorBody {
		raw = raw[:maxErrorBody]
	}
	return strings.TrimSpace(string(raw))
}

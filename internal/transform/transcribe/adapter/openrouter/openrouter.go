// Package openrouter implements internal/transform/transcribe/app.Backend
// against OpenRouter's transcription endpoint, under the one key cappy already
// holds for every other model it asks. It replaced AssemblyAI's three-call
// upload, submit and poll with one synchronous request.
//
// The file travels as base64 `input_audio` in a JSON body, never as a
// multipart `file`: multipart caps at 25 MB, and a 29.6 MB WAV was answered
// whole, diarized, on 2026-10-26. The endpoint does not take every container:
// an AAC m4a is answered only "Provider returned 400", and a very large body
// is dropped, while a mono 16 kHz MP3 of about 48 kbps is transcribed. So an
// MP3 or WAV, known by its bytes and never its name, within transcodeAbove is
// sent exactly as read, and anything else is first transcoded to that MP3 by
// ffmpeg (transcode's doc), the transcript saying so (app.Transcript's
// Transcoded) while its audio hash stays the original bytes'.
//
// Speaker labels are the point of a transcript, so diarization is asked for
// on every request and a model that refuses it fails the call: there is
// deliberately no fallback to a model that would answer without speakers.
// The one exception is a consensus's other engines (WithDiarization), which
// vote on words while the first engine says who spoke. Hinted vocabulary
// (app.HintsFrom) travels as keyterms, bounded by what the model takes.
package openrouter

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/progress"
	"github.com/morris-frank/cappy/internal/transform/transcribe/app"
)

const (
	defaultEndpoint = "https://openrouter.ai/api/v1/audio/transcriptions"

	// Model is the speech model every request names. Exported so a caller can
	// read what Transcript.Model records without duplicating the literal.
	Model = "microsoft/mai-transcribe-2.5"

	// snippetLen bounds how much of a raw response body an error message
	// quotes, so a failure is diagnosable without dumping it into a terminal.
	snippetLen = 500

	// headerTimeout is how long a sent request waits for the answer, which
	// arrives only once the whole recording is transcribed: ten minutes of
	// audio took 35s on 2026-10-26, so httpx's minute would cut off an
	// ordinary meeting. ctx still carries the user's interrupt.
	headerTimeout = 30 * time.Minute

	// transcodeAbove is the largest MP3 or WAV sent as read; a larger one is
	// transcoded too. Below the 29.6 MB WAV answered on 2026-10-26, because
	// very large bodies have since been dropped; an hour at the transcoded
	// rate is about 21.6 MB.
	transcodeAbove = 24 << 20

	// Transcoding is what Transcript.Transcoded records for audio transcode
	// re-encoded, in the words of its arguments.
	Transcoding = "ffmpeg: mp3, mono, 16 kHz, 48 kbps"
)

// transcoder re-encodes the recording at src as Transcoding's MP3 at dst.
type transcoder func(ctx context.Context, src, dst string) error

// Backend is internal/transform/transcribe/app.Backend implemented against
// OpenRouter.
type Backend struct {
	apiKey         string
	model          string
	diarize        bool
	endpoint       string
	httpClient     *http.Client
	transcode      transcoder
	transcodeAbove int64
}

// Option customizes a Backend, in the shape the other vendor adapters use.
// Tests point it at an httptest.Server through export_test.go.
type Option func(*Backend)

// WithHTTPClient replaces the client the adapter calls with.
func WithHTTPClient(client *http.Client) Option {
	return func(b *Backend) { b.httpClient = client }
}

// WithModel asks model instead of Model.
func WithModel(model string) Option {
	return func(b *Backend) { b.model = model }
}

// WithDiarization false asks for words alone, for an engine whose speakers
// nobody reads; it then takes word timestamps explicitly.
func WithDiarization(diarize bool) Option {
	return func(b *Backend) { b.diarize = diarize }
}

// New builds a Backend authenticated with apiKey; where apiKey came from is the
// caller's concern (internal/platform/secrets). httpx never replays a POST, so
// a transcription that timed out is neither re-uploaded nor bought twice.
func New(apiKey string, opts ...Option) *Backend {
	b := &Backend{
		apiKey:         apiKey,
		model:          Model,
		diarize:        true,
		endpoint:       defaultEndpoint,
		httpClient:     httpx.New(httpx.WithResponseHeaderTimeout(headerTimeout)),
		transcode:      ffmpeg("ffmpeg"),
		transcodeAbove: transcodeAbove,
	}
	for _, opt := range opts {
		opt(b)
	}
	return b
}

type word struct {
	Word    string  `json:"word"`
	Start   float64 `json:"start"`
	End     float64 `json:"end"`
	Speaker *int    `json:"speaker"`
}

type transcriptionResponse struct {
	Text  string `json:"text"`
	Words []word `json:"words"`
}

type errorResponse struct {
	Error struct {
		Message  string `json:"message"`
		Metadata struct {
			ProviderName string          `json:"provider_name"`
			Raw          json.RawMessage `json:"raw"`
		} `json:"metadata"`
	} `json:"error"`
}

// Transcribe sends audio to OpenRouter, transcoded first where the package
// doc says, and maps the diarized answer to app.Transcript. filename names
// error messages, nothing more. audio is read to its end into a temporary
// file, which ffmpeg needs to seek and the size bound needs to measure; the
// body is then streamed from it, base64-encoded as it is read, so a long
// recording is never held in memory.
func (b *Backend) Transcribe(ctx context.Context, audio io.Reader, filename string, reporter progress.Stages) (app.Transcript, error) {
	dir, err := os.MkdirTemp("", "mario-transcribe-")
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: %w", filename, err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	src, kind, size, err := spool(audio, dir)
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: %w", filename, err)
	}
	send, transcoded := src, ""
	if kind == "" || size > b.transcodeAbove {
		send, kind, transcoded = src+".mp3", "mp3", Transcoding
		if err := b.transcode(ctx, src, send); err != nil {
			return app.Transcript{}, fmt.Errorf("openrouter: %s: %w", filename, err)
		}
	}
	f, err := os.Open(send) //nolint:gosec // a file this call just wrote under its own temporary directory
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: %w", filename, err)
	}
	defer func() { _ = f.Close() }()

	transcript, err := b.send(ctx, f, kind, filename, keyterms(b.model, app.HintsFrom(ctx).Vocabulary), reporter)
	transcript.Transcoded = transcoded
	return transcript, err
}

// spool copies audio to a file in dir, answering its path, its size and the
// format its first bytes name: "mp3" or "wav", or "" for anything else.
func spool(audio io.Reader, dir string) (path, kind string, size int64, err error) {
	path = dir + string(os.PathSeparator) + "recording"
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // a fixed name in a directory this call just made
	if err != nil {
		return "", "", 0, err
	}
	head := &prefix{limit: 12}
	size, err = io.Copy(f, io.TeeReader(audio, head))
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return "", "", 0, fmt.Errorf("read audio: %w", err)
	}
	return path, sniff(head.b), size, nil
}

// sniff names the formats sent as read by their first bytes: WAV's RIFF/WAVE
// header, and MP3's ID3 tag or MPEG audio frame sync. ADTS AAC shares the
// sync's eleven bits but not a layer, which MPEG audio never leaves 00.
func sniff(head []byte) string {
	switch {
	case len(head) >= 12 && string(head[:4]) == "RIFF" && string(head[8:12]) == "WAVE":
		return "wav"
	case len(head) >= 3 && string(head[:3]) == "ID3":
		return "mp3"
	case len(head) >= 2 && head[0] == 0xFF && head[1]&0xE0 == 0xE0 && head[1]&0x06 != 0 && head[1]&0x18 != 0x08:
		return "mp3"
	}
	return ""
}

// prefix keeps the first limit bytes written to it.
type prefix struct {
	b     []byte
	limit int
}

func (p *prefix) Write(b []byte) (int, error) {
	if room := p.limit - len(p.b); room > 0 {
		p.b = append(p.b, b[:min(room, len(b))]...)
	}
	return len(b), nil
}

// ffmpeg is a transcoder starting the named ffmpeg. It shells out because Go
// has no pure-Go decoder for what has to be read here — AAC in an MP4
// container, Opus, and whatever else a phone or a meeting tool writes — and
// the MP3 encoder cappy does hold (speak/adapter/mp3) takes PCM WAV alone.
// An ffmpeg not on PATH is app.ErrUnavailable wrapping exec.ErrNotFound, exit
// 4 naming ffmpeg, rather than a refusal of the recording, which nobody made.
func ffmpeg(name string) transcoder {
	return func(ctx context.Context, src, dst string) error {
		path, err := exec.LookPath(name)
		if err != nil {
			return fmt.Errorf("%w: %s, which transcodes this recording to the MP3 %s takes: %w", app.ErrUnavailable, name, Model, err)
		}
		cmd := exec.CommandContext(ctx, path, //nolint:gosec // ffmpeg on PATH, over two paths under this call's temporary directory
			"-nostdin", "-hide_banner", "-loglevel", "error", "-y",
			"-i", src, "-vn", "-map_metadata", "-1",
			"-ac", "1", "-ar", "16000", "-b:a", "48k", "-f", "mp3", dst)
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s could not transcode the recording: %w: %s", name, err, snippet(stderr.Bytes()))
		}
		return nil
	}
}

// send is the one request: kind is the format the body is declared as.
func (b *Backend) send(ctx context.Context, audio io.Reader, kind, filename string, terms []string, reporter progress.Stages) (app.Transcript, error) {
	reporter.Stage(progress.StageUploading)

	pipe, writer := io.Pipe()
	go func() { _ = writer.CloseWithError(b.writeRequest(writer, audio, kind, terms)) }()
	defer func() { _ = pipe.Close() }()
	body := &countingReader{r: pipe}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, b.endpoint, body)
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: build request: %w", filename, err)
	}
	req.Header.Set("Authorization", "Bearer "+b.apiKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := b.httpClient.Do(req)
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: request: %w", filename, reset(err, body.n.Load()))
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: read response: %w", filename, reset(err, body.n.Load()))
	}
	if resp.StatusCode != http.StatusOK {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: %w", filename, refusal(resp, raw, b.model))
	}

	var out transcriptionResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return app.Transcript{}, fmt.Errorf("openrouter: %s: decode response: %w: %s", filename, err, snippet(raw))
	}
	return mapTranscript(out, b.model), nil
}

// keytermLimits is the most keyterms a model takes where it is fewer than
// defaultKeyterms, as OpenRouter's transcription models list said on
// 2027-01-02 and their refusals corrected it; a longer list is refused, so it
// is cut, attendees first. A term of more than five words is dropped: some
// models refuse one.
var keytermLimits = map[string]int{"assemblyai/universal-3-6-pro": 100, "inworld/inworld-stt-1.5": 100, "x-ai/grok-stt-2.0": 100}

const defaultKeyterms = 1000

func keyterms(model string, vocabulary []string) []string {
	limit, ok := keytermLimits[model]
	if !ok {
		limit = defaultKeyterms
	}
	var out []string
	for _, term := range vocabulary {
		if len(out) < limit && len(strings.Fields(term)) <= 5 {
			out = append(out, term)
		}
	}
	return out
}

// writeRequest writes the request's JSON to w, encoding audio into it as it
// goes. The envelope is written by hand around the one field too large to
// marshal whole; every other value is marshalled.
func (b *Backend) writeRequest(w io.Writer, audio io.Reader, format string, terms []string) error {
	head, err := json.Marshal(struct {
		Model          string   `json:"model"`
		ResponseFormat string   `json:"response_format"`
		Diarize        bool     `json:"diarize,omitempty"`
		Granularities  []string `json:"timestamp_granularities,omitempty"`
		Keyterms       []string `json:"keyterms,omitempty"`
	}{b.model, "verbose_json", b.diarize, granularities(b.diarize), terms})
	if err != nil {
		return fmt.Errorf("encode request: %w", err)
	}
	formatJSON, err := json.Marshal(format)
	if err != nil {
		return fmt.Errorf("encode format: %w", err)
	}
	if _, err := fmt.Fprintf(w, `%s,"input_audio":{"format":%s,"data":"`, head[:len(head)-1], formatJSON); err != nil {
		return err
	}
	encoder := base64.NewEncoder(base64.StdEncoding, w)
	if _, err := io.Copy(encoder, audio); err != nil {
		return fmt.Errorf("read audio: %w", err)
	}
	if err := encoder.Close(); err != nil {
		return err
	}
	_, err = io.WriteString(w, `"}}`)
	return err
}

// granularities asks for word timestamps where diarization, which brings
// them, is not asked for.
func granularities(diarize bool) []string {
	if diarize {
		return nil
	}
	return []string{"word"}
}

// refusal words a non-200 answer. A 400 naming diarization is the model
// refusing speaker labels, said as such, because the remedy is a different
// model and not a retry. OpenRouter's own message for a provider's refusal is
// only "Provider returned 400", so the provider's name and its raw words,
// bounded, are what say why. A 400, 413, 415 or 422 is app.ErrRefused, the
// recording or the request refused, which a caller may say in these words; a
// refused key, spent credit or rate limit is a fault of cappy's and is not.
func refusal(resp *http.Response, raw []byte, model string) error {
	var parsed errorResponse
	message := snippet(raw)
	if json.Unmarshal(raw, &parsed) == nil && parsed.Error.Message != "" {
		message = parsed.Error.Message
		if strings.HasPrefix(message, "Provider returned ") {
			message += providerWords(parsed.Error.Metadata.ProviderName, parsed.Error.Metadata.Raw)
		}
	}
	if resp.StatusCode == http.StatusBadRequest && strings.Contains(strings.ToLower(message), "diariz") {
		return fmt.Errorf("%w: %w: %s refused speaker labels: %s", app.ErrRefused, ErrNoDiarization, model, message)
	}
	if refusedRecording(resp.StatusCode) {
		return fmt.Errorf("%w: %s: %s", app.ErrRefused, resp.Status, message)
	}
	return errors.New(resp.Status + ": " + message)
}

// refusedRecording is whether a status refuses what was sent rather than who
// sent it or how often.
func refusedRecording(status int) bool {
	switch status {
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnsupportedMediaType, http.StatusUnprocessableEntity:
		return true
	}
	return false
}

// providerWords is what the provider behind OpenRouter said: its name, and
// its raw body, a JSON string unquoted, bounded by snippetLen.
func providerWords(provider string, raw json.RawMessage) string {
	var text string
	if json.Unmarshal(raw, &text) != nil {
		text = string(raw)
	}
	words := ""
	if provider != "" {
		words += " (" + provider + ")"
	}
	if text = snippet([]byte(text)); text != "" && text != "null" {
		words += ": " + text
	}
	return words
}

// reset words an HTTP/2 stream reset, which the endpoint answers a body it
// will not take with instead of a status: after a 29.6 MB upload the answer
// is INTERNAL_ERROR, never a 413. It says so, with the bytes sent, because
// the remedy is a smaller recording and not a retry. Inferred, so said as
// likely; any other error passes through.
func reset(err error, sent int64) error {
	text := err.Error()
	if !strings.Contains(text, "INTERNAL_ERROR") && !strings.Contains(text, "stream error") {
		return err
	}
	return fmt.Errorf("the stream was reset after %d bytes were sent, likely a refusal of a body that size: %w", sent, err)
}

// countingReader counts the request body's bytes as the transport reads
// them, so a reset can say how much was sent.
type countingReader struct {
	r io.Reader
	n atomic.Int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n.Add(int64(n))
	return n, err
}

// ErrNoDiarization is a model refusing to label speakers. Nothing retries it
// without diarization: a transcript nobody can attribute is not one.
var ErrNoDiarization = errors.New("transcription without speaker labels refused")

// mapTranscript groups consecutive words with the same speaker into one
// utterance, timed by its first word's start and last word's end. Words and
// not segments, because a long recording's segments come back timed 0. The
// undiarized Text is kept only where no word came back at all.
func mapTranscript(r transcriptionResponse, model string) app.Transcript {
	transcript := app.Transcript{Model: "openrouter:" + model}
	var speaker *int // the raw speaker of the last utterance, which its label cannot tell from another unlabelled one
	for _, w := range r.Words {
		text := strings.TrimSpace(w.Word)
		if text == "" {
			continue
		}
		heard := app.Word{Text: text, Start: millis(w.Start), End: millis(w.End)}
		if n := len(transcript.Utterances); n > 0 && sameSpeaker(speaker, w.Speaker) {
			last := &transcript.Utterances[n-1]
			last.Text += " " + text
			last.End = heard.End
			last.Words = append(last.Words, heard)
			continue
		}
		transcript.Utterances = append(transcript.Utterances, app.Utterance{Speaker: speakerLabel(w.Speaker), Text: text, Start: heard.Start, End: heard.End, Words: []app.Word{heard}})
		speaker = w.Speaker
	}
	if len(transcript.Utterances) == 0 {
		transcript.Text = r.Text
	}
	return transcript
}

func sameSpeaker(a, b *int) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// speakerLabel letters a speaker as AssemblyAI did, A for 0, B for 1, then
// AA after Z, so a transcript reads the same whichever backend heard it. A
// word with no speaker is labelled "?" rather than attributed to anyone.
func speakerLabel(speaker *int) string {
	if speaker == nil || *speaker < 0 {
		return "?"
	}
	label := ""
	for n := *speaker + 1; n > 0; n = (n - 1) / 26 {
		label = string(rune('A'+(n-1)%26)) + label
	}
	return label
}

// millis converts the endpoint's seconds to app.Utterance's milliseconds.
func millis(seconds float64) int64 {
	return int64(math.Round(seconds * 1000))
}

func snippet(raw []byte) string {
	s := strings.TrimSpace(string(raw))
	if len(s) > snippetLen {
		return s[:snippetLen] + "…"
	}
	return s
}

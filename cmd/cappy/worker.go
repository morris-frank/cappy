package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The worker cappy asks, and who it asks as. A hosted worker is sent the
// dev's own token, token_source.go's: `cappy login`'s, or CAPPY_WORKER_TOKEN's
// pasted IAP bearer overriding it. A local worker on loopback takes none. CAPPY_WORKER_URL pins
// one worker; unset, config.toml's [[workers]] lists them and workers.go
// keeps which one is active.
const (
	envWorkerURL   = "CAPPY_WORKER_URL"
	envWorkerToken = "CAPPY_WORKER_TOKEN"
)

// hostedWorker is the hosted worker, which a downloaded cappy with no
// config.toml reaches alone; the token source adds /entra itself. Empty in
// source, stamped by release.yml from HOSTED_WORKER_URL.
var hostedWorker string

// errWorkerUnreachable is a worker that did not answer at all, which is
// different from one that answered no: there is nothing it refused.
var errWorkerUnreachable = errors.New("the worker is not answering")

// worker is the one door cappy has to anything cappy keeps: every operation
// is a row of the worker's API, named by its catalogue name, so the verb and
// the argument words come from the catalogue rather than a second spelling.
// Which worker a request reaches is resolved per request, so a switch moves
// every call after it, in this process and in any other cappy.
type worker struct {
	workers   workerSet
	tokens    tokenSource
	client    *http.Client
	catalogue console.Catalogue
	// retry is how long the stream waits before reconnecting.
	retry time.Duration

	mu sync.Mutex
	// reach is whether each worker answered the last time it was asked, by
	// name; one never asked is absent, which is unknown.
	reach map[string]launchpadapp.WorkerReach
	// streamed is the event stream's last word and the worker it was about.
	streamedTo string
	streamed   menubar.WorkerReading
}

func newWorker(getenv func(string) string) (*worker, error) {
	set, err := loadWorkerSet(getenv)
	if err != nil {
		return nil, err
	}
	return newWorkerOver(set, getenv), nil
}

func newWorkerOver(set workerSet, getenv func(string) string) *worker {
	return &worker{
		workers:   set,
		tokens:    newTokenSource(getenv, envWorkerToken, gceAccount),
		client:    httpx.New(httpx.WithResponseHeaderTimeout(10 * time.Minute)),
		catalogue: console.Default(),
		retry:     2 * time.Second,
		reach:     map[string]launchpadapp.WorkerReach{},
	}
}

// reached records whether t answered.
func (w *worker) reached(t workerTarget, r launchpadapp.WorkerReach) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.reach[t.name] = r
}

func (w *worker) reachOf(t workerTarget) launchpadapp.WorkerReach {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reach[t.name]
}

// answer is the API's envelope, its data left for the caller to decode.
type answer struct {
	Operation string          `json:"operation"`
	Status    string          `json:"status"`
	Summary   string          `json:"summary"`
	Data      json.RawMessage `json:"data"`
}

func (w *worker) operation(name string) (console.Operation, error) {
	for _, op := range w.catalogue.For(console.SurfaceAPI) {
		if op.Name == name {
			return op, nil
		}
	}
	return console.Operation{}, fmt.Errorf("cappy: the worker's API offers no %q", name)
}

func (w *worker) path(t workerTarget, op console.Operation) string {
	base := t.base.String()
	if w.signed(t) {
		base = w.tokens.hosted(base)
	}
	return base + surfaceapi.Prefix + "/" + op.Verb(console.SurfaceAPI)
}

// read is a GET of a read row.
func (w *worker) read(ctx context.Context, name string) (answer, error) {
	op, err := w.operation(name)
	if err != nil {
		return answer{}, err
	}
	t := w.workers.active()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.path(t, op), nil)
	if err != nil {
		return answer{}, err
	}
	return w.do(req, t, name)
}

// readNamed is a GET of a read row naming what it reads by the path's last
// segment, answered as an envelope.
func (w *worker) readNamed(ctx context.Context, name, segment string) (answer, error) {
	op, err := w.operation(name)
	if err != nil {
		return answer{}, err
	}
	t := w.workers.active()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.path(t, op)+"/"+url.PathEscape(segment), nil)
	if err != nil {
		return answer{}, err
	}
	return w.do(req, t, name)
}

// write is a POST of a write row, its arguments named by the row's words.
func (w *worker) write(ctx context.Context, name string, args ...string) (answer, error) {
	op, err := w.operation(name)
	if err != nil {
		return answer{}, err
	}
	words := strings.Fields(op.ArgumentFor(console.SurfaceAPI))
	if len(words) != len(args) {
		return answer{}, fmt.Errorf("cappy: %s takes %d argument(s), handed %d", name, len(words), len(args))
	}
	if len(words) == 0 {
		return w.post(ctx, op, name, http.NoBody)
	}
	named := map[string]string{}
	for i, word := range words {
		named[word] = args[i]
	}
	return w.writeJSON(ctx, name, named)
}

// writeJSON is a POST of a write row with a body of the caller's shape, for
// the one row taking more than strings: backlog-add's batch and shared flag.
func (w *worker) writeJSON(ctx context.Context, name string, body any) (answer, error) {
	op, err := w.operation(name)
	if err != nil {
		return answer{}, err
	}
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(body); err != nil {
		return answer{}, err
	}
	return w.post(ctx, op, name, &buf)
}

func (w *worker) post(ctx context.Context, op console.Operation, name string, body io.Reader) (answer, error) {
	t := w.workers.active()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.path(t, op), body)
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	return w.do(req, t, name)
}

// record uploads a recording as the request's body.
func (w *worker) record(ctx context.Context, name string, recording io.Reader, contentType string) (answer, error) {
	op, err := w.operation(name)
	if err != nil {
		return answer{}, err
	}
	t := w.workers.active()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, w.path(t, op), recording)
	if err != nil {
		return answer{}, err
	}
	req.Header.Set("Content-Type", contentType)
	return w.do(req, t, name)
}

// signed is whether t is sent the dev's token: a worker behind IAP, save one
// on loopback when the token is Entra's, since no gateway stands in front of it.
func (w *worker) signed(t workerTarget) bool {
	return t.iap && (!w.tokens.entra() || !t.local())
}

func (w *worker) send(req *http.Request, t workerTarget) (*http.Response, error) {
	if w.signed(t) {
		token, err := w.tokens.token(req.Context(), req.URL.String())
		if err != nil {
			return nil, err
		}
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := w.client.Do(req)
	if err != nil {
		if ctxErr := req.Context().Err(); ctxErr != nil {
			return nil, ctxErr
		}
		w.reached(t, launchpadapp.ReachSilent)
		return nil, cli.NewExitError(cli.ExitDependencyUnavailable,
			fmt.Errorf("%w: the worker %s is not answering (%w); start its `cappy-worker watch`, or switch with `cappy worker`", errWorkerUnreachable, t, err))
	}
	w.reached(t, launchpadapp.ReachAnswering)
	return resp, nil
}

// maxAnswer bounds an answer read whole: speech-dialogue's is a meeting's
// MP3 in base64, about 75 MiB an hour, so a gibibyte is over ten hours.
const maxAnswer = 1 << 30

func (w *worker) do(req *http.Request, t workerTarget, name string) (answer, error) {
	resp, err := w.send(req, t)
	if err != nil {
		return answer{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer+1))
	if err != nil {
		return answer{}, fmt.Errorf("cappy: read the worker's answer to %s: %w", name, err)
	}
	if len(raw) > maxAnswer {
		return answer{}, fmt.Errorf("cappy: the worker's answer to %s is over %d MiB", name, maxAnswer>>20)
	}
	if resp.StatusCode != http.StatusOK {
		return answer{}, w.refusal(t, resp.StatusCode, name, raw)
	}
	var a answer
	if err := json.Unmarshal(raw, &a); err != nil {
		return answer{}, fmt.Errorf("cappy: the worker's answer to %s is not an envelope: %w", name, err)
	}
	return a, nil
}

// refusal is a worker's no as the interaction contract's code, in its words.
// Who-are-you is the one said in cappy's: the worker names no reason.
func (w *worker) refusal(t workerTarget, status int, name string, raw []byte) error {
	var body struct {
		Error string `json:"error"`
	}
	_ = json.Unmarshal(raw, &body)
	words := body.Error
	if words == "" {
		words = http.StatusText(status)
	}
	err := fmt.Errorf("%s: %s", name, words)
	switch status {
	case http.StatusUnauthorized, http.StatusForbidden:
		return cli.NewExitError(cli.ExitDependencyUnavailable,
			fmt.Errorf("%s: the worker %s did not accept who cappy says you are; %s", name, t, w.tokens.refusedHint()))
	case http.StatusConflict:
		return cli.NewExitError(cli.ExitConflict, err)
	case http.StatusServiceUnavailable:
		return cli.NewExitError(cli.ExitDependencyUnavailable, err)
	case http.StatusBadRequest, http.StatusRequestEntityTooLarge:
		return cli.NewExitError(cli.ExitInvalidInvocation, err)
	}
	return cli.NewExitError(cli.ExitCapabilityFailure, err)
}

// event is one thing the worker's stream said happened.
type event struct {
	ID   uint64
	Kind string
	Data json.RawMessage
}

// follow reads the worker's event stream until ctx ends, reconnecting from
// the last id it saw, so a dropped connection is sent what it missed or a
// gap event saying it cannot be. A worker that stops answering is waited
// for, not given up on: the desk outlives a worker's restart. A switch drops
// the connection and follows the new worker from its start, because an
// event id is one worker's count and means nothing to another.
func (w *worker) follow(ctx context.Context, after uint64, handle func(event)) error {
	op, err := w.operation("events")
	if err != nil {
		return err
	}
	following := w.workers.active()
	for {
		t := w.workers.active()
		if t.name != following.name {
			following, after = t, 0
		}
		after = w.stream(ctx, t, w.path(t, op), after, handle)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(w.retry):
		}
	}
}

// streamedOn records the stream's last word on t: connected when err is nil.
func (w *worker) streamedOn(t workerTarget, err error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.streamedTo, w.streamed = t.name, menubar.WorkerReading{Read: true, Err: err}
}

// streamReading is the stream's last word on the active worker, unknown
// while it has said nothing about that one.
func (w *worker) streamReading() menubar.WorkerReading {
	t := w.workers.active()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.streamedTo != t.name {
		return menubar.WorkerReading{}
	}
	return w.streamed
}

// switchPoll is how often an open stream looks for a switch.
const switchPoll = 2 * time.Second

// stream reads one connection's events and answers the last id it saw, until
// the connection drops or cappy is switched away from t.
func (w *worker) stream(ctx context.Context, t workerTarget, path string, after uint64, handle func(event)) uint64 {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go w.watchSwitch(ctx, t, cancel)
	resp := w.openStream(ctx, t, path, after)
	if resp == nil {
		return after
	}
	defer func() { _ = resp.Body.Close() }()
	defer func() {
		if ctx.Err() == nil {
			w.streamedOn(t, errors.New("its event stream ended"))
		}
	}()
	return readEvents(resp.Body, after, handle)
}

// watchSwitch cancels the stream once cappy is switched away from t, looking
// every switchPoll until ctx ends.
func (w *worker) watchSwitch(ctx context.Context, t workerTarget, cancel context.CancelFunc) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(switchPoll):
			if w.workers.active().name != t.name {
				cancel()
				return
			}
		}
	}
}

// openStream asks t for its event stream from after and records the answer
// as the stream's word on t; it is nil where the stream did not open. A
// failure the stream's own cancellation caused says nothing about t.
func (w *worker) openStream(ctx context.Context, t workerTarget, path string, after uint64) *http.Response {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "text/event-stream")
	if after > 0 {
		req.Header.Set("Last-Event-ID", strconv.FormatUint(after, 10))
	}
	resp, err := w.send(req, t)
	if err != nil {
		if ctx.Err() == nil {
			var transport *url.Error
			if errors.As(err, &transport) {
				err = transport.Err
			}
			w.streamedOn(t, err)
		}
		return nil
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		w.streamedOn(t, fmt.Errorf("its event stream answered %s", resp.Status))
		return nil
	}
	w.streamedOn(t, nil)
	return resp
}

// readEvents hands each event body says to handle until it ends, and answers
// the last id it saw, after where it saw none.
func readEvents(body io.Reader, after uint64, handle func(event)) uint64 {
	var e event
	var data strings.Builder
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64<<10), 4<<20)
	for scanner.Scan() {
		line := scanner.Text()
		switch {
		case line == "":
			if e.Kind != "" {
				e.Data = json.RawMessage(data.String())
				handle(e)
				if e.ID > 0 {
					after = e.ID
				}
			}
			e, data = event{}, strings.Builder{}
		case strings.HasPrefix(line, ":"):
		case strings.HasPrefix(line, "id: "):
			e.ID, _ = strconv.ParseUint(strings.TrimPrefix(line, "id: "), 10, 64)
		case strings.HasPrefix(line, "event: "):
			e.Kind = strings.TrimPrefix(line, "event: ")
		case strings.HasPrefix(line, "data: "):
			data.WriteString(strings.TrimPrefix(line, "data: "))
		}
	}
	return after
}

// upload sends the recording at path to name's row. The file is the
// caller's: one cappy recorded is removed by whoever recorded it.
func (w *worker) upload(ctx context.Context, name, path string) (answer, error) {
	f, err := os.Open(path) //nolint:gosec // a recording the dev named or cappy made
	if err != nil {
		return answer{}, cli.NewExitError(cli.ExitInvalidInvocation, err)
	}
	defer func() { _ = f.Close() }()
	contentType := mime.TypeByExtension(strings.ToLower(filepath.Ext(path)))
	if !strings.HasPrefix(contentType, "audio/") && !strings.HasPrefix(contentType, "video/") {
		contentType = "application/octet-stream"
	}
	return w.record(ctx, name, f, contentType)
}

// dictated is a dictation row's data: where the words went, whether the
// worker put them there, and the words.
type dictated struct {
	Destination string `json:"destination"`
	Applied     bool   `json:"applied"`
	Text        string `json:"text"`
	Note        string `json:"note"`
}

func (a answer) dictated() (dictated, error) {
	var d dictated
	if err := json.Unmarshal(a.Data, &d); err != nil {
		return dictated{}, fmt.Errorf("cappy: the worker's %s answer: %w", a.Operation, err)
	}
	return d, nil
}

// deskBoard is the worker's board row: the launch board's snapshot, the
// desk's quota reading and the caller the worker identified.
type deskBoard struct {
	Snapshot tui.Snapshot             `json:"snapshot"`
	Desk     launchpadapp.QuotaStatus `json:"desk"`
	Caller   string                   `json:"caller"`
}

// boardReader is the board row, held for a moment so one frame's many reads,
// and the menu bar's beside them, cost one request.
type boardReader struct {
	w     *worker
	fresh time.Duration

	mu    sync.Mutex
	held  deskBoard
	err   error
	taken time.Time
}

func newBoardReader(w *worker) *boardReader { return &boardReader{w: w, fresh: 2 * time.Second} }

func (r *boardReader) read(ctx context.Context) (deskBoard, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.taken.IsZero() && time.Since(r.taken) < r.fresh {
		return r.held, r.err
	}
	r.held, r.err = deskBoard{}, nil
	var data map[string]json.RawMessage
	a, err := r.w.read(ctx, "board")
	if err == nil {
		err = json.Unmarshal(a.Data, &data)
	}
	if err == nil {
		err = json.Unmarshal(data[surfaceapi.BoardSnapshot], &r.held.Snapshot)
	}
	if err == nil && data[surfaceapi.BoardDesk] != nil {
		err = json.Unmarshal(data[surfaceapi.BoardDesk], &r.held.Desk)
	}
	if err == nil && data[surfaceapi.BoardCaller] != nil {
		err = json.Unmarshal(data[surfaceapi.BoardCaller], &r.held.Caller)
	}
	r.err, r.taken = err, time.Now()
	return r.held, r.err
}

// invalidate makes the next read ask, as an event saying something changed does.
func (r *boardReader) invalidate() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.taken = time.Time{}
}

// saw invalidates on any event but a log line, which changes no board.
func (r *boardReader) saw(e event) {
	if e.Kind != surfaceapi.EventLog {
		r.invalidate()
	}
}

func (r *boardReader) snapshot(ctx context.Context) (tui.Snapshot, error) {
	b, err := r.read(ctx)
	return b.Snapshot, err
}

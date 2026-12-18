package app

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// Prefix is what every REST route sits under: a caller pins the shape they
// were written against by the path.
const Prefix = "/v1"

// Endpoint answers the catalogue's REST rows: `GET /v1/search?query=` and
// `GET /v1/fetch?locator=`, GET only, each in the console envelope. A locator
// outside the public scope is 404 exactly as an absent one is.
type Endpoint struct {
	catalogue console.Catalogue
	answers   *Answers
	logger    *slog.Logger
}

// New builds the REST endpoint, refusing a catalogue that binds a mutating
// row here or a row nothing answers — both programming errors, so both fail at
// construction rather than at the first request.
func New(catalogue console.Catalogue, answers *Answers, logger *slog.Logger) (*Endpoint, error) {
	if answers == nil {
		return nil, fmt.Errorf("surface/corpus: the answers must be bound")
	}
	if logger == nil {
		logger = slog.Default()
	}
	endpoint := &Endpoint{catalogue: catalogue, answers: answers, logger: logger}
	handled := endpoint.operations()
	for _, op := range catalogue.For(console.SurfaceREST) {
		if op.Mutating {
			return nil, fmt.Errorf("surface/corpus: %s is mutating and this surface answers GET only", op.Name)
		}
		if _, ok := handled[op.Name]; !ok {
			return nil, fmt.Errorf("surface/corpus: the catalogue offers %s here and nothing answers it", op.Name)
		}
	}
	return endpoint, nil
}

func (e *Endpoint) operations() map[string]Operation {
	if e.answers == nil {
		return (&Answers{}).Operations()
	}
	return e.answers.Operations()
}

// Handler renders the routes from the catalogue: a row's verb is the last
// segment and its Argument the one query parameter read.
func (e *Endpoint) Handler() http.Handler {
	mux := http.NewServeMux()
	handled := e.operations()
	for _, op := range e.catalogue.For(console.SurfaceREST) {
		name, answer, parameter := op.Name, handled[op.Name], op.ArgumentFor(console.SurfaceREST)
		// A method in the pattern, so a write is the mux's 405 and never a
		// check this package could forget.
		mux.HandleFunc("GET "+Prefix+"/"+op.Verb(console.SurfaceREST), func(w http.ResponseWriter, r *http.Request) {
			e.serve(w, r, name, answer, parameter)
		})
	}
	return mux
}

func (e *Endpoint) serve(w http.ResponseWriter, r *http.Request, operation string, answer Operation, parameter string) {
	if key := r.URL.Query().Get(parameter); operation == "capture-read" && strings.HasPrefix(key, "intake/") && e.answers.custody != nil {
		e.serveObject(w, r, key)
		return
	}
	result, err := answer(r.Context(), r.URL.Query().Get(parameter))
	var notConsulted NotConsulted
	switch {
	case errors.Is(err, ErrInvalidArgument):
		writeJSON(w, http.StatusBadRequest, map[string]string{"operation": operation, "error": "?" + parameter + "= is required"})
		return
	case errors.Is(err, ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"operation": operation, "error": "no document at that locator"})
		return
	case errors.Is(err, ErrDependencyUnavailable):
		e.logger.WarnContext(r.Context(), "corpus surface: the listing is unavailable", "operation", operation, "err", err)
		w.Header().Set("Retry-After", "30")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"operation": operation, "error": "the listing is unavailable; retry"})
		return
	case errors.As(err, &notConsulted):
		// The reason is a reader's words (semantic.go), so it is sent.
		w.Header().Set("Retry-After", "10")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"operation": operation, "error": notConsulted.Error()})
		return
	case errors.Is(err, ErrVaultRendering):
		w.Header().Set("Retry-After", "30")
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"operation": operation, "error": "still rendering; retry"})
		return
	case err != nil:
		// Logged and not sent: a store's failure names paths on this machine.
		e.logger.ErrorContext(r.Context(), "corpus surface: an operation failed", "operation", operation, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"operation": operation, "error": "the operation failed"})
		return
	}
	envelope, err := result.Envelope()
	if err != nil {
		e.logger.ErrorContext(r.Context(), "corpus surface: a malformed envelope", "operation", operation, "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"operation": operation, "error": "the operation failed"})
		return
	}
	writeJSON(w, http.StatusOK, envelope)
}

// serveObject answers capture-read for a capture as Object does, envelope and
// all, but streams the bytes into the JSON's base64 rather than holding them:
// a recording runs to a gigabyte, past the service's memory. A failure once
// the bytes have started leaves the JSON unterminated, which no reader takes
// for a whole object.
func (e *Endpoint) serveObject(w http.ResponseWriter, r *http.Request, key string) {
	media, found, err := e.answers.custody.Media(r.Context(), key)
	switch {
	case err != nil:
		e.logger.ErrorContext(r.Context(), "corpus surface: an operation failed", "operation", "capture-read", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"operation": "capture-read", "error": "the operation failed"})
		return
	case !found:
		writeJSON(w, http.StatusNotFound, map[string]string{"operation": "capture-read", "error": "no document at that locator"})
		return
	}
	defer func() { _ = media.Close() }()
	// The envelope is built with no bytes and split where they go, so it is
	// still the one Envelope validates and shapes.
	envelope, err := console.Result{
		Operation: "capture-read",
		Status:    console.StatusOK,
		Summary:   fmt.Sprintf("%d bytes", media.Size),
		Data:      ObjectResult{SchemaVersion: resultVersion, Key: key, Data: []byte{}},
	}.Envelope()
	var encoded []byte
	if err == nil {
		encoded, err = json.Marshal(envelope)
	}
	if err != nil {
		e.logger.ErrorContext(r.Context(), "corpus surface: a malformed envelope", "operation", "capture-read", "err", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"operation": "capture-read", "error": "the operation failed"})
		return
	}
	const empty = `"data":""`
	head, tail, _ := strings.Cut(string(encoded), empty)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if _, err := io.WriteString(w, head+`"data":"`); err != nil {
		return
	}
	encoder := base64.NewEncoder(base64.StdEncoding, w)
	if _, err := io.Copy(encoder, media); err != nil {
		e.logger.ErrorContext(r.Context(), "corpus surface: an object stopped mid-stream", "operation", "capture-read", "err", err)
		return
	}
	if err := encoder.Close(); err != nil {
		return
	}
	_, _ = io.WriteString(w, `"`+tail+"\n")
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

// Logged records every request the listener answers as its method and its
// status and nothing else. Not the path: on this surface a query string is
// what somebody searched for, a form body is what somebody wrote, and a header
// may be a credential a gateway added — and the path is where the first of
// those arrives.
func Logged(next http.Handler, logger *slog.Logger) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		recorder := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(recorder, r)
		logger.InfoContext(r.Context(), "corpus surface", "method", r.Method, "status", recorder.status)
	})
}

// statusRecorder keeps the status a handler wrote. Nothing here streams, so it
// forwards no Flush; Unwrap is the way through for one that ever does.
type statusRecorder struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (s *statusRecorder) WriteHeader(status int) {
	if !s.wrote {
		s.status, s.wrote = status, true
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	s.wrote = true
	return s.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the connection underneath.
func (s *statusRecorder) Unwrap() http.ResponseWriter { return s.ResponseWriter }

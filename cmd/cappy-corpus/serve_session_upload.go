package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy"
	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/claudesession"
	"github.com/morris-frank/cappy/internal/intake/adapter/codexrollout"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/localsession"
	"github.com/morris-frank/cappy/internal/intake/adapter/redact"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakecontract "github.com/morris-frank/cappy/internal/intake/contract"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/idgen"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	publish "github.com/morris-frank/cappy/internal/publish/app"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// sessionUploadPath is an agent session's one way into custody: a desk
// (`cappy sessions push`) sends the session file as its harness wrote it,
// gzipped, with the facts its harness's records state, and serve redacts,
// holds and projects it, its one participant the verified uploader. Redaction
// is here, not on the desk, so the desk links no custody and every session
// held went through the one redactor. Behind IAP alone, as uploadPath is, and
// for its reason.
//
// The form is localsession.NewUpload's: the agent-session sidecar
// (ContentHash and Redaction unset), the harness's own title where only the
// desk can read it (Codex's threads table; may be empty) and the bytes. 201
// is held, 409 already held as these bytes. A request accepting
// localsession.OutcomesMediaType carries NewUploads' batch of those parts
// and is answered 200 with each session's status, in order; one that does
// not is a desk from before batches, answered as one session.
const sessionUploadPath = localsession.UploadPath

// sessionUploadLimit bounds a session's bytes once inflated: they are held
// whole to be redacted. The largest seen on a workstation was 34 MB.
const sessionUploadLimit = 256 << 20

const sessionMediaType = "application/jsonl"

// sessionBatchBudget is how long a batch takes sessions on before it answers
// the rest 503, unheld, so the answer beats Cloud Run's and the desk's 300 s:
// past them a batch's held sessions read as failed, and the next push sends
// and redacts them again (2026-12-02).
const sessionBatchBudget = 150 * time.Second

// sessionRedactor is gitleaks over cappy's rules, compiled once per process.
var sessionRedactor = sync.OnceValues(func() (*redact.Gitleaks, error) {
	return redact.New(cappy.GitleaksRules())
})

func (p teamCorpus) uploadSession(w http.ResponseWriter, r *http.Request) {
	reader, known := corpusapp.ReaderFrom(r.Context())
	if !known {
		http.Error(w, "nobody verified is uploading", http.StatusUnauthorized)
		return
	}
	// A batch is read while its sessions are redacted, so its body arrives
	// over longer than readTimeout; sessionBatchBudget bounds it instead.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	parts, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "the upload is not one session: "+err.Error(), http.StatusBadRequest)
		return
	}
	data, err := dataStore()
	if err != nil {
		http.Error(w, "hosted custody is unavailable", http.StatusServiceUnavailable)
		return
	}
	if r.Header.Get("Accept") != localsession.OutcomesMediaType {
		status, reason := holdSession(r.Context(), data, reader, parts)
		slog.InfoContext(r.Context(), "corpus surface: session upload", "status", status)
		if status != http.StatusCreated {
			http.Error(w, reason, status)
			return
		}
		w.WriteHeader(status)
		return
	}
	var answered localsession.Outcomes
	began := time.Now()
	for {
		sent, more, status, reason := nextSentSession(parts)
		if !more {
			break
		}
		if status == 0 && len(answered.Sessions) > 0 && time.Since(began) > p.batchBudget {
			status, reason = http.StatusServiceUnavailable, "serve is busy; the next push sends it again"
		}
		if status == 0 {
			status, reason = holdSent(r.Context(), data, reader, sent)
		}
		answered.Sessions = append(answered.Sessions, localsession.Outcome{Status: status, Reason: reason})
		if status == http.StatusBadRequest {
			break // the form is no longer read in step: what follows is unanswered
		}
	}
	slog.InfoContext(r.Context(), "corpus surface: session batch upload", "sessions", len(answered.Sessions))
	w.Header().Set("Content-Type", localsession.OutcomesMediaType)
	_ = json.NewEncoder(w).Encode(answered)
}

// sentSession is one session as a desk sent it.
type sentSession struct {
	capture intakedomain.SessionCapture
	title   string
	raw     []byte
	// running is a session its desk read while its harness still wrote it.
	running bool
	// end is the form's io.EOF where a session's first part was due.
	end error
}

// holdSession reads the form, redacts the session, holds it under its owner
// and writes the note it is read as, answering a status and its reason.
func holdSession(ctx context.Context, data objectstore.Store, owner string, parts *multipart.Reader) (int, string) {
	sent, status, reason := readSentSession(parts)
	if status != 0 {
		return status, reason
	}
	return holdSent(ctx, data, owner, sent)
}

// nextSentSession is readSentSession of a batch, more false once the form
// holds no further session.
func nextSentSession(parts *multipart.Reader) (sentSession, bool, int, string) {
	sent, status, reason := readSentSession(parts)
	if errors.Is(sent.end, io.EOF) {
		return sentSession{}, false, 0, ""
	}
	return sent, true, status, reason
}

// holdSent redacts, holds and projects one session read from the form.
func holdSent(ctx context.Context, data objectstore.Store, owner string, sent sentSession) (int, string) {
	redactor, err := sessionRedactor()
	if err != nil {
		return http.StatusInternalServerError, "the redactor would not build"
	}
	held, err := intakeapp.RedactSession(ctx, redactor, sent.raw, &sent.capture)
	if err != nil {
		return http.StatusUnprocessableEntity, err.Error()
	}
	turns, title, err := sessionTurns(sent.capture, held)
	if err != nil {
		return http.StatusUnprocessableEntity, "the session's turns would not read: " + err.Error()
	}
	if sent.title != "" {
		title = sent.title
	}
	note := publish.RenderSession(sessionNote(owner, title, sent.capture, turns, sent.running))
	stored, status, reason := putSession(ctx, data, owner, title, sent.capture, held)
	if status == http.StatusConflict && !sent.running {
		// The same bytes, ended since they were sent running: the note says so now.
		if err := endedNote(ctx, data, stored, note); err != nil {
			return http.StatusInternalServerError, err.Error()
		}
	}
	if status != 0 {
		return status, reason
	}
	key, err := artifact.ProjectionKey(stored.Intake.Artifact.ContentHash)
	if err != nil {
		return http.StatusInternalServerError, err.Error()
	}
	if err := data.Create(ctx, key, strings.NewReader(note)); err != nil && !errors.Is(err, objectstore.ErrExists) {
		return http.StatusInternalServerError, key + " was not written"
	}
	noteStored(ctx, stored)
	if _, err := dropSupersededSessions(ctx, data, stored.Key); err != nil {
		slog.ErrorContext(ctx, "corpus surface: a superseded session capture is still held; the next hosted pass removes it", "err", err)
	}
	return http.StatusCreated, ""
}

// endedNote rewrites the note of the capture stored holds where it differs
// from note, and redraws its listing row: a note is a projection, so
// replacing it destroys nothing.
func endedNote(ctx context.Context, data objectstore.Store, stored artifactstore.Result, note string) error {
	key, err := artifact.ProjectionKey(stored.Intake.Artifact.ContentHash)
	if err != nil {
		return err
	}
	held, err := data.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil
	}
	if err != nil || string(held.Data) == note {
		return err
	}
	if err := data.Replace(ctx, key, []byte(note), held.Generation); err != nil {
		return fmt.Errorf("%s was not rewritten: %w", key, err)
	}
	noteArrival(ctx, stored.Key)
	return nil
}

// readSentSession decodes the form's three parts, inflating the bytes within
// sessionUploadLimit.
func readSentSession(parts *multipart.Reader) (sentSession, int, string) {
	described, err := heldPart(parts, "sidecar")
	if errors.Is(err, io.EOF) {
		return sentSession{end: err}, http.StatusBadRequest, err.Error()
	}
	if err != nil {
		return sentSession{}, http.StatusBadRequest, err.Error()
	}
	title, err := heldPart(parts, "title")
	if err != nil {
		return sentSession{}, http.StatusBadRequest, err.Error()
	}
	// running is optional, and a desk from before it sends none.
	part, err := parts.NextPart()
	if err != nil {
		return sentSession{}, http.StatusBadRequest, "the upload has no data: " + err.Error()
	}
	running := part.FormName() == "running"
	if running {
		if part, err = formPart(parts, "data"); err != nil {
			return sentSession{}, http.StatusBadRequest, err.Error()
		}
	} else if part.FormName() != "data" {
		return sentSession{}, http.StatusBadRequest, fmt.Sprintf("the upload has %q where its data was due", part.FormName())
	}
	inflated, err := gzip.NewReader(part)
	if err != nil {
		return sentSession{}, http.StatusBadRequest, "the session is not gzipped: " + err.Error()
	}
	raw, err := io.ReadAll(io.LimitReader(inflated, sessionUploadLimit+1))
	switch {
	case err != nil:
		return sentSession{}, http.StatusBadRequest, "the session was not read: " + err.Error()
	case len(raw) > sessionUploadLimit:
		return sentSession{}, http.StatusRequestEntityTooLarge, fmt.Sprintf("the session is over %d bytes", sessionUploadLimit)
	}
	capture, err := sentCapture(described)
	if err != nil {
		return sentSession{}, http.StatusBadRequest, "the sidecar does not describe a session: " + err.Error()
	}
	return sentSession{capture: capture, title: strings.TrimSpace(string(title)), raw: raw, running: running}, 0, ""
}

// sentCapture decodes a sidecar sent without the contentHash and redaction
// the schema requires, which RedactSession states next: until then they are
// placeholders that never leave this handler.
func sentCapture(described []byte) (intakedomain.SessionCapture, error) {
	var doc map[string]any
	if err := json.Unmarshal(described, &doc); err != nil {
		return intakedomain.SessionCapture{}, err
	}
	capture, _ := doc["capture"].(map[string]any)
	local, ok := capture["localFile"].(map[string]any)
	if !ok {
		return intakedomain.SessionCapture{}, errors.New("it names no session file")
	}
	local["contentHash"] = "sha256:" + strings.Repeat("0", 64)
	local["redaction"] = map[string]any{"redactor": "pending", "version": "0", "ruleSet": "pending", "findings": map[string]any{}}
	described, err := json.Marshal(doc)
	if err != nil {
		return intakedomain.SessionCapture{}, err
	}
	var sidecar agentsessionsidecar.AgentSessionSidecar
	if err := json.Unmarshal(described, &sidecar); err != nil {
		return intakedomain.SessionCapture{}, err
	}
	sent, err := intakecontract.FromAgentSessionSidecar(sidecar)
	if err == nil && sent.SessionID == "" {
		err = errors.New("it names no session")
	}
	return sent, err
}

// sessionTurns reads the redacted bytes' turns, and the title they carry
// (Claude Code's; Codex's is the desk's to send).
func sessionTurns(capture intakedomain.SessionCapture, held []byte) ([]agentlog.Turn, string, error) {
	locator := sessionLocator(capture)
	if capture.Harness == agentlog.HarnessCodex {
		s, err := codexrollout.Parse(codexrollout.Found{Path: locator}, held)
		return s.Turns, s.Title, err
	}
	s, err := claudesession.Parse(claudesession.Found{Path: locator}, held)
	return s.Turns, s.Title, err
}

// sessionLocator is a session's source locator: its harness and id, the same
// on every machine and every path it was found at, so a resumed session is a
// new capture of the one locator.
func sessionLocator(capture intakedomain.SessionCapture) string {
	return string(capture.Harness) + "/" + capture.SessionID
}

// putSession holds the redacted bytes and their sidecar. Bytes already held
// for the locator are a conflict, answering what holds them; others
// supersede what was held.
func putSession(ctx context.Context, data objectstore.Store, owner, title string, capture intakedomain.SessionCapture, held []byte) (artifactstore.Result, int, string) {
	store := artifactstore.New(data, blocklistPepper())
	run, err := idgen.New()
	if err != nil {
		return artifactstore.Result{}, http.StatusInternalServerError, err.Error()
	}
	intakeID, err := intakeidgen.New().NewIntakeID()
	if err != nil {
		return artifactstore.Result{}, http.StatusInternalServerError, err.Error()
	}
	req := artifactstore.Request{
		IntakeID:     intakeID,
		RunID:        intakedomain.RunRef(run),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindSessions, Locator: sessionLocator(capture)},
		ArtifactKind: string(capture.Harness),
		MediaType:    sessionMediaType,
		CapturedAt:   time.Now().UTC(),
		Association: intakedomain.Association{
			OccurredAt:          capture.Capture.StartedAt,
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               title,
			Participants:        []intakedomain.Participant{{Handle: owner, Role: "sender"}},
		},
		OnChanged: artifactstore.OnChangedCapture,
	}
	switch earlier, ok, err := store.HeldLatest(ctx, req); {
	case err != nil:
		return artifactstore.Result{}, http.StatusInternalServerError, "custody would not say what it holds: " + err.Error()
	case ok && earlier.Intake.Artifact.ContentHash == capture.Capture.Local.ContentHash:
		return earlier, http.StatusConflict, "hosted custody already holds " + earlier.Key
	case ok:
		previous := earlier.Intake.Artifact.ContentHash
		capture.Capture.Local.Supersedes = &previous
	}
	described, err := json.MarshalIndent(intakecontract.ToAgentSessionSidecar(capture), "", "  ")
	if err != nil {
		return artifactstore.Result{}, http.StatusInternalServerError, err.Error()
	}
	req.Body, req.AgentSession = bytes.NewReader(held), append(described, '\n')
	stored, err := store.Put(ctx, req)
	if err != nil {
		return artifactstore.Result{}, http.StatusInternalServerError, "the session was not held: " + err.Error()
	}
	return stored, 0, ""
}

// sessionNote is the note a held session is read as in the corpus. A
// running session's has no end: the sidecar's is its last line so far.
func sessionNote(owner, title string, capture intakedomain.SessionCapture, turns []agentlog.Turn, running bool) publish.Session {
	session := publish.Session{
		Identity:  capture.Identity,
		Title:     title,
		StartedAt: capture.Capture.StartedAt,
		EndedAt:   capture.Capture.EndedAt,
		Owner:     owner,
		Turns:     turns,
	}
	if running {
		session.EndedAt = time.Time{}
	}
	if local := capture.Capture.Local; local != nil {
		if local.Cwd != "" {
			session.Repository, session.Cwd = path.Base(local.Cwd), local.Cwd
		}
		if local.Git != nil && local.Git.Branch != nil {
			session.Branch = *local.Git.Branch
		}
		if local.Git != nil && local.Git.Origin != nil {
			session.Remote = *local.Git.Origin
		}
	}
	return session
}

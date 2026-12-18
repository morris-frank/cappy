package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// heldCapture is one capture as Holdings lists it and as the access rule
// reads it, which is what the corpus index keeps of it.
type heldCapture struct {
	corpusapp.HeldCapture
	Participants []intakedomain.Participant `json:"participants,omitempty"`
}

// heldDocument is one stored meeting document and the roster that grants it.
type heldDocument struct {
	corpusapp.HeldDocument
	Participants []meetingdomain.Participant `json:"participants,omitempty"`
}

func heldOf(key string, capture intakedomain.Intake) heldCapture {
	return heldCapture{
		HeldCapture: corpusapp.HeldCapture{
			Key:         key,
			Source:      string(capture.Source.Kind),
			Kind:        capture.Artifact.Kind,
			CapturedAt:  capture.CapturedAt,
			ContentHash: capture.Artifact.ContentHash,
		},
		Participants: capture.Association.Participants,
	}
}

// mayReadHeld is the access rule over one capture, the corpus's own, read
// over what heldOf kept: a public source is everybody's, and anything else is
// the verified reader's only where its roster carries their address. The
// domain values are rebuilt from the fields their MayRead reads.
func (p teamCorpus) mayReadHeld(ctx context.Context, capture heldCapture) bool {
	reader, known := corpusapp.ReaderFrom(ctx)
	kind := intakedomain.SourceKind(capture.Source)
	if known && p.sharedReader(reader) {
		return slices.Contains(sharedReaderKinds, kind)
	}
	if slices.Contains(p.sources, kind) || known && p.readsAll(reader) {
		return true
	}
	return known && intakedomain.Intake{Association: intakedomain.Association{Participants: capture.Participants}}.MayRead(reader, p.slack)
}

// Holdings is capture-list: every capture the context may read, and every
// meeting document whose roster carries the reader. A document is listed with
// every part it cites, readable or not, so a copier can leave out the one it
// could hold only in part; the parts are content hashes and name nothing.
func (p teamCorpus) Holdings(ctx context.Context) (corpusapp.Holdings, error) {
	held, err := p.holdings(ctx, nil)
	if err != nil {
		return corpusapp.Holdings{}, err
	}
	if err := p.withNotes(ctx, held.Captures); err != nil {
		return corpusapp.Holdings{}, err
	}
	return held, nil
}

// Kept is Holdings' captures whose content hash is among hashes, without
// their notes: a shown meeting's inputs, looked up in the index rather than
// by listing custody, which Holdings' notes cost a listing of extractions/.
func (p teamCorpus) Kept(ctx context.Context, hashes []string) ([]corpusapp.HeldCapture, error) {
	held, err := p.holdings(ctx, func(c heldCapture) bool { return slices.Contains(hashes, c.ContentHash) })
	return held.Captures, err
}

// holdings is Holdings without its notes, over the captures want keeps (nil,
// every one).
func (p teamCorpus) holdings(ctx context.Context, want func(heldCapture) bool) (corpusapp.Holdings, error) {
	_, known := corpusapp.ReaderFrom(ctx)
	var (
		captures  []heldCapture
		documents []heldDocument
	)
	indexed, err := p.indexed(ctx)
	switch {
	case err != nil:
		return corpusapp.Holdings{}, err
	case indexed != nil:
		captures, documents = indexed.Captures, indexed.Documents
	default:
		data, err := dataStore()
		if err != nil {
			return corpusapp.Holdings{}, err
		}
		// A meeting is never public.
		if captures, documents, err = heldCustody(ctx, data, known); err != nil {
			return corpusapp.Holdings{}, err
		}
	}

	var held corpusapp.Holdings
	for _, capture := range captures {
		if (want == nil || want(capture)) && p.mayReadHeld(ctx, capture) {
			held.Captures = append(held.Captures, capture.HeldCapture)
		}
	}
	if !known {
		return held, nil
	}
	hidden, err := p.hidden(ctx)
	if err != nil {
		return corpusapp.Holdings{}, err
	}
	hiddenParts := map[string]bool{}
	for _, document := range documents {
		switch {
		case hidden[document.Hash]:
			for _, part := range document.Parts {
				hiddenParts[part] = true
			}
		case p.mayReadMeeting(ctx, document.Participants):
			held.Documents = append(held.Documents, document.HeldDocument)
		}
	}
	held.Captures = slices.DeleteFunc(held.Captures, func(c corpusapp.HeldCapture) bool { return hiddenParts[c.ContentHash] })
	return held, nil
}

// withNotes names each capture's projection note and its digest where custody
// holds one, from one listing of extractions/ rather than a read per capture,
// and never the converter's raw markdown beside it.
func (p teamCorpus) withNotes(ctx context.Context, captures []corpusapp.HeldCapture) error {
	if len(captures) == 0 {
		return nil
	}
	data, err := dataStore()
	if err != nil {
		return err
	}
	held, err := data.Digests(ctx, projectionNotes)
	if err != nil {
		return err
	}
	withNotesIn(captures, held)
	return nil
}

// withNotesIn is withNotes from a listing of extractions/ already held.
func withNotesIn(captures []corpusapp.HeldCapture, held map[string]objectstore.Digest) {
	for i, capture := range captures {
		key, err := artifact.ProjectionKey(capture.ContentHash)
		if digest, ok := held[key]; err == nil && ok {
			captures[i].Note, captures[i].NoteDigest = key, string(digest)
		}
	}
}

// heldCustody is every capture held and, with documents, every stored meeting
// document, as the access rule reads them, in the store's order.
func heldCustody(ctx context.Context, data objectstore.Reader, documents bool) ([]heldCapture, []heldDocument, error) {
	var keys []string
	captures := artifactstore.NewReader(data)
	for _, source := range intakedomain.SourceKinds() {
		listed, err := captures.List(ctx, source)
		if err != nil {
			return nil, nil, err
		}
		keys = append(keys, listed...)
	}
	kept, err := readEach(ctx, "capture", len(keys), func(i int) (heldCapture, error) {
		capture, err := captures.Capture(ctx, keys[i])
		if err != nil {
			return heldCapture{}, err
		}
		return heldOf(keys[i], capture), nil
	})
	if err != nil {
		return nil, nil, err
	}
	if !documents {
		return kept, nil, nil
	}

	stored := docstore.NewReader(data)
	hashes, err := stored.List(ctx)
	if err != nil {
		return nil, nil, err
	}
	keptDocs, err := readEach(ctx, "document", len(hashes), func(i int) (heldDocument, error) {
		document, err := stored.Read(ctx, hashes[i])
		if err != nil {
			return heldDocument{}, err
		}
		decoded, err := meetingcontract.Decode(hashes[i], document)
		if err != nil {
			return heldDocument{}, err
		}
		parts := make([]string, 0, len(decoded.Meeting.Parts))
		for _, part := range decoded.Meeting.Parts {
			parts = append(parts, part.ContentHash)
		}
		return heldDocument{HeldDocument: corpusapp.HeldDocument{Hash: hashes[i], Parts: parts}, Participants: decoded.Meeting.Participants}, nil
	})
	if err != nil {
		return nil, nil, err
	}
	return kept, keptDocs, nil
}

// readEach reads n of what in parallel and keeps, in order, those read reads,
// warning of each it does not rather than failing the rest.
func readEach[T any](ctx context.Context, what string, n int, read func(i int) (T, error)) ([]T, error) {
	items := make([]T, n)
	errs := make([]error, n)
	inParallel(n, func(i int) { items[i], errs[i] = read(i) })
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var kept []T
	for i, err := range errs {
		if err != nil {
			slog.WarnContext(ctx, "corpus surface: an unreadable "+what+" was left out", "err", err)
			continue
		}
		kept = append(kept, items[i])
	}
	return kept, nil
}

// Object is capture-read, deciding afresh rather than trusting a listing: a
// document by its hash where the reader attended it, a capture's bytes or
// either sidecar where readableCapture lets them read it, and a projection
// note where readableNote does.
func (p teamCorpus) Object(ctx context.Context, key string) ([]byte, bool, error) {
	data, err := dataStore()
	if err != nil {
		return nil, false, err
	}
	if strings.HasPrefix(key, "sha256:") {
		document, err := docstore.NewReader(data).Read(ctx, key)
		if err != nil {
			return nil, false, nil
		}
		stored, err := meetingcontract.Decode(key, document)
		if err != nil || !p.mayReadMeeting(ctx, stored.Meeting.Participants) {
			return nil, false, nil
		}
		if hidden, err := p.hidden(ctx); err != nil || hidden[key] {
			return nil, false, err
		}
		return document, true, nil
	}

	if strings.HasPrefix(key, "extractions/") {
		if ok, err := p.readableNote(ctx, data, key); err != nil || !ok {
			return nil, false, err
		}
	} else if _, _, ok := p.readableCapture(ctx, data, key); !ok {
		return nil, false, nil
	}
	object, err := data.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	return object.Data, true, nil
}

// Media is Object's rule over a capture's bytes or a sidecar, streamed: a
// document by its hash is Object's alone, being kilobytes.
func (p teamCorpus) Media(ctx context.Context, key string) (corpusapp.Media, bool, error) {
	data, err := dataStore()
	if err != nil {
		return corpusapp.Media{}, false, err
	}
	capture, intake, ok := p.readableCapture(ctx, data, key)
	if !ok {
		return corpusapp.Media{}, false, nil
	}
	blob, err := data.(objectstore.Opener).Open(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return corpusapp.Media{}, false, nil
	}
	if err != nil {
		return corpusapp.Media{}, false, err
	}
	media := corpusapp.Media{Blob: blob}
	if key == capture {
		media.MediaType = intake.Artifact.MediaType
	}
	return media, true, nil
}

// readableCapture is the capture key names — its bytes or either sidecar —
// and its key, where mayReadHeld lets the context read it. A key that is not
// a cleanIntakeKey is nothing.
func (p teamCorpus) readableCapture(ctx context.Context, data objectstore.Reader, key string) (string, intakedomain.Intake, bool) {
	if !cleanIntakeKey(key) {
		return "", intakedomain.Intake{}, false
	}
	capture := strings.TrimSuffix(strings.TrimSuffix(key, artifactstore.SidecarKey("")), artifactstore.AgentSessionKey(""))
	intake, err := artifactstore.NewReader(data).Capture(ctx, capture)
	if err != nil || !p.mayReadHeld(ctx, heldOf(capture, intake)) {
		return "", intakedomain.Intake{}, false
	}
	return capture, intake, true
}

// readableNote is whether key is the projection note of a capture mayReadHeld
// lets the context read: Holdings' captures, matched by content hash, so a
// note is answered exactly where the listing names it and the bytes it was
// derived from would be.
func (p teamCorpus) readableNote(ctx context.Context, data objectstore.Reader, key string) (bool, error) {
	var captures []heldCapture
	indexed, err := p.indexed(ctx)
	switch {
	case err != nil:
		return false, err
	case indexed != nil:
		captures = indexed.Captures
	default:
		if captures, _, err = heldCustody(ctx, data, false); err != nil {
			return false, err
		}
	}
	for _, capture := range captures {
		if projection, err := artifact.ProjectionKey(capture.ContentHash); err == nil && projection == key && p.mayReadHeld(ctx, capture) {
			return true, nil
		}
	}
	return false, nil
}

// cleanIntakeKey is whether key is under intake/ and already its own clean path.
func cleanIntakeKey(key string) bool {
	return strings.HasPrefix(key, "intake/") && path.Clean(key) == key
}

// uploadPath is the one create-only workstation-to-hosted write: serve
// --operator's upload moving a meeting this workstation holds, and its
// captures, into hosted custody. POST and outside corpusapp.Prefix, because
// the versioned contract only reads; not a catalogue row, because it is the
// hosted half of a key, as cappy launch's n is a key and not a binding.
// Mounted only behind IAP: an upload is somebody's, and loopback knows nobody.
const uploadPath = "/upload"

// uploadHeldLimit bounds what the route holds whole to check it: a sidecar,
// and a document, which is decoded. A capture's bytes are never held whole:
// they stream into custody, hashed on the way, so a recording has no cap.
const uploadHeldLimit = 64 << 20

// uploadPart is how much of a capture's bytes one request carries. Cloud Run
// refuses a body over 32 MiB over HTTP/1, which mario-corpus serves (#774),
// so a recording arrives in parts, each staged under uploadStagingPrefix and
// created as one object only with the last. serve now also speaks h2c, which
// lifts the limit once the service's port is named h2c; parts keep working
// either way.
const uploadPart = 16 << 20

// uploadStagingPrefix holds an upload's parts until its last arrives, outside
// intake/ so no reader of custody sees one. An abandoned upload's parts stay
// until the same reader starts that key again, which clears them first.
const uploadStagingPrefix = "upload/"

// uploadRequest is one object to create, and for a capture the sidecar that
// says what it is: a document by its hash, or a capture by its intake key.
// On the wire the key is the query's, and the body multipart: the sidecar,
// where there is one, then the bytes, so a capture is judged before its
// bytes are read. Body is read once, as it is sent.
type uploadRequest struct {
	Key     string
	Sidecar []byte
	Body    io.Reader
	// Offset is where in the capture's bytes Body starts, and More that a
	// part follows it: zero, a whole object in one request.
	Offset int64
	More   bool
}

// newUpload is req as uploadPath reads it, its body streamed from req.Body
// as the request is sent rather than encoded first.
func newUpload(ctx context.Context, base string, req uploadRequest) (*http.Request, error) {
	query := url.Values{"key": {req.Key}}
	if req.Offset > 0 || req.More {
		query.Set("offset", strconv.FormatInt(req.Offset, 10))
		query.Set("more", strconv.FormatBool(req.More))
	}
	body, sent := io.Pipe()
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, base+uploadPath+"?"+query.Encode(), body)
	if err != nil {
		return nil, err
	}
	parts := multipart.NewWriter(sent)
	post.Header.Set("Content-Type", parts.FormDataContentType())
	go func() {
		sent.CloseWithError(func() error {
			if req.Sidecar != nil {
				if err := parts.WriteField("sidecar", string(req.Sidecar)); err != nil {
					return err
				}
			}
			data, err := parts.CreateFormField("data")
			if err != nil {
				return err
			}
			if _, err := io.Copy(data, req.Body); err != nil {
				return err
			}
			return parts.Close()
		}())
	}()
	return post, nil
}

// upload answers uploadPath: 201 where it created the object, 409 where
// hosted custody already holds the key and nothing was overwritten, 403 for an
// agent session or something the verified uploader may not read, 400 for
// anything malformed — each with its reason in words.
func (p teamCorpus) upload(w http.ResponseWriter, r *http.Request) {
	reader, known := corpusapp.ReaderFrom(r.Context())
	if !known {
		http.Error(w, "nobody verified is uploading", http.StatusUnauthorized)
		return
	}
	// A recording takes longer than readTimeout to arrive, so this route, and
	// nothing else served, lifts the deadline for its own body.
	_ = http.NewResponseController(w).SetReadDeadline(time.Time{})
	parts, err := r.MultipartReader()
	if err != nil {
		http.Error(w, "the upload is not one object: "+err.Error(), http.StatusBadRequest)
		return
	}
	data, err := dataStore()
	if err != nil {
		http.Error(w, "hosted custody is unavailable", http.StatusServiceUnavailable)
		return
	}
	query := r.URL.Query()
	span, err := uploadSpanOf(query)
	var status int
	var reason string
	switch key := query.Get("key"); {
	case err != nil:
		status, reason = http.StatusBadRequest, err.Error()
	case strings.HasPrefix(key, "sha256:") && span != (uploadSpan{}):
		status, reason = http.StatusBadRequest, "a document is uploaded whole, not in parts"
	case strings.HasPrefix(key, "sha256:"):
		status, reason = uploadDocument(r.Context(), data, reader, p.slack, key, parts)
	default:
		status, reason = uploadCapture(r.Context(), data, reader, p.slack, key, span, parts)
	}
	slog.InfoContext(r.Context(), "corpus surface: upload", "status", status)
	if status != http.StatusCreated {
		http.Error(w, reason, status)
		return
	}
	w.WriteHeader(status)
}

// uploadSpan is which part of a capture's bytes one request carries.
type uploadSpan struct {
	offset int64
	more   bool
}

func uploadSpanOf(query url.Values) (uploadSpan, error) {
	var span uploadSpan
	var err error
	if at := query.Get("offset"); at != "" {
		if span.offset, err = strconv.ParseInt(at, 10, 64); err != nil || span.offset < 0 {
			return uploadSpan{}, fmt.Errorf("the upload's offset %q is not a byte count", at)
		}
	}
	if more := query.Get("more"); more != "" {
		if span.more, err = strconv.ParseBool(more); err != nil {
			return uploadSpan{}, fmt.Errorf("the upload's more %q is not a yes or no", more)
		}
	}
	return span, nil
}

// formPart is the upload's next part, which has to be named name.
func formPart(parts *multipart.Reader, name string) (*multipart.Part, error) {
	part, err := parts.NextPart()
	if err != nil {
		return nil, fmt.Errorf("the upload has no %s: %w", name, err)
	}
	if part.FormName() != name {
		return nil, fmt.Errorf("the upload has %q where its %s was due", part.FormName(), name)
	}
	return part, nil
}

// heldPart is the upload's next part read whole, within uploadHeldLimit.
func heldPart(parts *multipart.Reader, name string) ([]byte, error) {
	part, err := formPart(parts, name)
	if err != nil {
		return nil, err
	}
	held, err := io.ReadAll(io.LimitReader(part, uploadHeldLimit+1))
	switch {
	case err != nil:
		return nil, fmt.Errorf("the upload's %s was not read: %w", name, err)
	case len(held) > uploadHeldLimit:
		return nil, fmt.Errorf("the upload's %s is over %d bytes", name, uploadHeldLimit)
	}
	return held, nil
}

// uploadDocument creates a meeting document the uploader attended.
func uploadDocument(ctx context.Context, data objectstore.Store, reader string, slack slackid.Directory, key string, parts *multipart.Reader) (int, string) {
	document, err := heldPart(parts, "data")
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}
	if contenthash.String(string(document)) != key {
		return http.StatusBadRequest, "the document's bytes do not hash to " + key
	}
	stored, err := meetingcontract.Decode(key, document)
	if err != nil {
		return http.StatusBadRequest, "the document is not a meeting: " + err.Error()
	}
	if !stored.Meeting.MayRead(reader, slack) {
		return http.StatusForbidden, "you are not on this meeting's roster, so it is not yours to upload"
	}
	written, err := docstore.New(data).Put(ctx, document)
	switch {
	case err != nil:
		return http.StatusInternalServerError, "the document was not written"
	case !written.Created:
		return alreadyHeld(key)
	}
	projectOrLog(ctx, data, []meetingdomain.StoredMeeting{stored}, nil, 0, "document upload")
	return http.StatusCreated, ""
}

// alreadyHeld is upload's answer where hosted custody already holds key.
func alreadyHeld(key string) (int, string) {
	return http.StatusConflict, "hosted custody already holds " + key + "; nothing was overwritten"
}

// errUploadGap is a capture's staged parts not adding up to the bytes before
// its last: a part lost, or a stale one from another attempt.
var errUploadGap = errors.New("the upload's parts do not join up; send it again from the start")

// stagedParts reads an upload's staged parts in order, ending in errUploadGap
// where one does not start where the last ended or they stop short of want.
// Each is held whole as it is read, which uploadPart bounds.
type stagedParts struct {
	ctx  context.Context
	data objectstore.Reader
	keys []string
	at   int64
	want int64
	part bytes.Reader
}

func (s *stagedParts) Read(p []byte) (int, error) {
	for s.part.Len() == 0 {
		if len(s.keys) == 0 {
			if s.at != s.want {
				return 0, errUploadGap
			}
			return 0, io.EOF
		}
		if at, err := strconv.ParseInt(path.Base(s.keys[0]), 10, 64); err != nil || at != s.at {
			return 0, errUploadGap
		}
		object, err := s.data.Get(s.ctx, s.keys[0])
		if err != nil {
			return 0, err
		}
		s.part.Reset(object.Data)
		s.at += int64(len(object.Data))
		s.keys = s.keys[1:]
	}
	return s.part.Read(p)
}

// clearStaged removes every part staged under prefix.
func clearStaged(ctx context.Context, data objectstore.Store, prefix string) error {
	remover, ok := data.(objectstore.Remover)
	if !ok {
		return errors.New("hosted custody cannot remove an upload's parts")
	}
	staged, err := data.List(ctx, prefix)
	if err != nil {
		return err
	}
	for _, key := range staged {
		if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return err
		}
	}
	return nil
}

// errUploadHash is a capture's bytes hashing to other than its sidecar says,
// found only once they have all streamed past.
var errUploadHash = errors.New("the bytes do not hash to what the sidecar says")

// hashedBody is a capture's bytes on their way into custody, ending in
// errUploadHash rather than io.EOF where they hash to anything but want: a
// Create whose body fails leaves the key as it found it, so a mismatch writes
// nothing, as the check made before the bytes were streamed did.
type hashedBody struct {
	body io.Reader
	hash *contenthash.Hasher
	want string
	end  error
}

func (h *hashedBody) Read(p []byte) (int, error) {
	if h.end != nil {
		return 0, h.end
	}
	n, err := h.body.Read(p)
	_, _ = h.hash.Write(p[:n])
	if errors.Is(err, io.EOF) {
		if h.hash.Sum() != h.want {
			err = errUploadHash
		}
		h.end = err
	}
	return n, err
}

// uploadCapture creates a capture's bytes, then the sidecar that marks it
// complete, as copyCapture does the other way. An agent session is refused
// whatever its roster: it arrives raw at sessionUploadPath, which redacts it. Every part
// carries the sidecar and is judged by it before it is staged, and only the
// last creates anything a reader sees. Each step answers a status of 0 to
// let the upload go on.
func uploadCapture(ctx context.Context, data objectstore.Store, reader string, slack slackid.Directory, key string, span uploadSpan, parts *multipart.Reader) (int, string) {
	capture, sidecar, status, reason := describedCapture(ctx, key, parts)
	if status != 0 {
		return status, reason
	}
	if status, reason := mayUpload(key, capture, reader, slack); status != 0 {
		return status, reason
	}
	part, err := formPart(parts, "data")
	if err != nil {
		return http.StatusBadRequest, err.Error()
	}
	staging := uploadStagingPrefix + strings.TrimPrefix(contenthash.String(reader+"\n"+key), "sha256:") + "/"
	if span.offset == 0 {
		if status, reason := startUpload(ctx, data, key, staging); status != 0 {
			return status, reason
		}
	}
	if span.more {
		return stagePart(ctx, data, staging, span.offset, part)
	}
	return assembleCapture(ctx, data, key, capture, sidecar, staging, span.offset, part)
}

// describedCapture reads the sidecar every part carries and decodes the
// capture it describes, once key is a capture's key at all.
func describedCapture(ctx context.Context, key string, parts *multipart.Reader) (intakedomain.Intake, []byte, int, string) {
	if !cleanIntakeKey(key) || strings.HasSuffix(key, artifactstore.SidecarKey("")) || strings.HasSuffix(key, artifactstore.AgentSessionKey("")) {
		return intakedomain.Intake{}, nil, http.StatusBadRequest, key + " is not a capture's key"
	}
	sidecar, err := heldPart(parts, "sidecar")
	if err != nil {
		return intakedomain.Intake{}, nil, http.StatusBadRequest, err.Error()
	}
	capture, err := artifactstore.NewReader(oneSidecar{key, sidecar}).Capture(ctx, key)
	if err != nil {
		return intakedomain.Intake{}, nil, http.StatusBadRequest, "the sidecar does not describe a capture: " + err.Error()
	}
	return capture, sidecar, 0, ""
}

// mayUpload refuses an agent session (sessionUploadPath's), a capture held anywhere but under its
// own kind, and a reader not on the capture's roster.
func mayUpload(key string, capture intakedomain.Intake, reader string, slack slackid.Directory) (int, string) {
	switch kind := capture.Source.Kind; {
	case kind == intakedomain.SourceKindSessions:
		return http.StatusForbidden, "an agent session is sent raw to " + sessionUploadPath + ", which redacts it"
	case !strings.HasPrefix(key, "intake/"+string(kind)+"/"):
		return http.StatusBadRequest, key + " is not where a " + string(kind) + " capture is held"
	case !capture.MayRead(reader, slack):
		return http.StatusForbidden, "you are not on this capture's roster, so it is not yours to upload"
	}
	return 0, ""
}

// startUpload is an upload's first part: a capture already held is a
// conflict, and an earlier attempt's staged parts are cleared.
func startUpload(ctx context.Context, data objectstore.Store, key, staging string) (int, string) {
	if held, err := data.List(ctx, key); err == nil && slices.Contains(held, key) {
		return alreadyHeld(key)
	}
	if err := clearStaged(ctx, data, staging); err != nil {
		return http.StatusInternalServerError, "an earlier attempt's parts were not cleared"
	}
	return 0, ""
}

// stagePart holds a part that is not the last, keyed by its offset so the
// last part reads them back in order.
func stagePart(ctx context.Context, data objectstore.Store, staging string, offset int64, part io.Reader) (int, string) {
	if err := data.Create(ctx, staging+fmt.Sprintf("%020d", offset), part); err != nil {
		return http.StatusInternalServerError, "the part at " + strconv.FormatInt(offset, 10) + " was not staged"
	}
	return http.StatusCreated, ""
}

// assembleCapture joins the staged parts to the last, writes the capture's
// bytes checked against its sidecar, then the sidecar, and clears the
// staged parts whatever the outcome.
func assembleCapture(ctx context.Context, data objectstore.Store, key string, capture intakedomain.Intake, sidecar []byte, staging string, offset int64, part io.Reader) (int, string) {
	staged, err := data.List(ctx, staging)
	if err != nil {
		return http.StatusInternalServerError, "the upload's parts were not read"
	}
	defer func() { _ = clearStaged(context.WithoutCancel(ctx), data, staging) }()
	body := io.MultiReader(&stagedParts{ctx: ctx, data: data, keys: staged, want: offset}, part)
	for _, object := range []struct {
		key  string
		body io.Reader
	}{
		{key, &hashedBody{body: body, hash: contenthash.NewHasher(), want: capture.Artifact.ContentHash}},
		{artifactstore.SidecarKey(key), bytes.NewReader(sidecar)},
	} {
		switch err := data.Create(ctx, object.key, object.body); {
		case errors.Is(err, objectstore.ErrExists):
			return alreadyHeld(object.key)
		case errors.Is(err, errUploadHash), errors.Is(err, errUploadGap):
			return http.StatusBadRequest, err.Error()
		case err != nil:
			return http.StatusInternalServerError, object.key + " was not written"
		}
	}
	return http.StatusCreated, ""
}

// oneSidecar is an upload's sidecar as the one object artifactstore's
// Reader reads, so the capture is decoded as custody decodes every other.
type oneSidecar struct {
	key     string
	sidecar []byte
}

func (o oneSidecar) Get(_ context.Context, key string) (objectstore.Object, error) {
	if key != artifactstore.SidecarKey(o.key) || o.sidecar == nil {
		return objectstore.Object{}, objectstore.ErrNotFound
	}
	return objectstore.Object{Data: o.sidecar}, nil
}

func (oneSidecar) List(context.Context, string) ([]string, error) { return nil, nil }

func (oneSidecar) Location(key string) string { return key }

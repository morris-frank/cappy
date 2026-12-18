package app

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"strings"
)

// Transcripts is the page's one write: a transcript read against a meeting
// the context's reader attended, or one custody does not hold yet, proposed,
// and filed once they confirm it. It
// reads the reader from the context, as Corpus does, and decides access
// itself; the page only draws what it answers.
type Transcripts interface {
	// Propose reads body against the meeting whose document hash is meeting,
	// or none where meeting is empty, and proposes, taking no custody; it
	// holds what it proposed for File.
	Propose(ctx context.Context, meeting, name string, body []byte) (TranscriptProposal, error)
	// File takes custody of body under confirmed.Key, or with none as a
	// meeting of its own on confirmed.Date, records beside it what
	// Propose held for this reader and these bytes and confirmed, and says
	// what it did. The proposal is never the browser's to send.
	File(ctx context.Context, name string, body []byte, confirmed TranscriptProposal) (string, error)
}

// TranscriptProposal is what the page shows about a transcript before it is
// filed: the key read from custody, what the bytes were detected as, and the
// participants, date and origin a model inferred, or why it declined to.
//
// MeetingThread and OrganizerOID are what a live filer, Granular, knows of
// the Teams call it took the words from, its chat thread and its organiser's
// object id: never proposed, only posted with a filing that has no key, and
// both or neither.
type TranscriptProposal struct {
	Key           string   `json:"key"`
	Participants  []string `json:"participants"`
	Date          string   `json:"date"`
	Origin        string   `json:"origin"`
	Detected      string   `json:"detected,omitempty"`
	Declined      string   `json:"declined,omitempty"`
	MeetingThread string   `json:"meetingThread,omitempty"`
	OrganizerOID  string   `json:"organizerOid,omitempty"`
}

// The refusals a Transcripts answers in words, each the page's status: a
// meeting the reader did not attend (403), bytes that are not a transcript it
// files (400), a transcript custody already holds (409), and who attended
// what not known for certain just now (503), never guessed at.
var (
	ErrNotAttended   = errors.New("not a meeting you attended")
	ErrNotTranscript = errors.New("not a transcript")
	ErrHeld          = errors.New("already held")
	ErrUnavailable   = errors.New("attendance unavailable")
)

// Refuse is a refusal of kind said as reason, which the page shows the
// reader; any other error is logged and never shown, for fail's reason.
func Refuse(kind error, reason string) error { return refusal{kind, reason} }

type refusal struct {
	kind   error
	reason string
}

func (r refusal) Error() string { return r.reason }
func (r refusal) Unwrap() error { return r.kind }

// WithTranscripts offers the transcript form on a meeting's page. Only serve
// behind IAP calls it: a filing is somebody's, and loopback knows nobody.
func (p *Page) WithTranscripts(transcripts Transcripts) *Page {
	p.transcripts = transcripts
	return p
}

// transcriptLimit bounds a posted form, which holds the transcript whole.
const transcriptLimit = 32 << 20

// transcriptView is the confirmation form. The bytes ride in it as a hidden
// field, and the proposal does not: Transcripts holds it, keyed by the reader
// and those bytes, so what is recorded as inferred is the model's and never
// what a browser sent back. Body is base64: a browser rewrites line endings in
// a field it posts, and custody takes the bytes exactly as they were uploaded.
//
// Refused is why a confirmed filing was refused where the reader can change
// what they typed and file again: the review drawn again over their input,
// never an emptied form.
type transcriptView struct {
	Meeting, Name, Body string
	TranscriptProposal
	Participants string
	Refused      string
}

// readTranscript is POST /transcript: the file posted against a meeting,
// answered with the proposal to confirm.
func (p *Page) readTranscript(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, transcriptLimit)
	file, header, err := r.FormFile("transcript")
	if err != nil {
		p.refuse(w, r, http.StatusBadRequest, "the form carried no transcript: "+err.Error())
		return
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(file)
	if err != nil {
		p.refuse(w, r, http.StatusBadRequest, "the transcript was not read: "+err.Error())
		return
	}
	meeting := r.FormValue("meeting")
	proposal, err := p.transcripts.Propose(r.Context(), meeting, header.Filename, body)
	if err != nil {
		p.transcriptFailed(w, r, err)
		return
	}
	review := &transcriptView{
		Meeting: meeting, Name: header.Filename, Body: base64.StdEncoding.EncodeToString(body),
		TranscriptProposal: proposal, Participants: strings.Join(proposal.Participants, ", "),
	}
	p.beside(w, r, meeting, func(view *pageView) { view.Transcript = review })
}

// fileTranscript is POST /transcript/file: what the reader confirmed, filed.
func (p *Page) fileTranscript(w http.ResponseWriter, r *http.Request) {
	r.Body = http.MaxBytesReader(w, r.Body, transcriptLimit)
	if err := r.ParseMultipartForm(transcriptLimit); err != nil {
		p.refuse(w, r, http.StatusBadRequest, "the form was not read: "+err.Error())
		return
	}
	confirmed := TranscriptProposal{
		Key:           strings.TrimSpace(r.FormValue("key")),
		Date:          strings.TrimSpace(r.FormValue("date")),
		Origin:        strings.TrimSpace(r.FormValue("origin")),
		MeetingThread: strings.TrimSpace(r.FormValue("meeting_thread")),
		OrganizerOID:  strings.TrimSpace(r.FormValue("organizer_oid")),
	}
	if (confirmed.MeetingThread == "") != (confirmed.OrganizerOID == "") {
		p.refuse(w, r, http.StatusBadRequest, "a Teams call is named by its meeting_thread and its organizer_oid together, and the form carried one")
		return
	}
	for _, name := range strings.Split(r.FormValue("participants"), ",") {
		if name = strings.TrimSpace(name); name != "" {
			confirmed.Participants = append(confirmed.Participants, name)
		}
	}
	body, err := base64.StdEncoding.DecodeString(r.FormValue("body"))
	if err != nil {
		p.refuse(w, r, http.StatusBadRequest, "the form's transcript was not read: "+err.Error())
		return
	}
	said, err := p.transcripts.File(r.Context(), r.FormValue("name"), body, confirmed)
	var refused refusal
	if errors.As(err, &refused) && !errors.Is(err, ErrNotAttended) && !errors.Is(err, ErrHeld) && !errors.Is(err, ErrUnavailable) {
		review := &transcriptView{
			Meeting: r.FormValue("meeting"), Name: r.FormValue("name"), Body: r.FormValue("body"),
			TranscriptProposal: confirmed, Participants: r.FormValue("participants"), Refused: refused.reason,
		}
		p.beside(w, r, review.Meeting, func(view *pageView) { view.Transcript, view.status = review, http.StatusBadRequest })
		return
	}
	if err != nil {
		p.transcriptFailed(w, r, err)
		return
	}
	p.done(w, r, said)
}

// transcriptFailed says a refusal in its words, under its status, and fails
// anything else.
func (p *Page) transcriptFailed(w http.ResponseWriter, r *http.Request, err error) {
	var refused refusal
	if !errors.As(err, &refused) {
		p.fail(w, r, err)
		return
	}
	status := http.StatusBadRequest
	switch {
	case errors.Is(err, ErrNotAttended):
		status = http.StatusForbidden
	case errors.Is(err, ErrHeld):
		status = http.StatusConflict
	case errors.Is(err, ErrUnavailable):
		status = http.StatusServiceUnavailable
		w.Header().Set("Retry-After", "30")
	}
	p.refuse(w, r, status, refused.reason)
}

// refuse draws a write's refusal as its receipt, reason said under status
// beside the way back to the meeting it named.
func (p *Page) refuse(w http.ResponseWriter, r *http.Request, status int, reason string) {
	back := backTo(r)
	p.beside(w, r, back, func(view *pageView) { view.Said, view.BackTo, view.status = reason, back, status })
}

// done draws a write's receipt: what its use case said it did, and nothing
// the page made up, no undo among it, beside the way back.
func (p *Page) done(w http.ResponseWriter, r *http.Request, said string) {
	back := backTo(r)
	p.beside(w, r, back, func(view *pageView) {
		view.Said, view.Done, view.BackTo, view.status = said, true, back, http.StatusCreated
	})
}

// backTo is the meeting a write's form named, a transcript's or an
// override's meeting or an upload's locator, or "" for the index.
func backTo(r *http.Request) string {
	for _, name := range []string{"meeting", "locator"} {
		if locator := strings.TrimSpace(r.FormValue(name)); locator != "" {
			return locator
		}
	}
	return ""
}

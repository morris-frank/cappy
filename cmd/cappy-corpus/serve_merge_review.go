package main

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"html/template"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/web"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// mergeReviewPath is the review of possible duplicate meetings: the pairs
// meeting/domain's ReviewPairs offers, strongest first, side by side, decided
// from the keyboard — j and k move, y merges, n keeps apart, s skips. y writes
// a link override and n a separate, each through overrideWriter, the verb's
// own use case, and y is the one confirmation; s records nothing, so a skipped
// pair is offered again on the next visit and a decided one never.
//
// Cappy never merges such a pair by itself: the operator's decision of
// 2026-10-30 against merging on resemblance — a schedule, a title, a
// transcript's words — and against extending what cappy reads of Graph to
// find the partner. Every pair here is a question for a person, and only an
// answer typed here writes anything.
//
// Its own page beside the corpus page's, not one of its sections, mounted in
// every shape so that the one with no reader is a 403 in words: under serve
// --operator it is the operator's whole corpus, behind IAP a reader is shown
// and may decide only a pair MayRead grants them both meetings of, and the
// public scope knows nobody to ask. A post from another origin is refused, as
// the corpus page's are. Not a catalogue row, for uploadPath's reason.
const mergeReviewPath = "/merge-review"

// mergeOpening is how many utterances each side's opening draws.
const mergeOpening = 3

//go:embed serve_merge_review.html
var mergeReviewFile embed.FS

var mergeReviewTemplate = web.Must(mergeReviewFile, "serve_merge_review.html")

//go:embed serve_merge_review.js
var mergeReviewScript []byte

// mergeReview answers mergeReviewPath over one data store.
type mergeReview struct {
	data   objectstore.Store
	corpus teamCorpus
	writer overrideWriter
}

func newMergeReview(data objectstore.Store, corpus teamCorpus, scope serveScope) mergeReview {
	return mergeReview{data: data, corpus: corpus, writer: overrideWriter{data: data, via: "cappy-corpus serve merge-review", hosted: scope.identified, held: corpus.heldOverrides()}}
}

func (m mergeReview) mount(mux *http.ServeMux) {
	mux.HandleFunc("GET "+mergeReviewPath, m.page)
	mux.HandleFunc("GET "+mergeReviewPath+"/page.js", serveMergeReviewScript)
	mux.Handle("POST "+mergeReviewPath+"/decide", http.NewCrossOriginProtection().Handler(http.HandlerFunc(m.decide)))
}

// pairs are every pair ReviewPairs offers over the projection and the
// overrides in force, decided by nobody yet.
func (m mergeReview) pairs(ctx context.Context) ([]meetingdomain.ReviewPair, error) {
	rows, inForce, err := m.rows(ctx)
	if err != nil {
		return nil, err
	}
	return meetingdomain.ReviewPairs(rows, inForce), nil
}

// rows are the meetings a pair can be drawn from and the overrides in
// force: under $CAPPY_CORPUS_PROJECTION=sql the projection's meetings that
// share a date, and nothing else read; Projector's otherwise.
func (m mergeReview) rows(ctx context.Context) ([]meetingdomain.IndexRow, []meetingdomain.Override, error) {
	var rows []meetingdomain.IndexRow
	var err error
	if projectionMode() == "sql" {
		rows, err = m.projectedRows(ctx)
	} else {
		rows, err = m.projectorRows(ctx)
	}
	if err != nil {
		return nil, nil, err
	}
	entries, err := m.writer.InForce(ctx)
	if err != nil {
		return nil, nil, err
	}
	inForce := make([]meetingdomain.Override, 0, len(entries))
	for _, entry := range entries {
		inForce = append(inForce, entry.Override)
	}
	return rows, inForce, nil
}

// projectedRows is ReviewRows, a projection that cannot answer for certain
// refused (meetingapp.ErrProjectionUnavailable).
func (m mergeReview) projectedRows(ctx context.Context) ([]meetingdomain.IndexRow, error) {
	projected, err := projectionIn(ctx, false)
	if projected == nil {
		return nil, fmt.Errorf("%w: %w", meetingapp.ErrProjectionUnavailable, err)
	}
	return projected.ReviewRows(ctx, documentReader{docstore.New(m.data)}, overridestore.New(m.data))
}

// projectorRows is the off and shadow fallback: Projector over every stored
// document, as before the projection.
func (m mergeReview) projectorRows(ctx context.Context) ([]meetingdomain.IndexRow, error) {
	projection, err := meetingapp.NewProjector(documentReader{docstore.New(m.data)}, overridestore.New(m.data)).Project(ctx)
	return projection.Rows, err
}

// mayDecide is the reader's: both meetings, as the attendee rule grants them.
func (m mergeReview) mayDecide(ctx context.Context, pair meetingdomain.ReviewPair) bool {
	return m.corpus.mayReadMeeting(ctx, pair.A.Meeting.Participants) && m.corpus.mayReadMeeting(ctx, pair.B.Meeting.Participants)
}

// mergeNobody is the public scope's answer: there is nobody to ask.
const mergeNobody = "The merge review asks a person: it answers serve --operator, or a reader IAP verified, and this listener knows neither."

func (m mergeReview) page(w http.ResponseWriter, r *http.Request) {
	if _, known := corpusapp.ReaderFrom(r.Context()); !known {
		m.draw(w, r, http.StatusForbidden, mergeReviewView{Said: mergeNobody})
		return
	}
	pairs, err := m.pairs(r.Context())
	if err != nil {
		m.fail(w, r, err)
		return
	}
	view := mergeReviewView{Said: mergeSaid[r.URL.Query().Get("said")]}
	for _, pair := range pairs {
		if m.mayDecide(r.Context(), pair) {
			view.Pairs = append(view.Pairs, drawPair(pair))
		}
	}
	m.draw(w, r, http.StatusOK, view)
}

// mergeSaid is what the page says after a decision, by a word the redirect
// carries: fixed words, so a link cannot make the page say anything else.
var mergeSaid = map[string]string{
	"merged": "Merged: a link override is recorded and the meetings it joins are rebuilt.",
	"kept":   "Kept apart: a separate override is recorded, so this pair is not offered again.",
}

// decide records y's link or n's separate for the pair a and b name, found
// afresh among the pairs on offer and never taken from the form beyond which
// one: the anchors are the review's.
func (m mergeReview) decide(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	_, known := corpusapp.ReaderFrom(ctx)
	if !known {
		m.draw(w, r, http.StatusForbidden, mergeReviewView{Said: mergeNobody})
		return
	}
	a, b, decision := r.PostFormValue("a"), r.PostFormValue("b"), r.PostFormValue("decision")
	if decision != "y" && decision != "n" {
		m.draw(w, r, http.StatusBadRequest, mergeReviewView{Said: "Nothing recorded: y merges and n keeps apart, and a skip records nothing."})
		return
	}
	pairs, err := m.pairs(ctx)
	if err != nil {
		m.fail(w, r, err)
		return
	}
	var pair *meetingdomain.ReviewPair
	for i := range pairs {
		if pairs[i].A.MeetingHash == a && pairs[i].B.MeetingHash == b || pairs[i].A.MeetingHash == b && pairs[i].B.MeetingHash == a {
			pair = &pairs[i]
		}
	}
	switch {
	case pair == nil:
		m.draw(w, r, http.StatusConflict, mergeReviewView{Said: "Nothing recorded: that pair is no longer up for review, decided already or reassembled since the page was drawn."})
		return
	case !m.mayDecide(ctx, *pair):
		m.draw(w, r, http.StatusForbidden, mergeReviewView{Said: "Nothing recorded: you may decide only a pair of meetings you attended both of."})
		return
	case decision == "y" && !pair.Linkable:
		m.draw(w, r, http.StatusConflict, mergeReviewView{Said: mergeUnlinkable + " n keeps them apart; s leaves them."})
		return
	}

	m.record(w, r, *pair, decision)
}

// record is the review's one write, y's link or n's separate over pair's
// anchors, for the pair the review offered and the pair a meeting's page
// named alike, then back to the review saying so.
func (m mergeReview) record(w http.ResponseWriter, r *http.Request, pair meetingdomain.ReviewPair, decision string) {
	assertion := meetingapp.Assertion{
		Kind:    meetingdomain.OverrideLink,
		Anchors: pair.Anchors[:],
	}
	said := "merged"
	if decision == "n" {
		assertion.Kind, said = meetingdomain.OverrideSeparate, "kept"
	}
	_, err := m.writer.Assert(r.Context(), assertion)
	switch {
	case errors.Is(err, meetingapp.ErrOverrideInForce), errors.Is(err, objectstore.ErrStale), errors.Is(err, objectstore.ErrExists):
		m.draw(w, r, http.StatusConflict, mergeReviewView{Said: "Nothing recorded: " + strings.TrimPrefix(err.Error(), "meeting: ")})
		return
	case err != nil:
		m.fail(w, r, err)
		return
	}
	http.Redirect(w, r, mergeReviewPath+"?said="+said, http.StatusSeeOther)
}

// mergeUnlinkable is a pair a link would not join, y refused.
const mergeUnlinkable = "Nothing recorded: assembly links only two captures dated on one day, an asserted day included, and these are not, so a link would change nothing."

// mergeReviewView is one drawing of the page.
type mergeReviewView struct {
	Tokens     template.CSS
	Favicon    template.URL
	Said       string
	Pairs      []mergePair
	DecidePath string
	ScriptPath string
	Asked      bool
}

// mergePair is one pair as the page draws it.
type mergePair struct {
	A, B     mergeSide
	Signals  []string
	Linkable bool
}

// mergeSide is one meeting of a pair: what a person compares by eye.
type mergeSide struct {
	Hash, Title, Date, Time, Sources string
	Participants                     []string
	Opening, Excerpt                 []mergeLine
}

type mergeLine struct{ Speaker, Text string }

func drawPair(pair meetingdomain.ReviewPair) mergePair {
	drawn := mergePair{A: drawSide(pair.A), B: drawSide(pair.B), Linkable: pair.Linkable}
	for _, signal := range pair.Signals {
		drawn.Signals = append(drawn.Signals, mergeSignalWords[signal])
	}
	if excerpt := meetingdomain.AlignedExcerpt(pair.A.Meeting.Utterances, pair.B.Meeting.Utterances, mergeOpening); excerpt.Found {
		drawn.A.Excerpt = lines(pair.A.Meeting.Utterances, excerpt.A-1, excerpt.A+2)
		drawn.B.Excerpt = lines(pair.B.Meeting.Utterances, excerpt.B-1, excerpt.B+2)
	}
	return drawn
}

// mergeSignalWords is each signal in the words the page draws it in.
var mergeSignalWords = map[meetingdomain.ReviewSignal]string{
	meetingdomain.ReviewSeries:    "same series",
	meetingdomain.ReviewSourceURL: "same source link",
	meetingdomain.ReviewOverlap:   "times overlap",
	meetingdomain.ReviewTitle:     "same title",
	meetingdomain.ReviewDate:      "same day",
}

func drawSide(row meetingdomain.IndexRow) mergeSide {
	meeting := row.Meeting
	side := mergeSide{
		Hash: row.MeetingHash, Title: meeting.Title, Date: meeting.Date,
		Sources: strings.Join(meeting.Sources, ", "),
		Opening: lines(meeting.Utterances, 0, mergeOpening),
	}
	if side.Title == "" {
		side.Title = row.Label
	}
	if zone, err := time.LoadLocation(meetingdomain.DefaultZone); err == nil && !meeting.OccurredAt.IsZero() {
		side.Time = meeting.OccurredAt.In(zone).Format("15:04")
		if meeting.DatePrecision == meetingdomain.DatePrecisionApproximate {
			side.Time = "~" + side.Time
		}
	}
	for _, participant := range meeting.Participants {
		switch {
		case participant.DisplayName != "" && participant.Handle != "":
			side.Participants = append(side.Participants, participant.DisplayName+" <"+participant.Handle+">")
		case participant.Handle != "":
			side.Participants = append(side.Participants, participant.Handle)
		case participant.DisplayName != "":
			side.Participants = append(side.Participants, participant.DisplayName)
		}
	}
	if len(side.Participants) == 0 {
		for _, speaker := range meeting.Speakers {
			side.Participants = append(side.Participants, speaker+" (speaker)")
		}
	}
	return side
}

// mergeLineCap bounds one drawn utterance.
const mergeLineCap = 280

func lines(utterances []meetingdomain.Utterance, from, to int) []mergeLine {
	from, to = max(from, 0), min(to, len(utterances))
	var out []mergeLine
	for _, u := range utterances[from:max(from, to)] {
		text := u.Text
		if runes := []rune(text); len(runes) > mergeLineCap {
			text = string(runes[:mergeLineCap]) + "…"
		}
		out = append(out, mergeLine{Speaker: u.Speaker, Text: text})
	}
	return out
}

func (m mergeReview) draw(w http.ResponseWriter, r *http.Request, code int, view mergeReviewView) {
	view.Tokens, view.Favicon = web.Shared("cappy-corpus"), web.Favicon("cappy")
	view.DecidePath, view.ScriptPath = mergeReviewPath+"/decide", mergeReviewPath+"/page.js"
	_, view.Asked = corpusapp.ReaderFrom(r.Context())
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'unsafe-inline'; form-action 'self'; img-src data:")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(code)
	if err := mergeReviewTemplate.Execute(w, view); err != nil {
		slog.WarnContext(r.Context(), "merge review: page not drawn", "err", err)
	}
}

// fail logs and does not send, for the corpus page's reason: a store's
// failure names paths on this machine.
func (m mergeReview) fail(w http.ResponseWriter, r *http.Request, err error) {
	slog.ErrorContext(r.Context(), "merge review: an operation failed", "err", err)
	if errors.Is(err, meetingapp.ErrProjectionUnavailable) {
		http.Error(w, "the meetings cannot be read just now; try again shortly", http.StatusServiceUnavailable)
		return
	}
	http.Error(w, "the operation failed", http.StatusInternalServerError)
}

// serveMergeReviewScript is the page's one script: its keys, and progressive
// enhancement only, every decision a form that posts without it.
func serveMergeReviewScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = w.Write(mergeReviewScript)
}

package app

import (
	"cmp"
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
)

// Overrides is a reader's correction to how captures group into meetings,
// as `cappy-corpus corpus override` records it: InForce what stands, and Assert
// one record, written through that verb's use case after the page's y, the
// meetings it touches rebuilt, answered in words. Offered to a reader IAP
// verified alone, each record naming them; it refuses what names a capture
// the reader may not read. The public scope asserts nothing.
type Overrides interface {
	InForce(ctx context.Context) ([]OverrideRecord, error)
	Assert(ctx context.Context, assertion OverrideAssertion) (string, error)
}

// OverrideAssertion is what the reader states, as the verb's flags do.
type OverrideAssertion struct {
	Kind    string
	Anchors []string
	Date    string
	Time    string
	Reason  string
	Revokes string
}

// OverrideRecord is one override in force, its hash what Revokes names, and
// who asserted it where a surface knew.
type OverrideRecord struct {
	OverrideAssertion
	Hash       string
	AssertedBy string
}

// ErrOverrideConflict is an Overrides refusing what a record in force already
// says, or one already revoked: the page's 409.
var ErrOverrideConflict = errors.New("conflicts with the overrides held")

// OverrideKinds are the kinds `cappy-corpus corpus override` offers, in its
// order, each as the form says it; cmd/cappy-corpus's test holds them to the
// domain's.
var OverrideKinds = []OverrideKind{
	{"link", "link: file a capture here under the meeting chosen below"},
	{"separate", "separate: two of its captures are not one meeting"},
	{"prefer", "prefer: this capture is the canonical one of its kind"},
	{"date", "date: file a capture under a day you assert, or the time it started"},
	{"exclude", "exclude: this capture is not a meeting, kept in custody"},
	{"withdraw", "withdraw: take back the override chosen below, asserting nothing"},
}

type OverrideKind struct{ Name, Label string }

// WithOverrides offers the override form on a meeting's page.
func (p *Page) WithOverrides(overrides Overrides) *Page {
	p.overrides = overrides
	return p
}

// overridesView is a shown meeting's overrides: those in force on its
// captures, and the form.
type overridesView struct {
	Meeting string
	// Date is the meeting's day, the date form's default.
	Date   string
	Kinds  []OverrideKind
	Inputs []overrideInput
	// Into are the meetings a link may file under: its own day's others, or
	// for a meeting no source dated every meeting, newest first.
	Into    []overrideInto
	InForce []OverrideRecord
	Unread  bool
}

type overrideInput struct{ Hash, Kind string }

type overrideInto struct{ Locator, Label, when string }

// overrideConfirm is the page's y: the assertion restated, nothing written,
// and Refused why a post of it recorded nothing, drawn over the same inputs.
type overrideConfirm struct {
	Meeting string
	OverrideAssertion
	Refused string
}

// meetingOverrides draws doc's overrides; one unread is said, not failed, as
// the preview says it.
func (p *Page) meetingOverrides(r *http.Request, doc Document, kept []HeldCapture) *overridesView {
	view := &overridesView{Meeting: doc.Locator, Date: doc.Metadata.Date, Kinds: OverrideKinds}
	for _, hash := range doc.Metadata.Inputs {
		input := overrideInput{Hash: hash}
		if at := slices.IndexFunc(kept, func(c HeldCapture) bool { return c.ContentHash == hash }); at >= 0 {
			input.Kind = kept[at].Kind
		}
		view.Inputs = append(view.Inputs, input)
	}
	entries, err := p.answers.corpus.List(r.Context())
	if err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: the meetings to link could not be read", "err", err)
	}
	for _, e := range entries {
		if viewOf(e.Source, e.Locator) == "meetings" && e.Locator != doc.Locator && (doc.Metadata.Date == "" || e.Date == doc.Metadata.Date) {
			label := strings.Join(strings.Fields(strings.Join([]string{e.Date, e.Time, cmp.Or(e.RowTitle(), "Untitled"), "·", e.SourceLabel()}, " ")), " ")
			view.Into = append(view.Into, overrideInto{Locator: e.Locator, Label: label, when: e.Date + " " + e.Time})
		}
	}
	slices.SortStableFunc(view.Into, func(a, b overrideInto) int { return strings.Compare(b.when, a.when) })
	records, err := p.overrides.InForce(r.Context())
	if err != nil {
		p.logger.ErrorContext(r.Context(), "corpus page: the overrides could not be read", "err", err)
		view.Unread = true
		return view
	}
	for _, record := range records {
		if slices.ContainsFunc(record.Anchors, func(anchor string) bool { return slices.Contains(doc.Metadata.Inputs, anchor) }) {
			view.InForce = append(view.InForce, record)
		}
	}
	return view
}

// assertionOf reads the form: the ticked captures.
func assertionOf(r *http.Request) OverrideAssertion {
	a := OverrideAssertion{
		Kind:    strings.TrimSpace(r.PostFormValue("kind")),
		Date:    strings.TrimSpace(r.PostFormValue("date")),
		Time:    strings.TrimSpace(r.PostFormValue("time")),
		Reason:  strings.TrimSpace(r.PostFormValue("reason")),
		Revokes: strings.TrimSpace(r.PostFormValue("revokes")),
	}
	for _, anchor := range r.PostForm["anchor"] {
		if anchor = strings.TrimSpace(anchor); anchor != "" {
			a.Anchors = append(a.Anchors, anchor)
		}
	}
	return a
}

// reviewOverride is POST /override: the assertion restated for y, nothing
// written.
func (p *Page) reviewOverride(w http.ResponseWriter, r *http.Request) {
	confirm := &overrideConfirm{Meeting: r.PostFormValue("meeting"), OverrideAssertion: assertionOf(r)}
	// A link's chosen meeting stands in as its first capture: the record
	// links captures, as the verb's does.
	if into := strings.TrimSpace(r.PostFormValue("into")); into != "" && confirm.Kind == "link" {
		doc, found, err := p.answers.corpus.Fetch(r.Context(), into)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		if !found || doc.Metadata == nil || len(doc.Metadata.Inputs) == 0 {
			p.reReview(w, r, http.StatusBadRequest, "Not recorded: the meeting chosen to file under could not be read.")
			return
		}
		confirm.Anchors = append(confirm.Anchors, doc.Metadata.Inputs[0])
	}
	p.beside(w, r, confirm.Meeting, func(view *pageView) { view.Override = confirm })
}

// recordOverride is POST /override/record: the restated assertion, written
// only where the reader typed a lowercase y. A refusal, the y's or the
// use case's, draws the review again over what was posted.
func (p *Page) recordOverride(w http.ResponseWriter, r *http.Request) {
	if strings.TrimSpace(r.PostFormValue("confirm")) != "y" {
		p.reReview(w, r, http.StatusBadRequest, "Not recorded: type y, lowercase, to record the override.")
		return
	}
	said, err := p.overrides.Assert(r.Context(), assertionOf(r))
	var refused refusal
	switch {
	case errors.As(err, &refused) && errors.Is(err, ErrOverrideConflict):
		p.reReview(w, r, http.StatusConflict, refused.reason)
	case errors.As(err, &refused):
		p.reReview(w, r, http.StatusBadRequest, refused.reason)
	case err != nil:
		p.fail(w, r, err)
	default:
		p.done(w, r, said)
	}
}

// reReview draws the override's review again under status, reason said.
func (p *Page) reReview(w http.ResponseWriter, r *http.Request, status int, reason string) {
	confirm := &overrideConfirm{Meeting: r.PostFormValue("meeting"), OverrideAssertion: assertionOf(r), Refused: reason}
	p.beside(w, r, confirm.Meeting, func(view *pageView) { view.Override, view.status = confirm, status })
}

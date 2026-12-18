package app

import (
	"cmp"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
)

// meetingVersion is one recorder's transcript of a meeting as the
// copy-as-prompt package holds it: the capture it is, as custody recorded
// it, and its words exactly as received, or Absent, why they are not here.
type meetingVersion struct {
	Capture HeldCapture
	Text    string
	Absent  string
}

// transcriptCaptures are kept's transcripts, the versions a meeting's
// package holds, in the order they were captured: a recording has no words
// to reconcile.
func transcriptCaptures(kept []HeldCapture) []HeldCapture {
	var versions []HeldCapture
	for _, capture := range kept {
		if capture.Kind == "transcript" {
			versions = append(versions, capture)
		}
	}
	slices.SortStableFunc(versions, func(a, b HeldCapture) int {
		return cmp.Or(a.CapturedAt.Compare(b.CapturedAt), cmp.Compare(a.Key, b.Key))
	})
	return versions
}

// Versions is how many transcripts a shown meeting holds that its reader may
// read, the versions Copy as prompt hands over; 0 offers no button.
func (v pageView) Versions() int { return len(transcriptCaptures(v.Kept)) }

// meetingPrompt is the package Copy as prompt puts on the clipboard: an
// instruction to reconcile the versions, then each under a heading naming
// its source, its filer and when it was captured, its words verbatim. It
// asks a model nothing itself; the reader pastes it where they choose.
//
// The filer is said as not recorded: custody keeps no filer of a capture,
// and none is guessed from its source.
func meetingPrompt(title, locator string, versions []meetingVersion) string {
	var b strings.Builder
	if len(versions) == 1 {
		b.WriteString("This is 1 version of a meeting, from one recorder; render it as one faithful transcript, and flag passages that look garbled or uncertain.\n")
	} else {
		fmt.Fprintf(&b, "These are %d versions of the same meeting from different recorders; reconcile them into one faithful transcript, preferring agreement across versions, and flag passages where they disagree.\n", len(versions))
	}
	b.WriteString("\nMeeting: " + cmp.Or(title, "Untitled meeting") + "\nLocator: " + locator + "\n")
	for i, v := range versions {
		c := v.Capture
		captured := "time not recorded"
		if !c.CapturedAt.IsZero() {
			captured = c.CapturedAt.UTC().Format("2006-01-02 15:04 UTC")
		}
		source := "source not recorded"
		if c.Source != "" {
			source = Entry{Source: c.Source}.SourceLabel()
		}
		fmt.Fprintf(&b, "\n## Version %d: %s · filer not recorded · captured %s\n\n", i+1, source, captured)
		b.WriteString("Content hash: " + cmp.Or(c.ContentHash, "not recorded") + "\n\n")
		if v.Absent != "" {
			b.WriteString("(" + v.Absent + ")\n")
			continue
		}
		b.WriteString(strings.TrimRight(v.Text, "\n") + "\n")
	}
	return b.String()
}

// prompt answers GET /prompt?locator=…: the meeting's package as text, for
// page.js to copy, and readable as it is where the script never ran. The
// meeting is fetched as the reader and its versions are only the captures
// custody answers them, so MayRead decides here as everywhere. A GET: it
// reads and writes nothing.
func (p *Page) prompt(w http.ResponseWriter, r *http.Request) {
	locator := r.URL.Query().Get("locator")
	if locator == "" || p.answers.custody == nil {
		http.NotFound(w, r)
		return
	}
	doc, found, err := p.answers.corpus.Fetch(r.Context(), locator)
	switch {
	case err != nil:
		p.fail(w, r, err)
		return
	case !found || doc.Metadata == nil || len(doc.Metadata.Inputs) == 0:
		http.NotFound(w, r)
		return
	}
	kept, err := p.answers.custody.Kept(r.Context(), doc.Metadata.Inputs)
	if err != nil {
		p.fail(w, r, err)
		return
	}
	captures := transcriptCaptures(kept)
	if len(captures) == 0 {
		http.NotFound(w, r)
		return
	}
	versions := make([]meetingVersion, 0, len(captures))
	for _, capture := range captures {
		version, err := p.versionOf(r, capture)
		if err != nil {
			p.fail(w, r, err)
			return
		}
		versions = append(versions, version)
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	_, _ = io.WriteString(w, meetingPrompt(doc.Title, doc.Locator, versions))
}

// versionOf is capture's words as custody holds them, where they are text a
// prompt can carry and no longer than /view reads; anything else is said
// absent, never converted or summarised here.
func (p *Page) versionOf(r *http.Request, capture HeldCapture) (meetingVersion, error) {
	version := meetingVersion{Capture: capture}
	media, found, err := p.answers.custody.Media(r.Context(), capture.Key)
	switch {
	case err != nil:
		return version, err
	case !found:
		version.Absent = "its bytes are not held here"
		return version, nil
	}
	defer func() { _ = media.Close() }()
	if as := viewAs(media.MediaType); as != "text" && as != "markdown" {
		version.Absent = "held as " + cmp.Or(media.MediaType, "an unrecorded media type") + ", not as text; download it from the meeting's page"
		return version, nil
	}
	body, err := io.ReadAll(io.LimitReader(media, maxViewedText+1))
	if err != nil {
		return version, err
	}
	if len(body) > maxViewedText {
		version.Absent = fmt.Sprintf("longer than %d MiB, left out; download it from the meeting's page", maxViewedText>>20)
		return version, nil
	}
	version.Text = string(body)
	return version, nil
}

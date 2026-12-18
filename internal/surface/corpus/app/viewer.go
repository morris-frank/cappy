package app

import (
	"cmp"
	"html/template"
	"io"
	"mime"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"
)

// maxViewedText is the most of a text capture /view reads to draw; a longer
// one is offered as a download instead of being held whole.
const maxViewedText = 4 << 20

// viewer is one held capture drawn in the browser by what its sidecar says it
// is: a player, the browser's own PDF viewer, or its words. Anything else is
// a download, never bytes the page guesses at. Name is its heading: the
// meeting it was assembled into and what it is there, or its stored name;
// Record its aside's rows.
type viewer struct {
	Key, Name, MediaType string
	Record               []property
	// As is "audio", "video", "pdf", "markdown", "text" or "" for none.
	As       string
	Text     string
	Rendered template.HTML
	TooLarge bool
}

// viewAs is how a media type is drawn, "" where it is not.
func viewAs(mediaType string) string {
	base, _, _ := mime.ParseMediaType(mediaType)
	switch {
	case strings.HasPrefix(base, "audio/"):
		return "audio"
	case strings.HasPrefix(base, "video/"):
		return "video"
	case base == "application/pdf":
		return "pdf"
	case base == "text/markdown":
		return "markdown"
	case strings.HasPrefix(base, "text/"), base == "application/json":
		return "text"
	}
	return ""
}

// inline is whether /media may hand bytes of mediaType to the browser to
// open in place: only what a viewer plays or the browser's PDF viewer reads,
// so a captured page's HTML never runs under the corpus's origin.
func inline(mediaType string) bool {
	as := viewAs(mediaType)
	return as == "audio" || as == "video" || as == "pdf"
}

func (p *Page) viewCapture(w http.ResponseWriter, r *http.Request) {
	key := r.URL.Query().Get("key")
	if p.answers.custody == nil || key == "" {
		http.NotFound(w, r)
		return
	}
	media, found, err := p.answers.custody.Media(r.Context(), key)
	switch {
	case err != nil:
		p.fail(w, r, err)
		return
	case !found:
		http.NotFound(w, r)
		return
	}
	defer func() { _ = media.Close() }()
	v := viewer{Key: key, Name: path.Base(key), MediaType: media.MediaType, As: viewAs(media.MediaType)}
	meeting, capture, err := p.heldIn(r, r.URL.Query().Get("locator"), key)
	if err != nil {
		p.fail(w, r, err)
		return
	}
	if capture != nil {
		v.Name = cmp.Or(meeting.Entry().RowTitle(), "Untitled meeting") + " — " + captureWord(capture.Kind)
		v.Record = append(v.Record, property{Key: "source", Label: "Source", Draw: "source", Value: capture.Source})
		if !capture.CapturedAt.IsZero() {
			v.Record = append(v.Record, property{Key: "date", Label: "Captured", Draw: "date", Value: capture.CapturedAt.Format(time.RFC3339)})
		}
		if capture.Kind != "" {
			v.Record = append(v.Record, property{Key: "kind", Label: "Kind", Value: capture.Kind})
		}
	}
	v.Record = append(v.Record, property{Key: "size", Label: "Size", Draw: "num", Value: byteSize(int(media.Size))}, property{Key: "key", Label: "Key", Draw: "id", Value: key})
	if v.As == "markdown" || v.As == "text" {
		body, err := io.ReadAll(io.LimitReader(media, maxViewedText+1))
		if err != nil {
			p.fail(w, r, err)
			return
		}
		if v.TooLarge = len(body) > maxViewedText; v.TooLarge {
			v.As = ""
		} else if v.Text = string(body); v.As == "markdown" {
			if v.Rendered, err = renderMarkdown(v.Text); err != nil {
				p.fail(w, r, err)
				return
			}
		}
	}
	p.beside(w, r, meeting.Locator, func(view *pageView) { view.Viewer = &v })
}

// heldIn is the meeting at locator and its capture at key, where the reader
// may read the meeting and it was assembled from that capture; nothing
// where either is not so, as for a link that names no meeting.
func (p *Page) heldIn(r *http.Request, locator, key string) (Document, *HeldCapture, error) {
	if locator == "" {
		return Document{}, nil, nil
	}
	doc, found, err := p.answers.corpus.Fetch(r.Context(), locator)
	if err != nil || !found || doc.Metadata == nil || len(doc.Metadata.Inputs) == 0 {
		return Document{}, nil, err
	}
	kept, err := p.answers.custody.Kept(r.Context(), doc.Metadata.Inputs)
	if err != nil {
		return Document{}, nil, err
	}
	if at := slices.IndexFunc(kept, func(c HeldCapture) bool { return c.Key == key }); at >= 0 {
		return doc, &kept[at], nil
	}
	return Document{}, nil, nil
}

// captureWord is what a meeting's capture of kind is to a reader: its
// recording, or the kind custody recorded.
func captureWord(kind string) string {
	if slices.Contains(recordings, kind) {
		return "recording"
	}
	return cmp.Or(kind, "capture")
}

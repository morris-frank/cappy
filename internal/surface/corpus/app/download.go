package app

import (
	"net/http"
	"path"
	"strings"
)

func (p *Page) download(w http.ResponseWriter, r *http.Request) {
	key, locator := r.URL.Query().Get("key"), r.URL.Query().Get("locator")
	if key != "" && !strings.HasPrefix(key, "sha256:") {
		p.serveMedia(w, r, key, true)
		return
	}
	var (
		body              []byte
		name, contentType string
		found             bool
		err               error
	)
	switch {
	case key != "" && p.answers.custody != nil:
		body, found, err = p.answers.custody.Object(r.Context(), key)
		name, contentType = path.Base(key), "application/octet-stream"
	case locator != "":
		var doc Document
		doc, found, err = p.answers.corpus.Fetch(r.Context(), locator)
		body, name, contentType = []byte(doc.Markdown), path.Base(locator)+".md", "text/markdown; charset=utf-8"
	}
	switch {
	case err != nil:
		p.fail(w, r, err)
	case !found:
		http.NotFound(w, r)
	default:
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(name)+`"`)
		w.Header().Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(body)
	}
}

func (p *Page) media(w http.ResponseWriter, r *http.Request) {
	p.serveMedia(w, r, r.URL.Query().Get("key"), false)
}

// serveMedia streams a capture's bytes through ServeContent, which answers a
// Range, a conditional request and HEAD from the stream's seeks: a recording
// runs to a gigabyte, more than the service's memory, so it is never held.
// attached hands it over as a file rather than for the page to play.
func (p *Page) serveMedia(w http.ResponseWriter, r *http.Request, key string, attached bool) {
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
	mediaType := media.MediaType
	if attached || !inline(mediaType) {
		mediaType = "application/octet-stream"
	}
	w.Header().Set("Content-Type", mediaType)
	if attached {
		w.Header().Set("Content-Disposition", `attachment; filename="`+safeName(path.Base(key))+`"`)
	}
	if media.Generation != "" {
		w.Header().Set("ETag", `"`+string(media.Generation)+`"`)
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	http.ServeContent(w, r, "", media.Modified, media)
}

// safeName keeps a download's name to characters no header can misread.
func safeName(name string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r == '-' || r == '_' || r >= '0' && r <= '9' || r >= 'A' && r <= 'Z' || r >= 'a' && r <= 'z') {
			return r
		}
		return '_'
	}, name)
}

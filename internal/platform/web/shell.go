package web

import "net/url"

// Shell is the shared Cappy frame's navigation (the layout's "shell"): the
// Corpus, a Link, and the children of the page being read, which only the
// Corpus has — its front page and one entry per kind of document it holds,
// each with its mark and, where the page knows it, its count. The worker
// serves no browsing page of its own, only its token page, so the shell
// draws no Worker entry: nothing would be behind it. A page opting in
// carries it as its view's field Shell and defines "frame" as "shell".
type Shell struct {
	Corpus   Link
	Children []Link
}

// Switches is whether the Corpus link is drawn at all: it leads somewhere,
// and the reader is on no page of it. Within the Corpus there is no switcher
// — its own entries are the rail — so only the worker's token page, which
// has no other way there, draws it.
func (s Shell) Switches() bool {
	return s.Corpus.Href != "" && s.Corpus.Current == NotCurrent
}

// Link is one entry in the shell's navigation: its label, where it goes —
// empty where the serving binary was told no address, drawn unlinked and
// saying so — and whether it is where the reader is. An entry may also be a
// compact card: Glyph names its mark in the shared "glyph" set, Count is how
// many it holds, preformatted, and Meta a faint second line (its freshness,
// say). Each draws nothing when "", so a zero Link is a plain entry; a count
// the page could not read is UnknownCount, never "0". Title is its hover
// text, which the rail's marks-only width relies on.
type Link struct {
	Label   string
	Href    string
	Current Current
	Glyph   string
	Count   string
	Meta    string
	Title   string
}

// UnknownCount is a Link's Count where the page consulted no source for it.
const UnknownCount = "–"

// Current is a link's aria-current: the page itself, the section the page
// is in, or neither.
type Current string

const (
	NotCurrent     Current = ""
	CurrentPage    Current = "page"
	CurrentSection Current = "true"
)

// Surface is one of Cappy's two web surfaces.
type Surface int

const (
	Worker Surface = iota + 1
	Corpus
)

// Nav is where the Corpus is: at the origin the worker's composition root
// was configured with (Origin), else empty, or by the path the corpus serves
// its own page at, relative where it may be mounted under a prefix — the
// corpus's to set, since it owns its routes. The worker and the corpus are
// separate origins behind separate authorizations, so the shell assumes
// neither one origin nor that a link it draws will be let in.
type Nav struct {
	Corpus string
}

// Shell is the frame for a page of here, the Corpus's entry current as
// current says where here is the Corpus — the page itself, or the section a
// child page is in — and children beneath it.
func (n Nav) Shell(here Surface, current Current, children ...Link) Shell {
	shell := Shell{Corpus: Link{Label: "Corpus", Href: n.Corpus}, Children: children}
	if here == Corpus {
		shell.Corpus.Current = current
	}
	return shell
}

// Origin is raw as an address the shell may link another surface at: an
// absolute http or https URL naming a host and nothing after its path,
// ending in a slash; anything else is empty, so a stamp that is unset or not
// an origin draws an unlinked entry rather than a broken one.
func Origin(raw string) string {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return ""
	}
	if u.Path == "" || u.Path[len(u.Path)-1] != '/' {
		u.Path += "/"
	}
	return u.String()
}

package domain

import "slices"

// Facts are what is held about the document an extraction converts: what its
// capture's sidecar recorded, and what the document says of itself in its own
// bytes — a JATS article's front matter, a page's byline. Each is a source's
// claim, never cappy's inference, and a field nobody stated is empty and left
// out of the projection rather than guessed.
type Facts struct {
	Title string
	// Date is when the source says the document is from, as ISO 8601 at the
	// precision it stated: a year, a month or a day. Never when cappy took
	// custody, which is a claim about cappy rather than about the document.
	Date string
	// SourceKind and Locator are the capture's own, naming where custody holds
	// the bytes this projection was converted from.
	SourceKind string
	Locator    string
	URL        string
	Authors    []string
	DOI        string
	// Citation is where the document appeared, as one line: a journal, its
	// volume and first page.
	Citation string

	// The rest is what a reference library holds of the document beside its
	// citation — Zotero's, for an item it mirrors: its type in the library's
	// own vocabulary, the publication's name alone, its abstract, the free
	// text of its Extra field, when the library last changed it (RFC 3339),
	// its tags, the names of its collections, its readers' notes as markdown
	// and the annotations made on its files.
	ItemType, Publication, Abstract, Extra, Modified string
	Tags, Collections, Notes                         []string
	Annotations                                      []Annotation
}

// Annotation is one annotation a reader made on one of a document's files,
// Attachment naming which: its type (highlight, underline, note, image or
// ink), the text it marks, the reader's comment, its colour and the page's
// own label.
type Annotation struct {
	Attachment, Type, Text, Comment, Color, Page string
}

// Or is f with every field it lacks taken from fallback: custody's facts over
// the document's own where both say something, since custody's are what the
// capture was filed under.
func (f Facts) Or(fallback Facts) Facts {
	pick := func(v, w string) string {
		if v != "" {
			return v
		}
		return w
	}
	f.Title = pick(f.Title, fallback.Title)
	f.Date = pick(f.Date, fallback.Date)
	f.SourceKind = pick(f.SourceKind, fallback.SourceKind)
	f.Locator = pick(f.Locator, fallback.Locator)
	f.URL = pick(f.URL, fallback.URL)
	f.DOI = pick(f.DOI, fallback.DOI)
	f.Citation = pick(f.Citation, fallback.Citation)
	f.ItemType = pick(f.ItemType, fallback.ItemType)
	f.Publication = pick(f.Publication, fallback.Publication)
	f.Abstract = pick(f.Abstract, fallback.Abstract)
	f.Extra = pick(f.Extra, fallback.Extra)
	f.Modified = pick(f.Modified, fallback.Modified)
	for _, list := range []struct{ to, from *[]string }{
		{&f.Authors, &fallback.Authors},
		{&f.Tags, &fallback.Tags},
		{&f.Collections, &fallback.Collections},
		{&f.Notes, &fallback.Notes},
	} {
		if len(*list.to) == 0 {
			*list.to = slices.Clone(*list.from)
		}
	}
	if len(f.Annotations) == 0 {
		f.Annotations = slices.Clone(fallback.Annotations)
	}
	return f
}

// Conversion is a converter's answer: the document's text as markdown, and
// what the document said of itself where the converter reads that.
type Conversion struct {
	Markdown string
	Facts    Facts
	// Converter names the adapter that produced Markdown, recorded in the
	// projection's provenance; empty where nobody said.
	Converter string
}

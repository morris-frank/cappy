package app

import (
	"html/template"
	"regexp"
	"strings"
	"time"
)

// Citation is a reference as its held record names it: a Zotero item's
// CSL-JSON and when the team library says it was added (Zotero's dateAdded,
// which the CSL-JSON does not carry), or a paper's PubMed or bioRxiv record,
// which names its Server and the date it was Published. Every field is the
// source's own claim, empty where it stated none; the composition root reads
// it, this surface only draws it.
type Citation struct {
	Title       string    `json:"title,omitempty"`
	Publication string    `json:"publication,omitempty"`
	Authors     []string  `json:"authors,omitempty"`
	Abstract    string    `json:"abstract,omitempty"`
	Added       time.Time `json:"added,omitzero"`
	Server      string    `json:"server,omitempty"`
	Published   string    `json:"published,omitempty"`

	// File is the custody key of a Zotero item's held file, served under the
	// capture's own access rule, and FileType its media type; Extracted is
	// whether the converter's markdown of it is held, the document's own.
	File      string `json:"file,omitempty"`
	FileType  string `json:"fileType,omitempty"`
	Extracted bool   `json:"extracted,omitempty"`
	// The rest is a Zotero item's latest metadata, none for an item held
	// before cappy kept it: its tags, its collections by name, its child
	// notes as markdown, each attachment's annotations, and its item type,
	// Zotero's name for it, "journalArticle".
	ItemType    string       `json:"itemType,omitempty"`
	Tags        []string     `json:"tags,omitempty"`
	Collections []string     `json:"collections,omitempty"`
	Notes       []string     `json:"notes,omitempty"`
	Attachments []Attachment `json:"attachments,omitempty"`
}

// Attachment is one of a Zotero item's attachments, by its title, with the
// annotations made on it in Zotero's reading order.
type Attachment struct {
	Title       string       `json:"title,omitempty"`
	Annotations []Annotation `json:"annotations"`
}

// Annotation is one annotation as Zotero holds it; Page is its page label.
type Annotation struct {
	Type    string `json:"type,omitempty"`
	Text    string `json:"text,omitempty"`
	Comment string `json:"comment,omitempty"`
	Color   string `json:"color,omitempty"`
	Page    string `json:"page,omitempty"`
}

var hexColour = regexp.MustCompile(`^#(?:[0-9a-fA-F]{3}|[0-9a-fA-F]{6}|[0-9a-fA-F]{8})$`)

// Swatch is the annotation's colour as a style, only where Zotero wrote it as
// hex: anything else is drawn as its words and styles nothing.
func (a Annotation) Swatch() template.CSS {
	if !hexColour.MatchString(a.Color) {
		return ""
	}
	return template.CSS("background:" + a.Color) //nolint:gosec // a hex colour alone, matched on the line above
}

// FileLabel names the held file by its kind, "PDF" for a PDF.
func (c Citation) FileLabel() string {
	if viewAs(c.FileType) == "pdf" {
		return "PDF"
	}
	return "file"
}

// Byline is the authors as a reference lists them, the first three and then
// "et al.".
func (c Citation) Byline() string {
	if len(c.Authors) > 3 {
		return strings.Join(c.Authors[:3], "; ") + " et al."
	}
	return strings.Join(c.Authors, "; ")
}

// maxTeaser is the most of an abstract a citation draws, in runes.
const maxTeaser = 200

// Teaser is the abstract's opening, cut at a word.
func (c Citation) Teaser() string {
	text := strings.Join(strings.Fields(c.Abstract), " ")
	runes := []rune(text)
	if len(runes) <= maxTeaser {
		return text
	}
	cut := string(runes[:maxTeaser])
	if space := strings.LastIndex(cut, " "); space > 0 {
		cut = cut[:space]
	}
	return strings.TrimRight(cut, " ,.;:") + "…"
}

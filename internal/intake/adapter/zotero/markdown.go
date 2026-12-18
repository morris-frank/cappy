package zotero

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	htmltomarkdown "github.com/JohannesKaufmann/html-to-markdown/v2"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

// csl is the part of an item's CSL-JSON a citation and a projection draw.
type csl struct {
	Title          string `json:"title"`
	ContainerTitle string `json:"container-title"`
	Publisher      string `json:"publisher"`
	Abstract       string `json:"abstract"`
	DOI            string `json:"DOI"`
	URL            string `json:"URL"`
	Volume         string `json:"volume"`
	Page           string `json:"page"`
	Author         []struct {
		Family  string `json:"family"`
		Given   string `json:"given"`
		Literal string `json:"literal"`
	} `json:"author"`
	Issued struct {
		DateParts [][]json.RawMessage `json:"date-parts"`
		Literal   string              `json:"literal"`
	} `json:"issued"`
}

// Reference is an item as a citation names it, every field its CSL-JSON's:
// Publication is the container it appeared in, or failing one its publisher.
// Date is its issued date as ISO 8601 at the precision CSL-JSON states, and
// Citation where it appeared as one line — the publication, its volume and
// first page — the way extract reads a JATS article's.
//
// The rest is Describe's, from the item's metadata and never its CSL-JSON.
type Reference struct {
	Title, Publication, Abstract string
	Authors                      []string
	Date, DOI, URL, Citation     string

	ItemType, Extra string
	// Modified is when Zotero says the item's data last changed, RFC 3339.
	Modified          string
	Tags, Collections []string
	// Notes are the item's child notes, each its HTML as markdown.
	Notes       []string
	Annotations []Annotation
}

// Annotation is one annotation on one of an item's attachments, named by
// Attachment, every other field Zotero's under a shorter name.
type Annotation struct {
	Attachment, Type, Text, Comment, Color, Page string
}

// Cite reads an item's CSL-JSON as a Reference.
func Cite(citation []byte) (Reference, error) {
	var c csl
	if err := json.Unmarshal(citation, &c); err != nil {
		return Reference{}, fmt.Errorf("zotero: decode CSL-JSON: %w", err)
	}
	publication := c.ContainerTitle
	if publication == "" {
		publication = c.Publisher
	}
	return Reference{
		Title: c.Title, Publication: publication, Abstract: c.Abstract, Authors: c.authors(),
		Date: c.date(), DOI: c.DOI, URL: c.URL, Citation: c.citation(publication),
	}, nil
}

// Describe is r with what the item's metadata adds to its CSL-JSON: its type,
// Extra and modification time, its tags, its collections by name, its child
// notes as markdown and every annotation under the attachment it was made
// on. Where CSL-JSON stated nothing, the metadata's publication, abstract,
// DOI, URL and date stand in. nil metadata, a capture's from before it was
// held, is r as it was.
func (r Reference) Describe(meta *domain.ZoteroItem) Reference {
	if meta == nil {
		return r
	}
	or := func(v, w string) string {
		if v != "" {
			return v
		}
		return w
	}
	// The publication's own name over CSL-JSON's, which falls back to a
	// publisher; the citation line keeps what CSL-JSON made of it.
	r.Publication = or(meta.PublicationTitle, r.Publication)
	r.Abstract = or(r.Abstract, meta.AbstractNote)
	r.DOI, r.URL, r.Date = or(r.DOI, meta.DOI), or(r.URL, meta.URL), or(r.Date, isoDate(meta.Date))
	r.ItemType, r.Extra, r.Collections = meta.ItemType, meta.Extra, meta.Collections
	if !meta.DateModified.IsZero() {
		r.Modified = meta.DateModified.UTC().Format(time.RFC3339)
	}
	for _, tag := range meta.Tags {
		r.Tags = append(r.Tags, tag.Tag)
	}
	for _, note := range meta.Notes {
		if markdown := noteMarkdown(note.HTML); markdown != "" {
			r.Notes = append(r.Notes, markdown)
		}
	}
	for _, attachment := range meta.Attachments {
		for _, a := range attachment.Annotations {
			r.Annotations = append(r.Annotations, Annotation{
				Attachment: attachment.Key, Type: a.Type, Text: a.Text, Comment: a.Comment, Color: a.Color, Page: a.PageLabel,
			})
		}
	}
	return r
}

// noteMarkdown is a note's HTML as markdown. A note the converter cannot
// read is kept as Zotero holds it: the reader's words still, if marked up.
func noteMarkdown(html string) string {
	markdown, err := htmltomarkdown.ConvertString(html)
	if err != nil {
		return strings.TrimSpace(html)
	}
	return strings.TrimSpace(markdown)
}

// isoDate is a date as typed into Zotero where it is already ISO 8601 — a
// year, a month or a day — and nothing where it is words.
func isoDate(date string) string {
	for _, layout := range []string{time.DateOnly, "2006-01", "2006"} {
		if _, err := time.Parse(layout, date); err == nil {
			return date
		}
	}
	return ""
}

func (c csl) authors() []string {
	var out []string
	for _, a := range c.Author {
		switch {
		case a.Literal != "":
			out = append(out, a.Literal)
		case a.Given != "":
			out = append(out, a.Family+", "+a.Given)
		case a.Family != "":
			out = append(out, a.Family)
		}
	}
	return out
}

// date is the issued date's parts, each a number or a string in CSL-JSON, as
// a year, a month or a day; a literal date is no ISO 8601 and is left out.
func (c csl) date() string {
	if len(c.Issued.DateParts) == 0 {
		return ""
	}
	var parts []string
	for i, raw := range c.Issued.DateParts[0] {
		part := strings.Trim(string(raw), `"`)
		if i > 0 && len(part) == 1 {
			part = "0" + part
		}
		parts = append(parts, part)
		if i == 2 {
			break
		}
	}
	return strings.Join(parts, "-")
}

func (c csl) citation(publication string) string {
	if publication == "" || c.Volume == "" {
		return publication
	}
	line := publication + " " + c.Volume
	if first, _, _ := strings.Cut(c.Page, "-"); first != "" {
		line += ":" + first
	}
	return line
}

// metadataOnly opens the body of a note with nothing extracted.
const metadataOnly = "> Metadata only: "

// Unextracted is the body of an item's note where nothing could be extracted,
// saying why, rather than reading as a paper with nothing in it.
func Unextracted(why string) string {
	return metadataOnly + strings.TrimSuffix(why, ".") + ".\n"
}

// MetadataOnly reports whether body is Unextracted's.
func MetadataOnly(body string) bool { return strings.HasPrefix(body, metadataOnly) }

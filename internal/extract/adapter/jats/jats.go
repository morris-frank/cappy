// Package jats turns a JATS article — the XML PubMed Central and Europe PMC
// serve a paper's full text as — into markdown, in-process and with the
// standard library alone: the title, the abstract, the sections with headings
// by depth, paragraphs, figure and table captions, and the references as a
// list. Figures, table cells and supplementary files are not text and are left
// out. Like readability, it reads only the bytes it is handed.
package jats

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	"github.com/morris-frank/cappy/internal/extract/domain"
)

// ErrNoArticle is input that is no JATS article, or one with no text in it.
var ErrNoArticle = errors.New("jats: no article found in the document")

// Converter implements extract/app's Converter for JATS.
type Converter struct{}

// New returns a Converter.
func New() Converter { return Converter{} }

// Convert reads body as the JATS document name and answers its markdown, and
// what its front matter says of it: the title, authors, DOI, publication date
// and journal. The provenance is the projection's, written by extract/app.
func (Converter) Convert(_ context.Context, name string, body io.Reader) (domain.Conversion, error) {
	root, err := parse(body)
	if err != nil {
		return domain.Conversion{}, fmt.Errorf("jats: parse %s: %w", name, err)
	}
	if root == nil || root.name != "article" {
		return domain.Conversion{}, fmt.Errorf("%w: %s", ErrNoArticle, name)
	}
	markdown := render(root)
	if markdown == "" {
		return domain.Conversion{}, fmt.Errorf("%w: %s", ErrNoArticle, name)
	}
	return domain.Conversion{Markdown: markdown, Facts: facts(root)}, nil
}

// facts reads the article's front matter. A field the article does not state
// is left empty.
func facts(article *node) domain.Facts {
	var f domain.Facts
	meta := path(article, "front", "article-meta")
	if meta == nil {
		return f
	}
	if title := path(meta, "title-group", "article-title"); title != nil {
		f.Title = inline(title)
	}
	for _, kid := range meta.kids {
		k, ok := kid.(*node)
		if !ok {
			continue
		}
		switch {
		case k.name == "article-id" && k.get("pub-id-type") == "doi" && f.DOI == "":
			f.DOI = inline(k)
		case k.name == "contrib-group":
			f.Authors = append(f.Authors, authors(k)...)
		case k.name == "pub-date" && f.Date == "":
			f.Date = date(k)
		}
	}
	f.Citation = journal(article, meta)
	return f
}

// authors are a contrib group's authors as "Family, Given", or a collab's
// name where one stands in for people.
func authors(group *node) []string {
	var out []string
	for _, kid := range group.kids {
		contrib, ok := kid.(*node)
		if !ok || contrib.name != "contrib" {
			continue
		}
		if t := contrib.get("contrib-type"); t != "" && t != "author" {
			continue
		}
		if name := contrib.child("name"); name != nil {
			family, given := text(name.child("surname")), text(name.child("given-names"))
			switch {
			case family != "" && given != "":
				out = append(out, family+", "+given)
			case family != "" || given != "":
				out = append(out, family+given)
			}
			continue
		}
		if collab := text(contrib.child("collab")); collab != "" {
			out = append(out, collab)
		}
	}
	return out
}

// date is a pub-date as ISO 8601 at the precision it states.
func date(n *node) string {
	year := text(n.child("year"))
	if len(year) != 4 {
		return ""
	}
	month, err := strconv.Atoi(text(n.child("month")))
	if err != nil || month < 1 || month > 12 {
		return year
	}
	out := fmt.Sprintf("%s-%02d", year, month)
	day, err := strconv.Atoi(text(n.child("day")))
	if err != nil || day < 1 || day > 31 {
		return out
	}
	return fmt.Sprintf("%s-%02d", out, day)
}

// journal is the journal title, volume and first page, as far as stated.
func journal(article, meta *node) string {
	title := text(path(article, "front", "journal-meta", "journal-title-group", "journal-title"))
	if title == "" {
		return ""
	}
	if volume := text(meta.child("volume")); volume != "" {
		title += " " + volume
		if page := text(meta.child("fpage")); page != "" {
			title += ":" + page
		}
	}
	return title
}

func text(n *node) string {
	if n == nil {
		return ""
	}
	return inline(n)
}

// node is one element; each of its kids is a *node or a string of its text.
type node struct {
	name string
	attr []xml.Attr
	kids []any
}

func (n *node) child(name string) *node {
	for _, kid := range n.kids {
		if k, ok := kid.(*node); ok && k.name == name {
			return k
		}
	}
	return nil
}

func (n *node) get(name string) string {
	for _, a := range n.attr {
		if a.Name.Local == name {
			return a.Value
		}
	}
	return ""
}

// parse answers the document's root element, or nil for a document with none;
// processing instructions, comments and directives are dropped.
func parse(r io.Reader) (*node, error) {
	decoder := xml.NewDecoder(r)
	var stack []*node
	for {
		token, err := decoder.Token()
		if errors.Is(err, io.EOF) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		switch t := token.(type) {
		case xml.StartElement:
			n := &node{name: t.Name.Local, attr: t.Attr}
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.kids = append(parent.kids, n)
			}
			stack = append(stack, n)
		case xml.EndElement:
			if len(stack) == 1 {
				return stack[0], nil
			}
			stack = stack[:len(stack)-1]
		case xml.CharData:
			if len(stack) > 0 {
				parent := stack[len(stack)-1]
				parent.kids = append(parent.kids, string(t))
			}
		}
	}
}

// skipped are elements whose content is not the article's text: images and
// their alternatives, table cells, footnotes and supplementary files.
var skipped = map[string]bool{
	"alternatives": true, "graphic": true, "inline-graphic": true, "media": true,
	"table": true, "table-wrap-foot": true, "supplementary-material": true,
	"fn-group": true, "object-id": true, "label": true, "title": true,
}

// blocks are elements a paragraph may hold that are not inline text: they are
// rendered after it, as blocks of their own.
var blocks = map[string]bool{
	"fig": true, "fig-group": true, "table-wrap": true, "table-wrap-group": true,
	"list": true, "boxed-text": true, "disp-quote": true,
}

type renderer struct{ out []string }

func (r *renderer) emit(block string) {
	if block != "" {
		r.out = append(r.out, block)
	}
}

func render(article *node) string {
	r := &renderer{}
	if meta := path(article, "front", "article-meta"); meta != nil {
		if title := path(meta, "title-group", "article-title"); title != nil {
			r.emit(heading(1, inline(title)))
		}
		for _, kid := range meta.kids {
			if abstract, ok := kid.(*node); ok && abstract.name == "abstract" {
				r.section(abstract, 2, "Abstract")
			}
		}
	}
	for _, part := range []string{"body", "back"} {
		if n := article.child(part); n != nil {
			r.children(n, 2)
		}
	}
	if len(r.out) == 0 {
		return ""
	}
	return strings.Join(r.out, "\n\n") + "\n"
}

func path(n *node, names ...string) *node {
	for _, name := range names {
		if n = n.child(name); n == nil {
			return nil
		}
	}
	return n
}

// section draws n's label and title as a heading at level, or fallback where
// it has neither, and its content a level below.
func (r *renderer) section(n *node, level int, fallback string) {
	title := labelled(n, " ")
	if title == "" {
		title = fallback
	}
	if title != "" {
		r.emit(heading(level, title))
		level++
	}
	r.children(n, level)
}

func (r *renderer) children(n *node, level int) {
	for _, kid := range n.kids {
		if k, ok := kid.(*node); ok {
			r.block(k, level)
		}
	}
}

func (r *renderer) block(n *node, level int) {
	switch {
	case skipped[n.name]:
	case n.name == "p":
		r.emit(inline(n))
		for _, kid := range n.kids {
			if k, ok := kid.(*node); ok && blocks[k.name] {
				r.block(k, level)
			}
		}
	case n.name == "fig", n.name == "table-wrap":
		r.caption(n)
	case n.name == "list":
		r.list(n)
	case n.name == "ref-list":
		r.references(n, level)
	case n.child("title") != nil:
		r.section(n, level, "")
	default:
		r.children(n, level)
	}
}

// caption is a figure or table as its label and caption; never its image or
// cells.
func (r *renderer) caption(n *node) {
	var text []string
	if c := n.child("caption"); c != nil {
		for _, kid := range c.kids {
			if k, ok := kid.(*node); ok && (k.name == "title" || k.name == "p") {
				text = append(text, inline(k))
			}
		}
	}
	caption := strings.Join(text, " ")
	if label := n.child("label"); label != nil {
		caption = strings.TrimSpace("**" + punctuated(inline(label)) + "** " + caption)
	}
	r.emit(caption)
}

func (r *renderer) list(n *node) {
	var items []string
	for _, kid := range n.kids {
		if item, ok := kid.(*node); ok && item.name == "list-item" {
			marker := "-"
			if n.get("list-type") == "order" {
				marker = strconv.Itoa(len(items)+1) + "."
			}
			items = append(items, marker+" "+inline(item))
		}
	}
	r.emit(strings.Join(items, "\n"))
}

// references draws a reference list as a numbered list, one citation a line,
// under its title where it has one.
func (r *renderer) references(n *node, level int) {
	if title := labelled(n, " "); title != "" {
		r.emit(heading(level, title))
	}
	var items []string
	for _, kid := range n.kids {
		if ref, ok := kid.(*node); ok && ref.name == "ref" {
			if citation := citation(ref); citation != "" {
				items = append(items, strconv.Itoa(len(items)+1)+". "+citation)
			}
		}
	}
	r.emit(strings.Join(items, "\n"))
}

// citation is a reference's first citation as text. A mixed citation carries
// its own punctuation; an element citation is fields alone, so they are spaced.
func citation(ref *node) string {
	for _, kid := range ref.kids {
		k, ok := kid.(*node)
		if !ok {
			continue
		}
		switch k.name {
		case "mixed-citation":
			return inline(k)
		case "element-citation", "nlm-citation":
			return spaced(k)
		case "citation-alternatives":
			return citation(k)
		}
	}
	return ""
}

func spaced(n *node) string {
	var parts []string
	for _, kid := range n.kids {
		switch k := kid.(type) {
		case string:
			parts = append(parts, k)
		case *node:
			if !skipped[k.name] {
				parts = append(parts, spaced(k))
			}
		}
	}
	return collapse(strings.Join(parts, " "))
}

// labelled is n's label and title joined by sep, either alone where the other
// is absent.
func labelled(n *node, sep string) string {
	var parts []string
	for _, name := range []string{"label", "title"} {
		if k := n.child(name); k != nil {
			if text := inline(k); text != "" {
				parts = append(parts, text)
			}
		}
	}
	return strings.Join(parts, sep)
}

func heading(level int, text string) string {
	if text == "" {
		return ""
	}
	return strings.Repeat("#", min(level, 6)) + " " + text
}

// punctuated ends a figure's or table's label with a full stop, as a caption
// reads, unless it already ends with punctuation.
func punctuated(label string) string {
	if label == "" || strings.ContainsAny(label[len(label)-1:], ".:") {
		return label
	}
	return label + "."
}

// inline is n's text with its emphasis as markdown, on one line.
func inline(n *node) string {
	var b strings.Builder
	write(&b, n)
	return collapse(b.String())
}

func write(b *strings.Builder, n *node) {
	for _, kid := range n.kids {
		switch k := kid.(type) {
		case string:
			b.WriteString(k)
		case *node:
			switch {
			case skipped[k.name], blocks[k.name]:
			case k.name == "italic", k.name == "em":
				wrap(b, k, "*")
			case k.name == "bold":
				wrap(b, k, "**")
			case k.name == "monospace":
				wrap(b, k, "`")
			default:
				write(b, k)
			}
		}
	}
}

// wrap writes n's text between marker, keeping any space at its edges outside
// the markers, where markdown needs it.
func wrap(b *strings.Builder, n *node, marker string) {
	var inner strings.Builder
	write(&inner, n)
	text := inner.String()
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		b.WriteString(text)
		return
	}
	if strings.TrimLeft(text, " \t\n") != text {
		b.WriteString(" ")
	}
	b.WriteString(marker + collapse(trimmed) + marker)
	if strings.TrimRight(text, " \t\n") != text {
		b.WriteString(" ")
	}
}

func collapse(s string) string { return strings.Join(strings.Fields(s), " ") }

package app

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

func day(s string) time.Time {
	at, _ := time.Parse("2006-01-02", s)
	return at
}

// A long abstract is cut at a word; a long author list names three.
func TestACitationTeasesItsAbstractAndShortensItsByline(t *testing.T) {
	c := Citation{Abstract: strings.Repeat("soil carbon ", 40), Authors: []string{"A, a", "B, b", "C, c", "D, d"}}
	teaser := c.Teaser()
	words := strings.Fields(strings.TrimSuffix(teaser, "…"))
	if last := words[len(words)-1]; !strings.HasSuffix(teaser, "…") || last != "soil" && last != "carbon" || len([]rune(teaser)) > maxTeaser+1 {
		t.Errorf("Teaser() = %q, want at most %d runes cut at a word", teaser, maxTeaser)
	}
	if got := c.Byline(); got != "A, a; B, b; C, c et al." {
		t.Errorf("Byline() = %q", got)
	}
}

// listingOf is target's page over listed, as nobody.
func listingOf(t *testing.T, target string, listed ...Entry) string {
	t.Helper()
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	return getAs(t, page, "", target).Body.String()
}

// The library listing's Filter menu offers its references and its web links
// as Source values, only where it holds both, and draws a reference by its
// citation's title.
func TestTheLibraryListingSwitchesReferencesAndWebLinks(t *testing.T) {
	reference := Entry{Source: "zotero", Title: "zotero/groups/1/items/A", Locator: "zotero/groups/1/items/A", Citation: &Citation{Title: "Rhizosphere assembly", Authors: []string{"Ackerley, Ruth"}}}
	link := Entry{Source: "link", Title: "Soil carbon explainer", Locator: "link/abc"}

	both := listingOf(t, "/library", reference, link)
	for _, want := range []string{
		`href="library?source=zotero"`, `href="library?source=link"`,
		">Rhizosphere assembly<", ">Soil carbon explainer<",
	} {
		if !strings.Contains(both, want) {
			t.Errorf("the library lacks %q:\n%s", want, both)
		}
	}
	links := listingOf(t, "/library?source=link", reference, link)
	if strings.Contains(links, "Rhizosphere assembly") || !strings.Contains(links, "Soil carbon explainer") || !strings.Contains(links, `aria-checked="true" href="library"`) {
		t.Errorf("the web links show more or less than the link:\n%s", links)
	}
	if one := listingOf(t, "/library", reference); strings.Contains(one, "source=zotero") {
		t.Errorf("a library of one kind offers a switch:\n%s", one)
	}
}

// The inbox narrows its Slack messages by the channel each is held under, an
// id as its locator carries it; a channel chosen keeps only its messages.
func TestTheInboxNarrowsSlackByChannel(t *testing.T) {
	listed := []Entry{
		{Source: "slack", Title: "trial plots", Locator: "slack/channels/C0TRIALS/messages/1", Held: 3},
		{Source: "slack", Title: "lab batch", Locator: "slack/channels/C0LAB/messages/2"},
		{Source: "hubspot", Title: "invoice", Locator: "conversations/threads/1/messages/1"},
	}
	all := listingOf(t, "/inbox", listed...)
	for _, want := range []string{
		`href="inbox?channel=C0LAB"`, `href="inbox?channel=C0TRIALS"`,
		`<span class="row-meta">Unnamed channel</span>`, ">invoice<",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("the inbox lacks %q:\n%s", want, all)
		}
	}
	only := listingOf(t, "/inbox?channel=C0TRIALS", listed...)
	if strings.Contains(only, ">lab batch<") || !strings.Contains(only, ">trial plots<") || strings.Contains(only, ">invoice<") {
		t.Errorf("channel=C0TRIALS keeps more or less than its message:\n%s", only)
	}
	if got := (Entry{Source: "slack", Locator: "slack/C0LAB/1754300000.1"}).Channel(); got != "" {
		t.Errorf("a thread key's channel is %q, want none read from it", got)
	}
}

// A listing draws its section newest first, an undated entry last, whatever
// order List answered in: the index orders only what it holds a date for.
func TestAListingIsNewestFirst(t *testing.T) {
	inbox := listingOf(t, "/inbox",
		Entry{Source: "slack", Title: "undated", Locator: "slack/1"},
		Entry{Source: "slack", Title: "friday", Locator: "slack/2", Date: "2026-11-13"},
		Entry{Source: "hubspot", Title: "monday", Locator: "hubspot/3", Date: "2026-11-16"},
	)
	if !inOrder(inbox, ">monday<", ">friday<", ">undated<") {
		t.Errorf("the inbox is not newest first:\n%s", inbox)
	}
}

// The inbox names each channel as its notes do where Slack's directory knew
// it, else as an unnamed channel and never by its id, the most recently
// active first.
func TestTheInboxNamesItsChannelsMostRecentFirst(t *testing.T) {
	inbox := listingOf(t, "/inbox",
		Entry{Source: "slack", Title: "old", Locator: "slack/channels/C0OLD/messages/1", Date: "2026-09-01", ChannelName: "#archive (C0OLD)"},
		Entry{Source: "slack", Title: "new", Locator: "slack/channels/C0NEW/messages/2", Date: "2026-10-02"},
	)
	if !inOrder(inbox, `href="inbox?channel=C0NEW"`, `<span class="menu-word">Unnamed channel</span>`, `href="inbox?channel=C0OLD"`, `<span class="menu-word">#archive</span>`) {
		t.Errorf("the inbox's channels are not named and newest first:\n%s", inbox)
	}
	if !strings.Contains(inbox, `<span class="row-meta">#archive</span>`) {
		t.Errorf("a named channel's message does not draw its name:\n%s", inbox)
	}
}

// A Zotero item whose metadata is held draws it on its page, beside its
// record: its PDF to open or download and each annotation under the
// attachment it was made on, with its type, text, comment, colour and page
// label. Its tags, collections and notes are its record's, drawn once there
// (TestAZoteroItemsRecordLinksItsValues), never a second time here. An item
// held before its metadata draws none of it.
func TestAZoteroItemsPageDrawsItsFileAndItsMetadata(t *testing.T) {
	file := "intake/zotero/2026/10/01/019fda81-83cf-72d1-bd4a-f55b6715f8c1.pdf"
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{
		{Source: "zotero", Title: "zotero/groups/1/items/A", Locator: "zotero/groups/1/items/A", Markdown: "# A", Citation: &Citation{
			Title: "Rhizosphere assembly under drought", Authors: []string{"Ackerley, Ruth"},
			File: file, FileType: "application/pdf", Extracted: true,
			Tags: []string{"drought", "rhizosphere"}, Collections: []string{"Trials 2026"},
			Notes: []string{"**Reading** notes"},
			Attachments: []Attachment{{Annotations: []Annotation{
				{Type: "highlight", Text: "Communities shift within days.", Comment: "Check against our plots", Color: "#ffd400", Page: "4"},
			}}},
		}},
		{Source: "zotero", Title: "zotero/groups/1/items/B", Locator: "zotero/groups/1/items/B", Markdown: "# B", Citation: &Citation{Title: "Nitrogen under cover crops"}},
	}}, nil), nil)
	with := getAs(t, page, "", "/show?locator=zotero/groups/1/items/A").Body.String()
	// The held PDF is two buttons in the aside's actions, its Reference card gone.
	actions := between(with, `<section class="actions chrome" aria-label="Actions">`, "</section>")
	for _, want := range []string{
		`<a class="action" href="/view?key=` + strings.ReplaceAll(file, "/", "%2f") + `" title="The PDF cappy holds"><svg`, "</svg>PDF</a>",
		`<a class="action" href="/download?key=` + strings.ReplaceAll(file, "/", "%2f") + `" title="Download the PDF cappy holds">`, "</svg>Download PDF</a>",
	} {
		if !strings.Contains(actions, want) {
			t.Errorf("the item's actions lack %s:\n%s", want, actions)
		}
	}
	if strings.Contains(with, `id="reference"`) || strings.Count(with, "/view?key=") != 1 {
		t.Errorf("the item still draws a Reference card, or its PDF twice:\n%s", with)
	}
	for _, want := range []string{
		`<section class="card" id="annotations"><details class="annotations"><summary>Annotations</summary>`, "<h4>Untitled attachment</h4>", `<span class="annotation-type">highlight</span>`, `p. 4`,
		`Communities shift within days.`, `Check against our plots`, `style="background:#ffd400"`,
	} {
		if !strings.Contains(with, want) {
			t.Errorf("the item's page lacks %s:\n%s", want, with)
		}
	}
	for _, absent := range []string{`class="labels"`, `class="notes"`, "Trials 2026", "Reading"} {
		if strings.Contains(with, absent) {
			t.Errorf("the item's page draws the citation's %s beside its record:\n%s", absent, with)
		}
	}
	without := getAs(t, page, "", "/show?locator=zotero/groups/1/items/B").Body.String()
	for _, absent := range []string{`id="reference"`, "/view?key=", `class="tag"`, "Annotations"} {
		if strings.Contains(without, absent) {
			t.Errorf("the item with no metadata draws %s", absent)
		}
	}
}

// A colour Zotero did not write as hex is said in words and never styled.
func TestAnAnnotationsSwatchIsOnlyAHexColour(t *testing.T) {
	for colour, want := range map[string]string{"#ffd400": "background:#ffd400", "#FFF": "background:#FFF", "red;x:url(y)": "", "": ""} {
		if got := string(Annotation{Color: colour}.Swatch()); got != want {
			t.Errorf("Swatch(%q) = %q, want %q", colour, got, want)
		}
	}
}

// A listing draws a page of its newest at a time, its count the whole
// section's, with a link to the next page while there is one.
func TestAListingIsPaged(t *testing.T) {
	var listed []Entry
	for i := range listingPage*2 + 10 {
		listed = append(listed, Entry{Source: "hubspot", Title: fmt.Sprintf("thread %03d", i), Locator: fmt.Sprintf("conversations/threads/%03d", i), Date: fmt.Sprintf("2026-01-01T00:%03d", 999-i)})
	}
	first := listingOf(t, "/inbox?channel=", listed...)
	if got := len(regexp.MustCompile(`>thread \d{3}<`).FindAllString(first, -1)); got != listingPage {
		t.Errorf("the first page draws %d rows, want %d", got, listingPage)
	}
	for _, want := range []string{`<span class="section-count">410</span>`, ">thread 000<", `href="?channel=&amp;page=2"`} {
		if !strings.Contains(first, want) {
			t.Errorf("the first page lacks %q", want)
		}
	}
	last := listingOf(t, "/inbox?page=3", listed...)
	if strings.Contains(last, ">thread 399<") || !strings.Contains(last, ">thread 400<") || strings.Contains(last, "page=4") {
		t.Errorf("the last page is not the oldest ten alone, with no next page:\n%s", last)
	}
	page := NewPage(NewAnswers(&listedCorpus{listed: listed}, nil), slog.New(slog.DiscardHandler))
	if rec := getAs(t, page, "", "/inbox?page=0"); rec.Code != 400 {
		t.Errorf("page 0 = %d, want 400", rec.Code)
	}
}

// zoteroNote is a Zotero item's note as the publisher writes it, abridged
// from a real one: its frontmatter and a body holding TeX.
const zoteroNote = `---
type: note
title: "The Extreme Machine Learning Actuarial Underwriting Model"
date: "2024"
sourceKind: "zotero"
locator: "zotero/groups/6463098/items/54MRUWHV"
sourceUrl: "https://www.zotero.org/groups/6463098/items/54MRUWHV"
doi: "10.4236/ojs.2024.145027"
citation: "Open Journal of Statistics 14:598"
itemType: "journalArticle"
publication: "Open Journal of Statistics"
tags:
  - "evidence:model"
collections:
  - "00 Inbox"
  - "Yield risk model"
notes:
  - "**Why it matters to Acme:** an example of the approach.\n\nUsed in: yield-risk tracking."
marioClaim: derived
---

<!-- mario:begin -->
Let $F$ be the frequency and $S_{i}$ the severity, at $5 and $10 a claim:

For every $\epsilon &gt; 0$.

$$
R = \sum_{i=1}^{n} \left(F_{i} \times S_{i}\right) \tag{1}
$$

Kept as code: ` + "`$x$`" + `.
`

// A Zotero item's record draws each value once and as what it is: its notes
// as markdown, its tags, collections, item type and publication each a link
// to the Zotero listing filtered by it in its own case, its address
// abbreviated, its citation line to copy.
func TestAZoteroItemsRecordLinksItsValues(t *testing.T) {
	body := showBody(t, Document{Source: "zotero", Title: "item", Locator: "zotero/groups/6463098/items/54MRUWHV", Markdown: zoteroNote})
	_, aside, _ := strings.Cut(body, `<aside class="lane lane-aside show-side"`)
	for _, want := range []string{
		// Its notes are their own card under the record, one list item each.
		`</dl></section>
<section class="card" aria-labelledby="notes-head"><h2 id="notes-head">Notes</h2><ul class="notes"><li class="prose"><p><strong>Why it matters to Acme:</strong> an example of the approach.</p>`,
		`<dt>Tags</dt><dd><span class="labels"><a class="tag" href="/zotero?query=tag%3Aevidence%3Amodel">evidence:model</a></span></dd>`,
		`<a class="tag" href="/zotero?query=collection%3A%2200&#43;Inbox%22">00 Inbox</a><a class="tag" href="/zotero?query=collection%3A%22Yield&#43;risk&#43;model%22">Yield risk model</a>`,
		`<a class="tag" href="/zotero?query=type%3AjournalArticle">Journal article</a>`,
		`<a class="tag" href="/zotero?query=publication%3A%22Open&#43;Journal&#43;of&#43;Statistics%22">Open Journal of Statistics</a>`,
		`<a class="clamp-1" href="https://www.zotero.org/groups/6463098/items/54MRUWHV" title="https://www.zotero.org/groups/6463098/items/54MRUWHV">zotero.org/…/54MRUWHV</a>`,
		`<dt>Citation</dt><dd><span class="copy" data-copy="Open Journal of Statistics 14:598"`,
	} {
		if !strings.Contains(aside, want) {
			t.Errorf("the record lacks %s:\n%s", want, aside)
		}
	}
	if strings.Contains(aside, "<dt>Notes</dt>") {
		t.Errorf("the record still draws its notes as a row:\n%s", aside)
	}
	if strings.Contains(withoutCopied(aside), "**Why") {
		t.Errorf("a note is drawn as its literal markdown:\n%s", aside)
	}
	// A tag is a value, drawn in the case it was given, never shouted.
	sheet, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, rule, _ := strings.Cut(string(sheet), "\n.tag{"); strings.Contains(rule[:strings.Index(rule, "}")], "uppercase") {
		t.Errorf("a tag is drawn uppercase: .tag{%s}", rule[:strings.Index(rule, "}")])
	}
}

// Each value a Zotero record links narrows the Zotero listing to the items
// holding it, typed as the line's own grammar reads it.
func TestTheZoteroListingFiltersByARecordsValues(t *testing.T) {
	model := Entry{Source: "zotero", Title: "model", Locator: "zotero/1", Citation: &Citation{
		Title:    "Underwriting model",
		ItemType: "journalArticle", Publication: "Open Journal of Statistics", Tags: []string{"evidence:model"}, Collections: []string{"00 Inbox", "Yield risk model"},
	}}
	other := Entry{Source: "zotero", Title: "other", Locator: "zotero/2", Citation: &Citation{
		Title:    "Cover crop nitrogen",
		ItemType: "book", Publication: "Soil Biology", Tags: []string{"evidence:trial"}, Collections: []string{"Nitrogen"},
	}}
	for _, query := range []string{`tag:evidence:model`, `collection:"Yield risk model"`, `type:journalArticle`, `publication:"Open Journal of Statistics"`} {
		listing := listingOf(t, "/zotero?query="+url.QueryEscape(query), model, other)
		if !strings.Contains(listing, "Underwriting model") || strings.Contains(listing, "Cover crop nitrogen") || strings.Contains(listing, "Not a filter") {
			t.Errorf("%s does not narrow to the item holding it:\n%s", query, listing)
		}
	}
}

// An article's TeX is kept out of its markdown and drawn as its source for
// KaTeX, which the page then loads: displayed, its \tag kept, and inline,
// but never two prices or code; an entity the converter wrote in it is read
// as markdown would, once, so KaTeX is handed ">" and not "&gt;".
func TestAnArticlesMathIsDrawnForKaTeX(t *testing.T) {
	body := showBody(t, Document{Source: "zotero", Title: "item", Locator: "zotero/groups/6463098/items/54MRUWHV", Markdown: zoteroNote})
	for _, want := range []string{
		`Let <span class="math">F</span> be the frequency and <span class="math">S_{i}</span> the severity, at $5 and $10 a claim:`,
		`For every <span class="math">\epsilon &gt; 0</span>.`,
		`<span class="math math-display">R = \sum_{i=1}^{n} \left(F_{i} \times S_{i}\right) \tag{1}</span>`,
		`<code>$x$</code>`,
		`<script src="https://cdnjs.cloudflare.com/ajax/libs/KaTeX/0.16.11/katex.min.js" integrity="sha384-`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s:\n%s", want, body)
		}
	}
	plain := showBody(t, Document{Source: "zotero", Title: "plain", Locator: "zotero/2", Markdown: "# plain\n\nNo math, $5 only.\n"})
	if strings.Contains(plain, "katex") || strings.Contains(plain, `class="math`) {
		t.Errorf("a page without math loads KaTeX:\n%s", plain)
	}
}

package app

import (
	"bytes"
	"log/slog"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// Every kind's Record aside is one list in one order and one vocabulary —
// source, date, people, where, facets, measures, identifiers, actions — so
// "Date" heads every kind's when, and a key nobody ranked falls last.
func TestEveryKindsRecordIsOneOrderAndVocabulary(t *testing.T) {
	slackNote := "---\ntitle: \"plot 4\"\ndate: 2026-08-04\noccurredAt: 2026-08-04T09:30:00Z\nsourceKind: \"slack\"\nthreadHeld: 3\nchannel: \"#trials (C1)\"\nparticipants:\n  - \"Ada\"\n---\n# plot 4\n\nnitrogen\n"
	hubspotNote := "---\ntitle: \"Offer\"\nsourceUrl: \"https://app.hubspot.com/x\"\noccurredAt: 2026-11-23T01:32:40Z\nparticipants:\n  - \"Bo\"\nsourceKind: \"hubspot\"\n---\n# Offer\n\nWords.\n"
	paper := "---\ntitle: \"Phage\"\nextra: \"x\"\ntags:\n  - \"phage\"\ndoi: \"10.1/p\"\nauthors:\n  - \"Doe, Jo\"\ndate: 2026-10-20\n---\n# Phage\n\nWords.\n"
	for _, c := range []struct {
		name string
		doc  Document
		want []string
	}{
		{
			"zotero",
			// Its record's last edit is the download's, not a second date
			// (A1); its notes are their own card under it.
			Document{Source: "zotero", Title: "item", Locator: "zotero/groups/1/items/A", Markdown: strings.Replace(zoteroNote, "date: \"2024\"\n", "date: \"2024\"\nmodified: 2026-11-01T10:00:00Z\n", 1)},
			[]string{"Source", "Date", "Publication", "Collections", "Link", "Type", "Tags", "DOI", "Locator", "Citation"},
		},
		{
			"slack",
			Document{Source: "slack", Title: "plot 4", Locator: "slack/channels/C1/messages/1", Markdown: slackNote},
			[]string{"Source", "Date", "Participants", "Channel", "Messages held", "Locator"},
		},
		{
			"hubspot",
			Document{Source: "hubspot", Title: "Offer", Locator: "conversations/threads/1/messages/2", Markdown: hubspotNote},
			[]string{"Source", "Date", "Participants", "Link", "Locator"},
		},
		{
			"literature",
			Document{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/p", Markdown: paper, Citation: &Citation{Server: "bioRxiv"}},
			[]string{"Source", "Date", "Authors", "Server", "Tags", "DOI", "Locator", "Extra"},
		},
		{
			"a paper dated only by its record",
			Document{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/q", Markdown: "# Phage\n\n- **link:** https://doi.org/10.1/q\n\nAbstract.\n", Citation: &Citation{Server: "bioRxiv", Published: "2026-10-20"}},
			[]string{"Source", "Date", "Server", "Link", "Locator"},
		},
		{
			// A session reads what ran before when (sessionProperties).
			"session", sessionDoc(),
			[]string{"Source", "Agent", "Model", "Repository", "Owner", "Session", "Date", "Duration", "Turns", "Prompts", "Size"},
		},
		{
			"meeting",
			Document{Source: "teams", Title: "standup", Locator: "sha256:m", Markdown: "# Notes\n", Metadata: &Metadata{Date: "2026-10-01", NeedsTranscript: true}},
			[]string{"Source", "State", "Date", "Participants"},
		},
	} {
		aside := between(showBody(t, c.doc), `<section class="card"><h2>Record</h2>`, "</dl>")
		var got []string
		for _, m := range regexp.MustCompile(`<dt>([^<]*)</dt>`).FindAllStringSubmatch(aside, -1) {
			got = append(got, m[1])
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s's record is %q, want %q", c.name, got, c.want)
		}
	}
}

// A facet links to its own source's filtered listing whichever source holds
// it, not only Zotero's; a literature paper's server links to its filter.
func TestARecordsFacetsLinkForEverySource(t *testing.T) {
	paper := "---\ntitle: \"Phage\"\ntags:\n  - \"phage\"\npublication: \"PLoS\"\n---\n# Phage\n\nWords.\n"
	aside := between(showBody(t, Document{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/p", Markdown: paper, Citation: &Citation{Server: "bioRxiv"}}), `<aside class="lane lane-aside show-side"`, "</aside>")
	for _, want := range []string{
		`<dt>Tags</dt><dd><span class="labels"><a class="tag" href="/literature?query=tag%3Aphage">phage</a></span></dd>`,
		`<dt>Publication</dt><dd><span class="labels"><a class="tag" href="/literature?query=publication%3APLoS">PLoS</a></span></dd>`,
		`<dt>Server</dt><dd><a href="/literature?server=bioRxiv">bioRxiv</a></dd>`,
	} {
		if !strings.Contains(aside, want) {
			t.Errorf("the record lacks %s:\n%s", want, aside)
		}
	}
}

// A repository is linked to its branch on GitHub only where it names a
// GitHub repository; a bare directory name is none.
func TestGithubTree(t *testing.T) {
	for _, c := range []struct{ repository, branch, want string }{
		{"morris-frank/cappy", "feat/x y", "https://github.com/morris-frank/cappy/tree/feat/x%20y"},
		{"https://github.com/morris-frank/cappy.git", "main", "https://github.com/morris-frank/cappy/tree/main"},
		{"git@github.com:morris-frank/cappy.git", "", "https://github.com/morris-frank/cappy"},
		{"ssh://git@github.com/morris-frank/cappy.git", "main", "https://github.com/morris-frank/cappy/tree/main"},
		{"mario", "main", ""},
		{"/srv/repos/mario", "main", ""},
		{"../repos/mario", "main", ""},
		{"gitlab.com/morris-frank/cappy", "main", ""},
	} {
		if got := githubTree(c.repository, c.branch); got != c.want {
			t.Errorf("githubTree(%q, %q) = %q, want %q", c.repository, c.branch, got, c.want)
		}
	}
}

// A session's remote links its repository, still named by its directory,
// to the branch on GitHub, and draws no row of its own.
func TestASessionsRemoteLinksItsRepository(t *testing.T) {
	doc := sessionDoc()
	doc.Markdown = strings.Replace(doc.Markdown, "repository: \"mario\"\n", "repository: \"mario\"\nremote: \"git@github.com:morris-frank/cappy.git\"\n", 1)
	aside := between(showBody(t, doc), `<section class="card"><h2>Record</h2>`, "</dl>")
	if want := `<a href="https://github.com/morris-frank/cappy/tree/feat/nitrate-panel">mario @ feat/nitrate-panel</a>`; !strings.Contains(aside, want) {
		t.Errorf("the record lacks %s:\n%s", want, aside)
	}
	if strings.Contains(aside, "<dt>Remote</dt>") {
		t.Errorf("the remote draws a row of its own:\n%s", aside)
	}
}

// An owner's link finds the sessions they ran, and no one else's.
func TestTheSessionsListingFiltersByOwner(t *testing.T) {
	body := indexBody(t, "/sessions?participant=ada%40acme.example", sessionDoc(), codexDoc())
	if !strings.Contains(body, "Nitrate panel review") || strings.Contains(body, "Vault sync") {
		t.Errorf("the owner's listing is not their sessions alone:\n%s", body)
	}
}

// Every kind's aside opens with one action group, no card of its own but
// one action a line, each with its own glyph and none twice: Copy as
// Markdown and Download markdown for all, a held PDF's two for a library
// item, Hide for a meeting, a session's resume command to copy; the content
// lane carries none of them, and a meeting's other cards each stand alone,
// none for filing a transcript.
func TestEveryKindsAsideOpensWithItsActions(t *testing.T) {
	zotero := Document{
		Source: "zotero", Title: "Cover crops", Locator: "zotero/groups/1/items/A", Markdown: "---\ntitle: \"Cover crops\"\nabstract: \"In agriculture, winter cover crop residues are incorporated.\"\n---\n# Cover crops\n\n- **link:** https://onlinelibrary.wiley.com/doi/10.1111/1365-2664.13261\n\nWords.\n",
		Citation: &Citation{File: "intake/zotero/a.pdf", FileType: "application/pdf"},
	}
	paper := Document{Source: "literature", Title: "Phage", Locator: "literature/doi/10.1/p", Markdown: "# Phage\n\nWords.\n", Citation: &Citation{Server: "bioRxiv"}}
	standup := meeting("standup", "sha256:aa", "teams", "2026-10-01", "ada@acme.example")
	session := sessionDoc()
	page := NewPage(NewAnswers(&fakeCorpus{docs: []Document{zotero, paper, standup, session}}, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))).WithHides(noHides{})
	glyph := regexp.MustCompile(`<svg class="icon[^"]*"[^>]*>(.*?)</svg>`)
	for _, c := range []struct {
		doc  Document
		want []string
	}{
		{zotero, []string{"</svg>Copy as Markdown</a>", "</svg>Download markdown</a>", `title="The PDF cappy holds">`, "</svg>PDF</a>", "</svg>Download PDF</a>"}},
		{paper, []string{"</svg>Copy as Markdown</a>", "</svg>Download markdown</a>"}},
		{standup, []string{"</svg>Copy as Markdown</a>", "</svg>Download markdown</a>", `<form action="/hide" method="post"><input type="hidden" name="item" value="sha256:aa"><button class="action" title="Hide from me"><svg`, "</svg>Hide</button></form>"}},
		{session, []string{"</svg>Copy as Markdown</a>", `<span class="action" role="button" tabindex="0" data-copy="cd /home/operator/code/mario &amp;&amp; claude --resume 3f6c2a1e" title="cd /home/operator/code/mario &amp;&amp; claude --resume 3f6c2a1e"><svg`, "</svg>Copy resume command</span>"}},
	} {
		body := getAs(t, page, "ada@acme.example", "/show?locator="+url.QueryEscape(c.doc.Locator)).Body.String()
		aside := between(body, `<aside class="lane lane-aside show-side" aria-label="Evidence">`, "</aside>")
		actions, ok := strings.CutPrefix(strings.TrimSpace(aside), `<section class="actions chrome" aria-label="Actions">`)
		if !ok {
			t.Errorf("%s's aside does not open with its actions, uncarded:\n%s", c.doc.Locator, aside)
			continue
		}
		actions, rest, _ := strings.Cut(actions, "</section>")
		if !strings.HasPrefix(rest, "\n"+`<section class="card"><h2>Record</h2>`) {
			t.Errorf("%s's Record does not follow its actions, which a stacked reader leads with:\n%s", c.doc.Locator, aside)
		}
		for _, want := range c.want {
			if !strings.Contains(actions, want) {
				t.Errorf("%s's actions lack %s:\n%s", c.doc.Locator, want, actions)
			}
		}
		seen := map[string]bool{}
		for _, m := range glyph.FindAllStringSubmatch(actions, -1) {
			if seen[m[1]] {
				t.Errorf("%s's actions draw one glyph twice:\n%s", c.doc.Locator, actions)
			}
			seen[m[1]] = true
		}
		if n := strings.Count(actions, `class="action`); n != len(seen) {
			t.Errorf("%s draws %d actions and %d glyphs, want one each:\n%s", c.doc.Locator, n, len(seen), actions)
		}
		if strings.Contains(c.doc.Locator, "zotero") != strings.Contains(actions, "PDF") || strings.Contains(c.doc.Locator, "sha256") != strings.Contains(actions, "Hide") || strings.Contains(c.doc.Locator, "claude-code") != strings.Contains(actions, "resume") {
			t.Errorf("%s's actions offer what its kind does not hold:\n%s", c.doc.Locator, actions)
		}
		if words := between(body, `<article class="lane lane-content">`, "<aside"); strings.Contains(words, "Copy as Markdown") || strings.Contains(words, `id="provenance"`) {
			t.Errorf("%s's content lane keeps an action or the provenance:\n%s", c.doc.Locator, words)
		}
		for _, gone := range []string{`id="reference"`, "File a transcript", "Hide from me</h2>", `class="drawer`, "<dt>Resume</dt>"} {
			if strings.Contains(body, gone) {
				t.Errorf("%s still draws %q", c.doc.Locator, gone)
			}
		}
	}
	// A meeting's provenance is a card of its own in the aside.
	body := getAs(t, page, "ada@acme.example", "/show?locator=sha256%3aaa").Body.String()
	if !strings.Contains(between(body, "<aside", "</aside>"), `<section class="card" id="provenance"><h2>Provenance</h2>`) {
		t.Errorf("the meeting's provenance is not a card of its own in the aside:\n%s", body)
	}
	// An abstract is bounded with its own Show more, a link's address one line.
	body = getAs(t, page, "ada@acme.example", "/show?locator="+url.QueryEscape(zotero.Locator)).Body.String()
	for _, want := range []string{
		`<div class="abstract">In agriculture, winter cover crop residues are incorporated.</div><details class="more"><summary><span class="more-closed">Show more</span><span class="more-open">Show less</span></summary></details>`,
		`<a class="clamp-1" href="https://onlinelibrary.wiley.com/doi/10.1111/1365-2664.13261" title="https://onlinelibrary.wiley.com/doi/10.1111/1365-2664.13261">`,
		".abstract{display:-webkit-box;-webkit-box-orient:vertical;-webkit-line-clamp:4;overflow:hidden}dd:has(>.more[open])>.abstract{display:block}",
		"dl.metadata a.clamp-1{display:block}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the item lacks %s", want)
		}
	}
}

// The lanes are Linear's on a darker grey: the listing a white card, and an
// open item one mid-grey card holding its words, uncarded, and its aside,
// whose sections are white cards; its close sits atop the aside, level with
// the title, and the actions are one plain row each. A tag is a 24px pill.
func TestAnOpenItemIsOneCard(t *testing.T) {
	source, err := pageFile.ReadFile("page.html")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"--lane-gap:8px;--lane-ground:var(--card);--lane-radius:12px;--lane-shadow:var(--elevation-card);--lane-floor:#EFEFF0;--reader-ground:#F9F9FA",
		"body{background:var(--lane-floor);",
		".shell-canvas:has(>.lanes){height:calc(100vh - 88px);padding:0;gap:0;overflow:hidden;background:none;border-radius:0;box-shadow:none}",
		".lane-list,section.lane-content{background:var(--lane-ground);border-radius:var(--lane-radius);",
		".lane-reader:has(>article.lane-content){background:var(--reader-ground);border-radius:var(--lane-radius);",
		".lane-reader{display:grid;grid-template-columns:minmax(0,1fr) 340px;grid-template-rows:auto minmax(0,1fr);",
		".lane-reader>.lane-content{grid-column:1;grid-row:1/-1}.lane-reader>.lane-close{grid-column:-2;grid-row:1;",
		".lane-reader>.lane-aside{grid-column:-2;grid-row:2}",
		".show-main>.card{padding:0;border-radius:0;background:none;box-shadow:none}",
		".show-side>.card{padding:16px;border-radius:var(--lane-radius);corner-shape:round;background:var(--card);box-shadow:var(--lane-shadow)}",
		".show-side>.actions{display:flex;flex-direction:column;gap:2px}",
		".action{display:flex;align-items:center;gap:8px;width:100%;",
		".tag{display:inline-flex;align-items:center;box-sizing:border-box;height:24px;min-width:32px;padding:0 8px 0 6px;border:.5px solid var(--line);border-radius:9999px;",
		"font:500 12px/12px var(--sans);color:var(--muted);white-space:nowrap;",
		`<section class="card player" aria-label="Recording">`,
		// Stacked, the close heads the card and the aside's actions and
		// Record lead the reader's column, ahead of the words, the rest after.
		".lane-reader>.lane-aside{display:contents}.lane-aside>.card{order:1}.lane-aside>.actions{order:-2}.lane-aside>.actions+.card{order:-1}",
		".lane-reader>.lane-close{order:-3;justify-self:end}",
	} {
		if !strings.Contains(string(source), want) {
			t.Errorf("page.html lacks %q", want)
		}
	}
	for _, gone := range []string{".show-main>.card{padding:16px 20px}", ".show-side>.actions{flex-direction:row;flex-wrap:wrap"} {
		if strings.Contains(string(source), gone) {
			t.Errorf("page.html keeps %q", gone)
		}
	}
	// The close is the card's, before its words, and in no title row.
	body := showBody(t, sessionDoc())
	if !inOrder(body, `<div class="lane-reader"><a class="lane-close chrome" href=`, `<article class="lane lane-content"><div class="doc-head"><h1>`, `<aside class="lane lane-aside show-side"`) || strings.Contains(body, `</h1><a class="lane-close`) {
		t.Errorf("the close does not head the item's card:\n%s", body)
	}
}

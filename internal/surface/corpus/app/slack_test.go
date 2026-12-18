package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/web"
)

// slackIDText is a Slack channel or member id as a reader would see it.
var slackIDText = regexp.MustCompile(`\b[CDGUW]0[A-Z0-9]{4,}\b`)

// visible is a page's text a reader sees: tags, and so attributes, removed.
func visible(page string) string {
	page = regexp.MustCompile(`(?s)<(script|style)\b.*?</(script|style)>`).ReplaceAllString(page, "")
	return regexp.MustCompile(`<[^>]*>`).ReplaceAllString(page, " ")
}

// slackThreadNote is a thread as note.CaptureNote writes it: its picked
// message, then the rest under "The thread", one sender the directory named,
// one it did not, a mention and a channel the directory never named.
func slackThreadNote() Document {
	locator := "slack/channels/C0B9Z0PB5SM/messages/1763628612.000100"
	return Document{Source: "slack", Title: "2026-11-20 08:50 " + locator, Locator: locator, Markdown: "---\ntype: note\ntitle: \"" + locator + "\"\ndate: 2026-11-20\noccurredAt: 2026-11-20T08:50:12Z\nsourceKind: \"slack\"\nlocator: \"" + locator + "\"\nparticipants:\n  - \"U0ALAN42\"\nchannel: \"C0B9Z0PB5SM\"\nthreadHeld: 2\n---\n" +
		"<!-- mario:begin -->\n# " + locator + "\n\n## Ada Lovelace (U0ADA123), 2026-11-20 08:50:12 UTC\n\nPlot 4 nitrogen is up, <@U0ALAN42> can you check?\n" +
		"\n## The thread, 2 messages held\n\n### U0ALAN42, 2026-11-20 09:02:00 UTC\n\nChecked, <@U0ADA123> it holds.\n<!-- mario:end -->\n"}
}

// A Slack thread is drawn as a conversation, each message a turn under its
// sender and clock, the picked one marked; and no channel or member id is
// drawn anywhere, an unnamed one said as such, while links keep the id.
func TestASlackThreadIsAConversationNamingNoID(t *testing.T) {
	doc := slackThreadNote()
	body := showBody(t, doc)
	if ids := slackIDText.FindAllString(visible(body), -1); ids != nil {
		t.Errorf("the page draws Slack ids %q:\n%s", ids, body)
	}
	if !inOrder(body, `<ol class="conversation">`, `<li class="turn turn-person" id="picked">`, `Ada Lovelace</span><time datetime="2026-11-20T08:50:12Z"`, "Plot 4 nitrogen is up, @member", `<li class="turn turn-message">`, unknownMember+`</span><time datetime="2026-11-20T09:02:00Z"`, "Checked, @Ada Lovelace it holds.") {
		t.Errorf("the thread is not its turns in order:\n%s", body)
	}
	for _, want := range []string{
		`<dd><a href="/slack?channel=C0B9Z0PB5SM">` + unnamedChannel + `</a>`,
		`<a href="/slack?participant=U0ALAN42">` + unknownMember + `</a>`,
		`Copy as Markdown`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(visible(body), "The thread, 2 messages held") {
		t.Errorf("the held count is drawn as a turn:\n%s", body)
	}

	row := indexBody(t, "/slack", doc)
	if ids := slackIDText.FindAllString(visible(row), -1); ids != nil {
		t.Errorf("the listing draws Slack ids %q:\n%s", ids, row)
	}
	if !strings.Contains(row, `<span class="row-meta">`+unnamedChannel+` · Ada Lovelace</span>`) {
		t.Errorf("the row does not name its channel and sender:\n%s", row)
	}
}

func TestSlackName(t *testing.T) {
	for in, want := range map[string]string{
		"#trials (C0B9Z0PB5SM)": "#trials", "Ada (U0ADA)": "Ada", "C0B9Z0PB5SM": unnamedChannel,
		"U0ALAN42": unknownMember, "W012ABC": unknownMember, "Ada": "Ada", "WALTER": "WALTER", "": "",
	} {
		if got := slackName(in); got != want {
			t.Errorf("slackName(%q) = %q, want %q", in, got, want)
		}
	}
}

// A Slack hit's excerpt names its members, a mark touching an id's token
// covering the whole token, and the palette offers a member by name alone,
// never by an id (K1).
func TestASlackHitAndThePaletteNameNoId(t *testing.T) {
	line := "ask <@U0ALAN42> about soil"
	pieces := Hit{Source: "slack", Line: line, Marks: []Mark{{Start: 6, End: 10}, {Start: 22, End: 26}}}.Pieces()
	var text strings.Builder
	for _, piece := range pieces {
		text.WriteString(piece.Text)
	}
	if slackIDText.MatchString(text.String()) || strings.Contains(text.String(), "<@") || !strings.Contains(text.String(), "soil") {
		t.Errorf("the hit's excerpt reads %q", text.String())
	}
	got := participantValues(Entry{Source: "slack", Participants: []string{"Ada (U0ADA1)", "U0ALAN42"}})
	if strings.Join(got, ",") != "Ada" {
		t.Errorf("the palette offers %q, want Ada alone", got)
	}
}

// slackNoteLike is a thread shaped as the live corpus holds one: titled by
// its locator, its participants bare ids, its channel unnamed, its turns
// over two days, a mention of a member another thread names, one of a member
// none names, and emoji shortcodes.
func slackNoteLike() Document {
	locator := "slack/channels/C0B8ABCDE12/messages/1761742360.000100"
	return Document{Source: "slack", Title: locator, Locator: locator, Markdown: "---\ntype: note\ntitle: \"" + locator + "\"\ndate: 2026-10-29\noccurredAt: 2026-10-29T12:52:40Z\nsourceKind: \"slack\"\nlocator: \"" + locator + "\"\nparticipants:\n  - \"U0B6MEC8DM5\"\n  - \"U0TIM00001\"\nchannel: \"C0B8ABCDE12\"\nthreadHeld: 3\n---\n" +
		"<!-- mario:begin -->\n# " + locator + "\n\n## Max (U0B6MEC8DM5), 2026-10-29 12:52:40 UTC\n\nPeptide screen is back :stuck_out_tongue: <@U0TIM00001> <@U0RUTH0001> have a look\n" +
		"\n## The thread, 3 messages held\n\n### Tim (U0TIM00001), 2026-10-30 07:46:00 UTC\n\nLooks good :+1:\n\n### Tim (U0TIM00001), 2026-10-30 08:37:00 UTC\n\n<@U0NOBODY01> too\n<!-- mario:end -->\n"}
}

// ruthsNote is another thread, whose sender names the member slackNoteLike
// mentions bare.
func ruthsNote() Document {
	locator := "slack/channels/C0B8ABCDE12/messages/1761742999.000100"
	return Document{Source: "slack", Title: locator, Locator: locator, Markdown: "---\ntype: note\ntitle: \"" + locator + "\"\ndate: 2026-10-28\nsourceKind: \"slack\"\nlocator: \"" + locator + "\"\nchannel: \"C0B8ABCDE12\"\n---\n" +
		"<!-- mario:begin -->\n# " + locator + "\n\n## Ruth (U0RUTH0001), 2026-10-28 10:00:00 UTC\n\nPlates are in.\n<!-- mario:end -->\n"}
}

// hitCorpus answers a search with hits as the index cuts them.
type hitCorpus struct {
	*fakeCorpus
	hits []Hit
}

func (h hitCorpus) Search(context.Context, string, SearchIn) ([]Hit, error) { return h.hits, nil }

func slackPage(semantic Semantic, hits ...Hit) *Page {
	answers := NewAnswers(hitCorpus{&fakeCorpus{docs: []Document{slackNoteLike(), ruthsNote()}}, hits}, nil)
	if semantic != nil {
		answers = answers.WithSemantic(semantic)
	}
	return NewPage(answers, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
}

// An open thread names every member by what the corpus holds — its own
// turn headings, another thread's sender — an unnamed one as unknown, its
// emoji as emoji, and its clocks with the day where the day changes (K1, K2).
func TestASlackThreadNamesItsMembersFromTheCorpus(t *testing.T) {
	doc := slackNoteLike()
	body := getAs(t, slackPage(nil), "", "/show?locator="+url.QueryEscape(doc.Locator)).Body.String()
	if ids := slackIDText.FindAllString(visible(body), -1); ids != nil {
		t.Errorf("the page draws Slack ids %q", ids)
	}
	now := time.Now()
	first := web.PrettyDate(time.Date(2026, 10, 29, 12, 52, 0, 0, time.UTC), true, now)
	second := web.PrettyDate(time.Date(2026, 10, 30, 7, 46, 0, 0, time.UTC), true, now)
	if !inOrder(body, `Max</span><time datetime="2026-10-29T12:52:40Z"`, first+`</time>`, "Peptide screen is back 😛 @Tim @Ruth have a look",
		`Tim</span><time datetime="2026-10-30T07:46:00Z"`, second+`</time>`, "Looks good 👍",
		`Tim</span><time datetime="2026-10-30T08:37:00Z" title="2026-10-30 08:37 UTC">08:37</time>`, "@member too") {
		t.Errorf("the thread does not name its members and days:\n%s", body)
	}
	for _, want := range []string{
		`<a href="/slack?participant=U0B6MEC8DM5">Max</a>; <a href="/slack?participant=U0TIM00001">Tim</a>`,
		`<dt>Channel</dt><dd><a href="/slack?channel=C0B8ABCDE12">` + unnamedChannel + `</a></dd>`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the aside lacks %q:\n%s", want, body)
		}
	}

	listing := getAs(t, slackPage(nil), "", "/slack?participant=U0B6MEC8DM5").Body.String()
	if ids := slackIDText.FindAllString(visible(listing), -1); ids != nil {
		t.Errorf("the listing by participant draws Slack ids %q", ids)
	}
	if !strings.Contains(listing, `<span class="chip-word">Participant</span><span class="chip-values">Max</span>`) {
		t.Errorf("the participant chip does not name Max:\n%s", listing)
	}
}

// A Slack hit, exact or by meaning, is titled as its row is, and its
// snippet holds neither an id, a locator nor an ISO instant (K1, E2).
func TestASlackHitIsTitledAndQuotedAsItsRow(t *testing.T) {
	doc := slackNoteLike()
	hits := []Hit{
		{Source: "slack", Title: doc.Title, Locator: doc.Locator, Line: "## Max (U0B6MEC8DM5), 2026-10-29 12:52:40 UTC", Marks: []Mark{{Start: 3, End: 6}}},
		{Source: "slack", Title: doc.Title, Locator: doc.Locator, Line: doc.Title},
		{Source: "slack", Title: doc.Title, Locator: doc.Locator, Line: "Peptide screen is back <@U0TIM00001>", Marks: []Mark{{Start: 0, End: 7}}},
	}
	passage := "# " + doc.Locator + "\n\n## Max (U0B6MEC8DM5), 2026-10-29 12:52:40 UTC\n\nPeptide screen is back <@U0TIM00001>\n\n## The thread, 3 messages held\n\n### U0NOBODY01, 2026-10-30 07:46:00 UTC\n\nLooks good"
	semantic := fakeSemantic{passages: []Passage{{Source: "slack", Title: doc.Title, Locator: doc.Locator, Passage: passage, Distance: 0.2}}}
	for _, mode := range []string{"exact", "meaning"} {
		body := getAs(t, slackPage(semantic, hits...), "", "/slack?mode="+mode+"&query=peptide").Body.String()
		text := visible(body)
		if ids := slackIDText.FindAllString(text, -1); ids != nil {
			t.Errorf("%s: the hits draw Slack ids %q", mode, ids)
		}
		for _, absent := range []string{"Untitled message", "slack/channels", "2026-10-29 12:52:40", "UTC"} {
			if strings.Contains(text, absent) {
				t.Errorf("%s: the hits draw %q:\n%s", mode, absent, body)
			}
		}
		if !strings.Contains(body, `<span class="row-title">Peptide screen is back 😛 @Tim @Ruth have a look</span>`) {
			t.Errorf("%s: the hit is not titled by its first words:\n%s", mode, body)
		}
	}
	if got := messageSnippet(passage, map[string]string{"U0TIM00001": "Tim"}, true); !strings.HasPrefix(got, "Max (") || !strings.Contains(got, "): Peptide screen is back @Tim "+unknownMember+" (") {
		t.Errorf("messageSnippet = %q", got)
	}
}

// A hit's title and snippet read as its row does: a shortcode as its emoji,
// emphasis without its marks, a marked word inside an emphasised run kept
// marked.
func TestASlackHitReadsWithoutShortcodesOrEmphasisMarks(t *testing.T) {
	if got, want := (Hit{Title: ":satellite_antenna: _Field_ update", Locator: "x"}).Heading(), "📡 Field update"; got != want {
		t.Errorf("Heading() = %q, want %q", got, want)
	}
	if got, want := messageSnippet("the _first_ plots *held*", nil, true), "the first plots held"; got != want {
		t.Errorf("messageSnippet = %q, want %q", got, want)
	}
	line := "see the _nitrogen plots_ now"
	hit := Hit{Source: "slack", Line: line, Marks: []Mark{{Start: strings.Index(line, "nitrogen"), End: strings.Index(line, "nitrogen") + len("nitrogen")}}}
	var text string
	var marked bool
	for _, piece := range hit.Pieces() {
		text += piece.Text
		marked = marked || piece.Marked && strings.Contains(piece.Text, "nitrogen")
	}
	if text != "see the nitrogen plots now" || !marked {
		t.Errorf("Pieces() read %q, the query word marked %v", text, marked)
	}
}

// A thread is read in the order it was sent, the picked message marked
// where it falls and scrolled to, though its note holds it first.
func TestASlackThreadIsReadInTheOrderSent(t *testing.T) {
	locator := "slack/channels/C0B9Z0PB5SM/messages/1763629620.000100"
	doc := Document{Source: "slack", Title: locator, Locator: locator, Markdown: "---\ntitle: \"" + locator + "\"\ndate: 2026-11-20\nsourceKind: \"slack\"\n---\n" +
		"<!-- mario:begin -->\n# " + locator + "\n\n## Ada (U0ADA123), 2026-11-20 09:07:00 UTC\n\npicked\n\n## The thread, 3 messages held\n\n" +
		"### Ada (U0ADA123), 2026-11-20 07:46:00 UTC\n\nfirst\n\n### Ada (U0ADA123), 2026-11-20 08:37:00 UTC\n\nsecond\n\n### Ada (U0ADA123), 2026-11-20 09:06:00 UTC\n\nthird\n<!-- mario:end -->\n"}
	body := showBody(t, doc)
	if !inOrder(body, `<li class="turn turn-message">`, "first", `<li class="turn turn-message">`, "second", `<li class="turn turn-message">`, "third", `<li class="turn turn-person" id="picked">`, "picked") {
		t.Errorf("the thread is not in the order sent, its picked message marked:\n%s", body)
	}
	if strings.Count(body, `id="picked"`) != 1 {
		t.Errorf("not one picked message:\n%s", body)
	}
	// Scrolled to within its lane, never the page, which holds nothing below
	// the viewport: the copy status's paragraph margin once added 16px to it.
	script := string(pageScript)
	for _, want := range []string{`scrollInLane(picked, "center")`, `scrollInLane(openRow, "nearest")`, `scrollInLane(turn, "start")`} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	if strings.Contains(script, "picked.scrollIntoView") || strings.Contains(script, "openRow.scrollIntoView") {
		t.Error("page.js scrolls the page to the picked message or the open row")
	}
	if !strings.Contains(body, ".copy-status{position:absolute;top:0;left:0;margin:0;") {
		t.Error("the copy status can push the page past the viewport")
	}
}

// A row's first words read as the message does: its emphasis marks gone,
// every standard shortcode an emoji, a skin tone dropped, a custom one kept,
// and a mention its own note never names by the sender another thread
// names, else "@member", never an id (E3, E4, E5).
func TestASlackRowReadsAsTheMessage(t *testing.T) {
	const locator = "slack/channels/C0B9Z0PB5SM/messages/1795164652.780880"
	words := ":warning: _13. Gaps_ :date: *Events* :inbox_tray: :clipboard: :wave::skin-tone-2: :our_custom: snake_case <@U0RUTH0001> <@U0NOBODY01>"
	doc := messageDoc("slack", locator, locator, "#trials (C0B9Z0PB5SM)", "Alan Turing (U0ALAN)", words, "Alan Turing")
	want := `<span class="row-title">⚠️ 13. Gaps 📅 Events 📥 📋 👋 :our_custom: snake_case @Ruth @member</span>`
	for _, target := range []string{"/slack", "/"} {
		if body := indexBody(t, target, doc, ruthsNote()); !strings.Contains(body, want) {
			t.Errorf("GET %s lacks %q:\n%s", target, want, body)
		}
	}
}

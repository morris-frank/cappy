package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"testing"
)

// line is the index searching query, typed into the box.
func line(query string, rest ...string) string {
	return "/?" + strings.Join(append([]string{"query=" + url.QueryEscape(query)}, rest...), "&")
}

// A field token narrows as its parameter did, a typed value matching as the
// grammar does, so a part of an address finds its owner.
func TestAFieldTokenNarrowsAsItsParameterDid(t *testing.T) {
	page := dashboardPage(nil)
	for _, pair := range [][2]string{
		{"/?query=soil&participant=bo@acme.example", line("soil participant:bo@acme.example")},
		{"/?query=soil&source=onedrive", line("soil source:onedrive")},
		{"/?query=soil&source=onedrive&participant=bo@acme.example", line("soil source:onedrive participant:bo@acme.example")},
	} {
		param := drawn(getAs(t, page, "ada@acme.example", pair[0]).Body.String(), "standup", "review")
		token := drawn(getAs(t, page, "ada@acme.example", pair[1]).Body.String(), "standup", "review")
		if !slices.Equal(param, token) {
			t.Errorf("%s draws %v, but %s draws %v", pair[1], token, pair[0], param)
		}
	}
	for query, want := range map[string][]string{
		"soil participant:bo":   {"standup"},
		"soil -participant:bo":  {"review"},
		"soil source:TEAMS":     {"standup"},
		`soil participant:"bo"`: {"standup"},
	} {
		if got := drawn(getAs(t, page, "ada@acme.example", line(query)).Body.String(), "standup", "review"); !slices.Equal(got, want) {
			t.Errorf("%q draws %v, want %v", query, got, want)
		}
	}
}

// after: and before: make a half-open range over a document's day, and kind
// narrows to the section a document is listed under.
func TestADateRangeAndAKindNarrow(t *testing.T) {
	page := NewPage(NewAnswers(scoped, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for query, want := range map[string][]string{
		"soil after:2026-10-01":                   {"standup"},
		"soil before:2026-10-01":                  {"review"},
		"soil after:2026-09-14 before:2026-09-15": {"review"},
		"soil after:2026-11-01":                   nil,
		"soil kind:literature":                    {"rhizosphere"},
		"soil kind:meetings":                      {"standup", "review"},
		"soil -kind:meetings":                     {"rhizosphere"},
	} {
		if got := drawn(getAs(t, page, "ada@acme.example", line(query)).Body.String(), "standup", "review", "rhizosphere"); !slices.Equal(got, want) {
			t.Errorf("%q draws %v, want %v", query, got, want)
		}
	}
}

// recordingCorpus is scoped, remembering what each search asked.
type recordingCorpus struct {
	scopedCorpus
	asked *[]string
}

func (c recordingCorpus) Search(ctx context.Context, query string, in SearchIn) ([]Hit, error) {
	*c.asked = append(*c.asked, query)
	return c.scopedCorpus.Search(ctx, query, in)
}

type recordingSemantic struct {
	asked    *[]string
	passages []Passage
}

func (s recordingSemantic) Semantic(_ context.Context, query string, _ Narrowing) ([]Passage, error) {
	*s.asked = append(*s.asked, query)
	return s.passages, nil
}

// The line's free text is what either mode searches for: the line itself,
// as typed, where it holds no token, and its words and quoted phrases, each
// as typed, where it does; the tokens then narrow what came back, by
// meaning as by exact words.
func TestTheLinesFreeTextIsWhatEitherModeSearches(t *testing.T) {
	var asked []string
	answers := NewAnswers(recordingCorpus{scoped, &asked}, nil).WithSemantic(recordingSemantic{&asked, []Passage{
		{Source: "teams", Title: "standup", Locator: "sha256:aa", Passage: "a dry plot"},
		{Source: "onedrive", Title: "review", Locator: "sha256:bb", Passage: "a dry plot"},
	}})
	page := NewPage(answers, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for _, mode := range []string{"exact", "meaning"} {
		asked = nil
		getAs(t, page, "ada@acme.example", line(` soil  "dry plot" `, "mode="+mode))
		body := getAs(t, page, "ada@acme.example", line(`soil source:teams "dry plot"`, "mode="+mode)).Body.String()
		if want := []string{`soil  "dry plot"`, `soil "dry plot"`}; !slices.Equal(asked, want) {
			t.Errorf("%s asked %q, want %q", mode, asked, want)
		}
		if mode == "meaning" {
			if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"standup"}) {
				t.Errorf("a meaning search under source:teams draws %v", got)
			}
		}
	}
	asked = nil
	body := getAs(t, page, "ada@acme.example", line("source:teams", "mode=meaning")).Body.String()
	if len(asked) != 0 || strings.Contains(body, "passages near") || strings.Contains(body, "hits for") {
		t.Errorf("a line of tokens alone searched %q, or drew a search", asked)
	}
}

// A token naming no field, or a date bound that is no date, is said in words
// and narrows nothing: the search answers as it would without it.
func TestAnUnknownOrMalformedTokenIsRefusedInWords(t *testing.T) {
	page := dashboardPage(nil)
	for query, said := range map[string]string{
		"soil lab:x":            "lab:x: lab is not a field here, so it narrows nothing",
		"soil before:2026-13-1": "before:2026-13-1: a date is YYYY-MM-DD, so it narrows nothing",
		"soil -after:2026-10-1": "-after:2026-10-1: a date bound is not negated",
		"soil -draft":           "-draft: a search finds words and excludes none",
	} {
		body := getAs(t, page, "ada@acme.example", line(query)).Body.String()
		if !strings.Contains(body, said) {
			t.Errorf("%q does not say %q", query, said)
		}
		if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"standup", "review"}) {
			t.Errorf("%q narrowed to %v", query, got)
		}
	}
}

// The parameters still deep-link, and a line's tokens ride along wherever
// the filter does, so stepping the calendar keeps them.
func TestTheParametersStillDeepLinkAndTokensRideAlong(t *testing.T) {
	page := dashboardPage(nil)
	if got := drawn(getAs(t, page, "ada@acme.example", "/?source=onedrive").Body.String(), "standup", "review"); !slices.Equal(got, []string{"review"}) {
		t.Errorf("/?source=onedrive draws %v", got)
	}
	body := getAs(t, page, "ada@acme.example", line("source:onedrive")).Body.String()
	if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"review"}) {
		t.Errorf("a line of tokens draws %v on the index", got)
	}
	body = getAs(t, page, "ada@acme.example", "/meetings"+strings.TrimPrefix(line("source:onedrive", "month=2026-09"), "/")).Body.String()
	if !strings.Contains(body, "month=2026-10&amp;query=source%3Aonedrive") {
		t.Errorf("the calendar's step drops the line's tokens:\n%s", body)
	}
}

// The public scope is matched against public records alone: a token naming a
// value only a private record carries finds nothing, and draws none of it.
func TestAPublicReaderIsNeverMatchedAgainstAPrivateRecord(t *testing.T) {
	page := NewPage(NewAnswers(scoped, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	for _, target := range []string{
		line("soil participant:ada"), line("soil source:teams"), line("soil kind:meetings"),
		line("participant:ada"), line("soil after:2026-01-01"), line("soil participant:ada", "mode=meaning"),
	} {
		body := getAs(t, page, "", target).Body.String()
		// A chip echoes what the URL carried, the reader's own words.
		body = regexp.MustCompile(`<ul class="filter-chips".*?</ul>`).ReplaceAllString(body, "")
		for _, private := range []string{">standup<", ">review<", "sha256:", ">teams<", ">onedrive<", "@acme.example<", `id="meetings"`} {
			if strings.Contains(body, private) {
				t.Errorf("public %s draws %q", target, private)
			}
		}
	}
	if body := getAs(t, page, "", line("soil kind:literature")).Body.String(); !strings.Contains(body, `<span class="num">1</span> hits for`) {
		t.Errorf("a public search under kind:literature does not count its one public hit:\n%s", body)
	}
}

// chipsOf are body's chips, each "Word: values" and its clearing link, in
// order.
func chipsOf(body string) [][2]string {
	var chips [][2]string
	_, rest, ok := strings.Cut(body, `<ul class="filter-chips" aria-label="Filters">`)
	if !ok {
		return nil
	}
	rest, _, _ = strings.Cut(rest, "</ul>")
	tags := regexp.MustCompile(`<[^>]*>`)
	for _, li := range strings.Split(rest, `<li class="filter-chip">`)[1:] {
		_, word, _ := strings.Cut(li, `<span class="chip-word">`)
		word, values, _ := strings.Cut(word, `<span class="chip-values">`)
		values, _, _ = strings.Cut(values, "</span>")
		_, href, _ := strings.Cut(li, `<a class="chip-clear" href="`)
		href, _, _ = strings.Cut(href, `"`)
		chips = append(chips, [2]string{strings.TrimSpace(tags.ReplaceAllString(word, "")) + ": " + values, href})
	}
	return chips
}

// Each narrowing token is a chip above the results, and each chip a plain
// link to this page with that token alone taken out: the free words, the
// other tokens, the mode and the view all kept.
func TestEachNarrowingTokenIsAChipLinkingToThePageWithoutIt(t *testing.T) {
	page := dashboardPage(nil)
	body := getAs(t, page, "ada@acme.example", line(`soil participant:bo -source:onedrive after:2026-09-01 "dry plot"`, "mode=exact", "view=meetings")).Body.String()
	want := [][2]string{
		{"Kind: meetings", "./?mode=exact&amp;query=soil&#43;participant%3Abo&#43;-source%3Aonedrive&#43;after%3A2026-09-01&#43;%22dry&#43;plot%22"},
		{"Participant: bo", "./?mode=exact&amp;query=soil&#43;-source%3Aonedrive&#43;after%3A2026-09-01&#43;%22dry&#43;plot%22&amp;view=meetings"},
		{"Source: not onedrive", "./?mode=exact&amp;query=soil&#43;participant%3Abo&#43;after%3A2026-09-01&#43;%22dry&#43;plot%22&amp;view=meetings"},
		{"After: 2026-09-01", "./?mode=exact&amp;query=soil&#43;participant%3Abo&#43;-source%3Aonedrive&#43;%22dry&#43;plot%22&amp;view=meetings"},
	}
	if got := chipsOf(body); !slices.Equal(got, want) {
		t.Errorf("the chips are\n%q\nwant\n%q", got, want)
	}
	// Following a chip's link draws the page without that token.
	removed := getAs(t, page, "ada@acme.example", line("soil participant:bo")).Body.String()
	if got := chipsOf(removed); len(got) != 1 {
		t.Fatalf("one token draws chips %q", got)
	}
	back := strings.TrimPrefix(strings.ReplaceAll(chipsOf(removed)[0][1], "&#43;", "+"), ".")
	if got := drawn(getAs(t, page, "ada@acme.example", back).Body.String(), "standup", "review"); !slices.Equal(got, []string{"standup", "review"}) {
		t.Errorf("%s still narrows, to %v", back, got)
	}
	if chips := chipsOf(getAs(t, page, "ada@acme.example", line("soil")).Body.String()); chips != nil {
		t.Errorf("a line of words alone draws chips %q", chips)
	}
}

// A deep link's participant= and source= still narrow as they did, each a
// chip whose link drops its parameter, and the line's form carries them on.
func TestAnOldDeepLinkResolvesAndEachParameterIsAChip(t *testing.T) {
	page := dashboardPage(nil)
	body := getAs(t, page, "ada@acme.example", "/?query=soil&participant=bo@acme.example&source=teams").Body.String()
	if got := drawn(body, "standup", "review"); !slices.Equal(got, []string{"standup"}) {
		t.Errorf("the old deep link draws %v", got)
	}
	want := [][2]string{
		{"Source: Teams", "./?participant=bo%40acme.example&amp;query=soil"},
		{"Participant: bo@acme.example", "./?query=soil&amp;source=teams"},
	}
	if got := chipsOf(body); !slices.Equal(got, want) {
		t.Errorf("the chips are %q, want %q", got, want)
	}
	for _, kept := range []string{`<input type="hidden" name="participant" value="bo@acme.example">`, `<input type="hidden" name="source" value="teams">`} {
		if !strings.Contains(body, kept) {
			t.Errorf("the line's form drops %s", kept)
		}
	}
}

// An unknown token is the banner's and no chip: it narrows nothing, so there
// is nothing to take back, and a chip's link keeps it as typed.
func TestAnUnknownTokenIsTheBannersAndNoChip(t *testing.T) {
	page := dashboardPage(nil)
	body := getAs(t, page, "ada@acme.example", line("soil lab:x source:teams")).Body.String()
	if !strings.Contains(body, `<p class="banner" role="status"><b>Not a filter.</b> lab:x: lab is not a field here`) {
		t.Errorf("the unknown token is not the banner's:\n%s", body)
	}
	if want := [][2]string{{"Source: teams", "./?query=soil&#43;lab%3Ax"}}; !slices.Equal(chipsOf(body), want) {
		t.Errorf("the chips are %q, want %q", chipsOf(body), want)
	}
}

// A public reader's chip draws only what they typed: a value only a private
// record carries is never completed, offered or drawn in one.
func TestAPublicReadersChipDrawsNoPrivateValue(t *testing.T) {
	page := NewPage(NewAnswers(scoped, nil), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	body := getAs(t, page, "", line("soil participant:ad source:tea")).Body.String()
	if want := [][2]string{{"Participant: ad", "./?query=soil&#43;source%3Atea"}, {"Source: tea", "./?query=soil&#43;participant%3Aad"}}; !slices.Equal(chipsOf(body), want) {
		t.Errorf("the public chips are %q, want %q", chipsOf(body), want)
	}
	for _, private := range []string{"ada@acme.example", ">teams<", "source:teams", "<option", "Your summary"} {
		if strings.Contains(body, private) {
			t.Errorf("a public reader's page draws %q", private)
		}
	}
}

// admits is whether the index, applying n as its filter does, passes entry:
// a source or locator set by the entry's own, a date bound by its day, and
// an entry of no day through either bound, as the index passes one.
func admits(n Narrowing, entry Entry) bool {
	for _, set := range n.Sets {
		value := entry.Source
		if set.Field == NarrowLocator {
			value = entry.Locator
		}
		if slices.Contains(set.Values, value) == set.Negated {
			return false
		}
	}
	day, ok := dayOf(entry)
	return !ok || (n.After == "" || day >= n.After) && (n.Before == "" || day < n.Before)
}

// The narrowing sent to the index keeps no fewer documents than the page's
// own rule keeps, whatever the line, so the index can only spend its cap
// better and never drop what the page would draw; a participant, by the
// documents it keeps, narrows exactly.
func TestTheIndexIsNarrowedToNoLessThanThePageKeeps(t *testing.T) {
	corpus := scopedCorpus{rosteredCorpus: rosteredCorpus{docs: append(slices.Clone(dashboard.docs),
		meeting("debrief", "sha256:dd", "teams", "", "ada@acme.example", "bo@acme.example"),
		// A teams chat, not a meeting: a source both kinds share.
		meeting("chat", "teams/chat/1", "teams", "2026-10-05", "ada@acme.example"),
	)}, public: scoped.public}
	entries, err := corpus.List(WithReader(context.Background(), "ada@acme.example"))
	if err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{
		line("soil participant:bo"), line("soil -participant:bo"),
		line("soil source:teams"), line("soil -source:teams"), line("soil -source:onedrive"),
		line("soil kind:meetings"), line("soil -kind:meetings"), line("soil kind:literature"),
		line("soil after:2026-10-01"), line("soil before:2026-10-02 after:2026-09-01 after:2026-09-20"),
		line("soil source:nowhere"), line("soil participant:nobody"),
		line("soil", "participant=bo@acme.example"), line("soil", "source=onedrive"), line("soil", "view=meetings"),
	} {
		r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, target, nil)
		f, _ := filterOf(r)
		view := r.URL.Query().Get("view")
		n := f.narrowing(entries, view)
		for _, entry := range f.apply(entries) {
			if (view == "" || viewOf(entry.Source, entry.Locator) == view) && !admits(n, entry) {
				t.Errorf("%s: the index narrowed by %+v drops %s, which the page keeps", target, n, entry.Locator)
			}
		}
		if strings.Contains(target, "participant") {
			for _, entry := range entries {
				if admits(n, entry) && !f.keeps(entry) {
					t.Errorf("%s: the index narrowed by %+v keeps %s, which the participant does not", target, n, entry.Locator)
				}
			}
		}
	}
}

package app

import (
	"fmt"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
)

// link pins every link the menus and chips draw from a listing's state: a
// facet value's toggle, multiple, single and defaulted; each Display option,
// the first never written; and a chip for the view, every property the URL
// or a default selects, offered or not, merged with the line's field tokens.
func TestLinkDrawsEveryMenuValueOptionAndChip(t *testing.T) {
	line := "participant:jane -participant:bob kind:notes hello"
	f, _ := filterOf(httptest.NewRequestWithContext(t.Context(), "GET", "/?query="+url.QueryEscape(line), nil))
	v := &pageView{
		ListPath: "/x",
		ListParams: url.Values{
			"tag": {"a"}, "source": {"zotero"}, "publication": {"Nature"},
			"participant": {"ada"}, "query": {line}, "page": {"2"},
		},
		Open:    "doc/1",
		View:    "meetings",
		Filter:  f,
		Display: &display{Orders: []option{{Name: "recent"}, {Name: "title"}}, Groups: []option{{Name: "none"}, {Name: "day"}}},
	}
	tag := filterProperty{Param: "tag", Word: "Tag"}
	source := filterProperty{Param: "source", Word: "Source", Single: true, fallback: func(s string) string { return "src " + s }}
	topic := filterProperty{Param: "topic", Word: "Topic", Inferred: true, Default: []string{"x"}, fallback: func(s string) string { return "topic " + s }}
	props := []filterProperty{
		tag, source, topic,
		{Param: "collection", Word: "Collection"},
		{Param: "publication", Word: "Publication"},
		{Param: "participant", Word: "Participant", Single: true, fallback: func(s string) string { return "Ada L." }},
	}
	facets := []filterFacet{
		{filterProperty: tag, On: 1, Values: []facetValue{
			{Name: "a", Word: "A", On: true}, {Name: "b", Word: "B", next: []string{"a", "b"}},
		}},
		{filterProperty: source, On: 1, Values: []facetValue{
			{Name: "zotero", Word: "Zotero", On: true}, {Name: "slack", Word: "Slack", next: []string{"slack"}},
		}},
		{filterProperty: topic, Values: []facetValue{
			{Name: "x", Word: "Ex", On: true}, {Name: "y", Word: "Why", next: []string{"x", "y"}}, {Name: "z", Word: "Zed", next: []string{"x"}},
		}},
	}
	v.link(props, facets)

	const (
		o, pa, pu = "/x?open=doc%2F1&", "participant=ada&", "publication=Nature&"
		q         = "query=participant%3Ajane+-participant%3Abob+kind%3Anotes+hello&"
		all       = o + pa + pu + q
	)
	want := [][]string{
		{all + "source=zotero", all + "source=zotero&tag=a,b"},
		{all + "tag=a", all + "source=slack&tag=a"},
		{all + "source=zotero&tag=a&topic=any", all + "source=zotero&tag=a&topic=x,y", all + "source=zotero&tag=a"},
	}
	for i, f := range v.Facets {
		for j, val := range f.Values {
			if val.Href != want[i][j] {
				t.Errorf("%s value %s links to\n%s\nnot\n%s", f.Param, val.Name, val.Href, want[i][j])
			}
		}
	}
	options := []string{
		v.Display.Orders[0].Href, v.Display.Orders[1].Href, v.Display.Groups[0].Href, v.Display.Groups[1].Href,
	}
	if w := []string{
		all + "source=zotero&tag=a", o + "order=title&" + pa + pu + q + "source=zotero&tag=a",
		all + "source=zotero&tag=a", "/x?group=day&open=doc%2F1&" + pa + pu + q + "source=zotero&tag=a",
	}; !reflect.DeepEqual(options, w) {
		t.Errorf("Display options link to\n%q\nnot\n%q", options, w)
	}
	chips := []chip{
		{Word: "Kind", Values: "meetings, notes", Href: o + pa + pu + "query=participant%3Ajane+-participant%3Abob+hello&source=zotero&tag=a"},
		{Word: "Tag", Values: "A", Href: all + "source=zotero"},
		{Word: "Source", Values: "Zotero", Href: all + "tag=a"},
		{Word: "Topic", Values: "Ex", Inferred: true, Href: all + "source=zotero&tag=a&topic=any"},
		{Word: "Publication", Values: "Nature", Href: o + pa + q + "source=zotero&tag=a"},
		{Word: "Participant", Values: "Ada L., jane, not bob", Href: o + pu + "query=kind%3Anotes+hello&source=zotero&tag=a"},
	}
	if !reflect.DeepEqual(v.Chips, chips) {
		t.Errorf("chips are\n%#v\nnot\n%#v", v.Chips, chips)
	}

	// With nothing selected and no Display menu, there is no chip.
	bare := &pageView{ListPath: "/y"}
	bare.link([]filterProperty{tag}, nil)
	if bare.Chips != nil || bare.Facets != nil {
		t.Errorf("a bare listing draws chips %#v, facets %#v", bare.Chips, bare.Facets)
	}
}

// menu narrows by every selection, offered or not, a Default only where its
// parameter is absent and offered, and counts each facet over the rows every
// other selection keeps: a facet of fewer than two values and no selection
// dropped, a default value no row carries still offered, a feed's badge and
// topic those of the first row carrying it, a value's word the first row's
// that says one, most first, ties in row order, and each value's next.
func TestMenuNarrowsCountsAndOrdersEveryFacet(t *testing.T) {
	t1, later := &Topic{Name: "t1", Label: "T1"}, &Topic{Name: "t1", Label: "later"}
	rows := []Entry{
		{Locator: "feeds/nat/0", Source: "feed", PublicationTitle: "Nature", Agent: "a", Models: []string{"m1", "m2"}, Repository: "r1", From: "d1", TopicModel: "t1", Topic: t1},
		{Locator: "feeds/sci/1", Source: "feed", Agent: "a", Title: "Alpha", Models: []string{"m2"}, Repository: "r1", From: "d2", TopicModel: "t1", Topic: later},
		{Locator: "x/2", Source: "slack", Agent: "b", Title: "Beta", Models: []string{"m1"}, Repository: "r2", From: "d1", TopicModel: "t2"},
		{Locator: "x/3", Agent: "b", Title: "Bravo", Repository: "r1", From: "d1", TopicModel: "t1", Topic: later},
	}
	for i := range rows {
		rows[i].SourceURL = "only"
	}
	props := []filterProperty{
		{Param: "agent", Single: true, of: func(e Entry) []string { return one(e.Agent) }, word: func(e Entry, _ string) string { return e.Title }},
		{Param: "model", of: func(e Entry) []string { return e.Models }},
		{Param: "repo", of: func(e Entry) []string { return one(e.Repository) }},
		{Param: "input", of: func(e Entry) []string { return one(e.From) }, fallback: func(v string) string { return "F " + v }, Default: []string{"d1", "dz"}},
		{Param: "feed", of: func(e Entry) []string { return one(e.Publication()) }},
		{Param: "topic", of: func(e Entry) []string { return one(e.TopicModel) }},
		{Param: "lone", of: func(e Entry) []string { return one(e.SourceURL) }},
	}
	all := []string{"agent", "model", "input", "feed", "topic", "lone"}
	for _, c := range []struct {
		name   string
		params []string
		q      string
		want   []string
	}{
		{"defaulted", all, "", []string{
			"kept feeds/nat/0 x/2 x/3",
			"agent 0: b Beta 2 false [b] - -; a a 1 false [a] - -",
			"model 0: m1 m1 2 false [m1] - -; m2 m2 1 false [m2] - -",
			"input 2: d1 d1 3 true [dz] - -; d2 d2 1 false [d1 dz d2] - -; dz F dz 0 true [d1] - -",
			"topic 0: t1 t1 2 false [t1] - T1; t2 t2 1 false [t2] - -",
		}},
		{"selected", all, "input=any&agent=a", []string{
			"kept feeds/nat/0 feeds/sci/1",
			"agent 1: a Alpha 2 true [] - -; b Beta 2 false [b] - -",
			"model 0: m2 m2 2 false [m2] - -; m1 m1 1 false [m1] - -",
			"input 0: d1 d1 1 false [d1] - -; d2 d2 1 false [d2] - -; dz F dz 0 false [dz] - -",
			"feed 0: nat nat 1 false [nat] Nature -; sci sci 1 false [sci] sci -",
		}},
		{"unoffered", all, "repo=r2&lone=only", []string{
			"kept x/2",
			"input 2: d1 d1 1 true [dz] - -; dz F dz 0 true [d1] - -",
			"lone 1: only only 1 true [] - -",
		}},
		{"default not offered", []string{"agent"}, "", []string{
			"kept feeds/nat/0 feeds/sci/1 x/2 x/3",
			"agent 0: a Alpha 2 false [a] - -; b Beta 2 false [b] - -",
		}},
	} {
		q, _ := url.ParseQuery(c.q)
		kept, facets := menu(rows, props, c.params, q)
		got := []string{"kept"}
		for _, e := range kept {
			got[0] += " " + e.Locator
		}
		for _, f := range facets {
			var vals []string
			for _, v := range f.Values {
				badge, topic := "-", "-"
				if v.Badge != nil {
					badge = v.Badge.Label
				}
				if v.Topic != nil {
					topic = v.Topic.Label
				}
				vals = append(vals, fmt.Sprintf("%s %s %d %v %v %s %s", v.Name, v.Word, v.Count, v.On, v.next, badge, topic))
			}
			got = append(got, fmt.Sprintf("%s %d: %s", f.Param, f.On, strings.Join(vals, "; ")))
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: menu is\n%s\nnot\n%s", c.name, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

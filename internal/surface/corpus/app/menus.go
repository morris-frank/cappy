package app

import (
	"cmp"
	"net/url"
	"slices"
	"strings"

	queryapp "github.com/morris-frank/cappy/internal/query/app"
)

// A listing narrows by the Filter menu and is ordered and grouped by the
// Display menu, the workbench's (catalogue/Menus.tsx): Filter lists the
// properties the listing's own rows carry, each opening its values with how
// many rows hold each; every value is a link toggling it in the URL, so the
// menu works without script. The URL holds only what is not the default,
// `?<param>=a,b` (view.ts), and each active property is one chip under the
// tool row whose × clears it, keeping the rest of the listing's state and
// the item open beside it. A selection keeps only the rows carrying one of
// its values: Linear's include, where the forms it replaced only unticked.

// property is one thing rows are narrowed by: its URL parameter, its word,
// and the values a row carries of it.
type filterProperty struct {
	Param, Word string
	// Single takes one value, a new one replacing it: the participant and
	// source the line's filter reads as one value each (filterOf).
	Single bool
	// Inferred is a model's sorting, the feed topic, drawn as inferred.
	Inferred bool
	of       func(Entry) []string
	// word is value's word as e, a row carrying it, says it; nil is the value.
	word func(e Entry, value string) string
	// fallback is a selected value's word where no row carries it.
	fallback func(value string) string
	// Default is the selection a listing offering the property opens on, its
	// parameter absent; inputAny clears it.
	Default []string
}

func one(s string) []string {
	if s == "" {
		return nil
	}
	return []string{s}
}

// properties are every property a listing of entries may offer, in the
// menu's order: a Slack member by the name its senders give it (slackPerson).
func (p *Page) properties(entries []Entry) []filterProperty {
	people := slackDirectory(entries)
	// An address is said by the name its attendee lists pair with it, else
	// the one samePeople joined it to, each looked up once.
	said := map[string]string{}
	var byAddress map[string]string
	person := func(v string) string {
		if w, ok := said[v]; ok {
			return w
		}
		if byAddress == nil {
			byAddress = namesByAddress(entries)
		}
		name := byAddress[strings.ToLower(v)]
		if name == "" && len(entries) > 0 {
			name = entries[0].inferred[v]
		}
		said[v] = cmp.Or(name, slackPerson(v, people))
		return said[v]
	}
	topicWord := func(value string) string {
		switch value {
		case topicNone:
			return "None"
		case topicUnsorted:
			return "Not yet sorted"
		}
		for _, t := range p.topicList {
			if t.Name == value {
				return t.Label
			}
		}
		return value
	}
	zotero := func(field, word string) filterProperty {
		return filterProperty{Param: field, Word: word, of: func(e Entry) []string {
			return slices.DeleteFunc(slices.Clone(citationValues(field, e.Citation)), func(v string) bool { return v == "" })
		}}
	}
	return []filterProperty{
		{
			Param: "source", Word: "Source", Single: true, of: func(e Entry) []string { return one(e.Source) },
			word: func(e Entry, _ string) string { return e.SourceLabel() }, fallback: func(v string) string { return Entry{Source: v}.SourceLabel() },
		},
		{
			Param: "participant", Word: "Participant", Single: true, of: func(e Entry) []string { return append(slices.Clone(e.Participants), e.Others...) },
			word: func(_ Entry, v string) string { return person(v) }, fallback: person,
		},
		{Param: "sender", Word: "Sender", of: func(e Entry) []string { return one(e.From) }, word: func(_ Entry, v string) string { return slackName(v) }},
		{
			Param: "input", Word: "Input", of: func(e Entry) []string { return one(e.Input()) },
			word: func(_ Entry, v string) string { return inputWord(v) }, fallback: inputWord,
			Default: []string{inputTyped, inputUncounted},
		},
		{Param: "agent", Word: "Agent", of: func(e Entry) []string { return one(e.Agent) }},
		{Param: "model", Word: "Model", of: func(e Entry) []string { return e.Models }},
		{Param: "repository", Word: "Repository", of: func(e Entry) []string { return one(e.Repository) }},
		{Param: "server", Word: "Server", of: func(e Entry) []string { return one(server(e)) }},
		{Param: "topic", Word: "Topic", Inferred: true, of: func(e Entry) []string {
			if e.Source != "feed" {
				return nil
			}
			return []string{topicOf(e)}
		}, word: func(_ Entry, v string) string { return topicWord(v) }, fallback: topicWord},
		{Param: "feed", Word: "Publication", of: func(e Entry) []string {
			if e.Source != "feed" {
				return nil
			}
			return one(e.Publication())
		}, word: func(e Entry, _ string) string { return e.PublicationLabel() }},
		{
			Param: "channel", Word: "Channel", of: func(e Entry) []string { return one(e.Channel()) },
			word: func(e Entry, _ string) string { return e.ChannelLabel() }, fallback: func(string) string { return unnamedChannel },
		},
		zotero("tag", "Tag"),
		zotero("collection", "Collection"),
		zotero("type", "Type"),
		zotero("publication", "Publication"),
	}
}

// offered are the parameters of the properties each listing's Filter menu
// offers, by the path it is drawn at; a listing not named offers none.
var offered = map[string][]string{
	"./":         {"source", "participant"},
	"meetings":   {"participant"},
	"undated":    {"participant"},
	"literature": {"server"},
	"feeds":      {"topic", "feed"},
	"library":    {"source", "tag", "collection", "type", "publication"},
	"inbox":      {"source", "channel"},
	"slack":      {"channel", "participant"},
	"zotero":     {"tag", "collection", "type", "publication"},
	"sessions":   {"input", "agent", "model", "repository", "participant"},
	"hubspot":    {"participant", "sender"},
}

// selected are param's values in q, inputAny none: a Single property's one value as given,
// any other's each of its comma-separated values, unescaped as joined
// writes them, its repeated form (an old URL's `server=a&server=b`) read too.
func selected(q url.Values, prop filterProperty) []string {
	if prop.Single {
		if value := strings.TrimSpace(q.Get(prop.Param)); value != inputAny {
			return one(value)
		}
		return nil
	}
	var out []string
	for _, given := range q[prop.Param] {
		for _, value := range strings.Split(given, ",") {
			if plain, err := url.PathUnescape(value); err == nil {
				value = plain
			}
			if value = strings.TrimSpace(value); value != "" && value != inputAny && !slices.Contains(out, value) {
				out = append(out, value)
			}
		}
	}
	return out
}

// joined is values as one parameter, a comma and a percent within a value
// escaped, so selected reads each back whole.
func joined(values []string) string {
	escaped := make([]string, len(values))
	for i, v := range values {
		escaped[i] = strings.NewReplacer("%", "%25", ",", "%2C").Replace(v)
	}
	return strings.Join(escaped, ",")
}

// facet is one property as the Filter menu offers it: its values, each
// counted, and how many are selected.
type filterFacet struct {
	filterProperty
	Values []facetValue
	On     int
}

// facetValue is one value of a facet: its word, how many rows carry it
// under every other property's selection, whether it is selected, and the
// link toggling it. Badge and Topic draw a feed's publication and topic as
// the rows do.
type facetValue struct {
	Name, Word string
	Count      int
	On         bool
	Href       string
	Badge      *publication
	Topic      *Topic
	next       []string
}

// menu narrows rows by q's selection of every property, offered or not, and
// answers the Filter menu of params' properties: each whose rows carry two values or
// more, or that is selected, its values counted over the rows every other
// selection keeps, most first.
func menu(rows []Entry, props []filterProperty, params []string, q url.Values) ([]Entry, []filterFacet) {
	sel := selection(props, params, q)
	var facets []filterFacet
	for _, prop := range props {
		if !slices.Contains(params, prop.Param) {
			continue
		}
		f := countFacet(rows, props, prop, sel)
		if len(f.Values) < 2 && f.On == 0 {
			continue
		}
		slices.SortStableFunc(f.Values, func(a, b facetValue) int {
			return cmp.Compare(b.Count, a.Count) // a tie the most recent first, as the rows are
		})
		setNext(f, sel[prop.Param])
		facets = append(facets, f)
	}
	var kept []Entry
	for _, e := range rows {
		if sel.keeps(props, e, "") {
			kept = append(kept, e)
		}
	}
	return kept, facets
}

// menuSelection is each property's selected values, by its parameter.
type menuSelection map[string][]string

// selection is q's selection of every property, a Default in force where its
// parameter is absent and offered.
func selection(props []filterProperty, params []string, q url.Values) menuSelection {
	sel := menuSelection{}
	for _, prop := range props {
		sel[prop.Param] = selected(q, prop)
		if prop.Default != nil && !q.Has(prop.Param) && slices.Contains(params, prop.Param) {
			sel[prop.Param] = prop.Default
		}
	}
	return sel
}

// keeps reports whether e carries one of every selected property's values,
// skip's aside.
func (sel menuSelection) keeps(props []filterProperty, e Entry, skip string) bool {
	for _, prop := range props {
		if s := sel[prop.Param]; prop.Param != skip && len(s) > 0 && !slices.ContainsFunc(prop.of(e), func(v string) bool { return slices.Contains(s, v) }) {
			return false
		}
	}
	return true
}

// countFacet is prop's facet over the rows every other selection keeps, its
// values in the order first seen, a default one no row carries last.
func countFacet(rows []Entry, props []filterProperty, prop filterProperty, sel menuSelection) filterFacet {
	f := filterFacet{filterProperty: prop, On: len(sel[prop.Param])}
	at := map[string]int{}
	for _, e := range rows {
		if !sel.keeps(props, e, prop.Param) {
			continue
		}
		for _, v := range prop.of(e) {
			i, seen := at[v]
			if !seen {
				i, at[v] = len(f.Values), len(f.Values)
				f.Values = append(f.Values, facetValue{Name: v, Word: v})
				switch prop.Param {
				case "feed":
					f.Values[i].Badge = e.PublicationBadge()
				case "topic":
					f.Values[i].Topic = e.Topic
				}
			}
			f.Values[i].Count++
			if w := f.Values[i].Word; prop.word != nil && (w == v || w == unnamedChannel || w == unknownMember) {
				f.Values[i].Word = cmp.Or(prop.word(e, v), v)
			}
		}
	}
	// Its every value is offered, a default one no row carries too.
	for _, v := range prop.Default {
		if _, seen := at[v]; !seen {
			at[v] = len(f.Values)
			f.Values = append(f.Values, facetValue{Name: v, Word: cmp.Or(prop.fallback(v), v)})
		}
	}
	return f
}

// setNext sets each of f's values On where s selects it, and its next: the
// selection choosing it toggles to.
func setNext(f filterFacet, s []string) {
	for i, v := range f.Values {
		f.Values[i].On = slices.Contains(s, v.Name)
		switch {
		case f.Single && f.Values[i].On:
		case f.Single:
			f.Values[i].next = []string{v.Name}
		case f.Values[i].On:
			f.Values[i].next = slices.DeleteFunc(slices.Clone(s), func(x string) bool { return x == v.Name })
		default:
			f.Values[i].next = append(slices.Clone(s), v.Name)
		}
	}
}

// FilterCount is how many properties the Filter menu has selected, drawn on
// its button.
func (v pageView) FilterCount() int {
	n := 0
	for _, f := range v.Facets {
		if f.On > 0 {
			n++
		}
	}
	return n
}

// option is one choice of the Display menu: an order or a grouping, its
// word, whether it is in force, and the link choosing it.
type option struct {
	Name, Word string
	On         bool
	Href       string
}

// display is the Display menu: Orders and Groups each offered only where a
// listing has more than one.
type display struct{ Orders, Groups []option }

// chip is one active filter: a property's word and its values' words, Href
// the listing without it, its other state and the item open kept.
type chip struct {
	Word, Values string
	Inferred     bool
	Href         string
}

// href is the listing as drawn, its state changed by set, the page started
// again and the item open beside it kept: every menu value's, option's and
// chip's link.
func (v pageView) href(set func(url.Values)) string {
	q := url.Values{}
	for k, vs := range v.ListParams {
		q[k] = slices.Clone(vs)
	}
	q.Del("page")
	set(q)
	if v.Open != "" {
		q.Set("open", v.Open)
	}
	if len(q) == 0 {
		return v.ListPath
	}
	// A separating comma is written bare, `?tag=a,b`; one within a value
	// stays escaped twice by joined and Encode, so selected reads it whole.
	return v.ListPath + "?" + strings.ReplaceAll(q.Encode(), "%2C", ",")
}

// setParam is a set changing param to values, or removing it where none.
func setParam(param string, values ...string) func(url.Values) {
	return func(q url.Values) {
		if len(values) == 0 || values[0] == "" {
			q.Del(param)
			return
		}
		q.Set(param, values[0])
	}
}

// link draws the menus' and the chips' links once the listing's state is
// known (lane): each facet value's, each option's, and a chip for every
// property the URL selects, offered or not, merged with the line's field
// tokens of the same field, and one for every other field and the view.
func (v *pageView) link(props []filterProperty, facets []filterFacet) {
	v.linkFacets(facets)
	v.linkDisplay()
	var chips chipSet
	if v.View != "" {
		c := chips.at("Kind")
		c.add(v.View)
		c.params = append(c.params, "view")
	}
	for _, prop := range props {
		chips.addProperty(prop, v.ListParams, facets)
	}
	for _, term := range v.Filter.fields {
		chips.addField(term)
	}
	v.drawChips(chips)
}

// linkFacets draws each facet value's link toggling it, and keeps facets as
// the Filter menu.
func (v *pageView) linkFacets(facets []filterFacet) {
	for i := range facets {
		for j, val := range facets[i].Values {
			next := ""
			if len(val.next) > 0 {
				next = joined(val.next)
				if facets[i].Single {
					next = val.next[0]
				}
			}
			if d := facets[i].Default; d != nil {
				// The opening selection is written as none, and none as every value.
				switch {
				case len(val.next) == 0:
					next = inputAny
				case slices.Equal(val.next, d):
					next = ""
				}
			}
			facets[i].Values[j].Href = v.href(setParam(facets[i].Param, next))
		}
	}
	v.Facets = facets
}

// linkDisplay draws each Display option's link.
func (v *pageView) linkDisplay() {
	if v.Display != nil {
		for param, opts := range map[string][]option{"order": v.Display.Orders, "group": v.Display.Groups} {
			for i := range opts {
				name := opts[i].Name
				if i == 0 {
					name = "" // the first is the default, never written
				}
				opts[i].Href = v.href(setParam(param, name))
			}
		}
	}
}

// pendingChip is a chip as its parts are gathered: the params and the line's
// fields its × clears, cleared those params whose clearing is inputAny, not
// their default.
type pendingChip struct {
	chip
	params, fields, cleared []string
}

// add appends word to the chip's values.
func (c *pendingChip) add(word string) {
	if c.Values != "" {
		c.Values += ", "
	}
	c.Values += word
}

// chipSet is the chips in the order their words first appear, one a word.
type chipSet []pendingChip

// at is word's chip, added where there is none yet; valid until the next at.
func (cs *chipSet) at(word string) *pendingChip {
	i := slices.IndexFunc(*cs, func(c pendingChip) bool { return c.Word == word })
	if i < 0 {
		*cs = append(*cs, pendingChip{chip: chip{Word: word}})
		i = len(*cs) - 1
	}
	return &(*cs)[i]
}

// addProperty adds prop's selection in q, or its facet's default where q
// leaves it absent, each value in the facet's word, else its fallback's.
func (cs *chipSet) addProperty(prop filterProperty, q url.Values, facets []filterFacet) {
	values := selected(q, prop)
	f := slices.IndexFunc(facets, func(f filterFacet) bool { return f.Param == prop.Param })
	if len(values) == 0 && f >= 0 && facets[f].Default != nil && !q.Has(prop.Param) {
		values = facets[f].Default
	}
	if len(values) == 0 {
		return
	}
	c := cs.at(prop.Word)
	c.params, c.Inferred = append(c.params, prop.Param), prop.Inferred
	if prop.Default != nil {
		c.cleared = append(c.cleared, prop.Param)
	}
	for _, value := range values {
		word := value
		if prop.fallback != nil {
			word = prop.fallback(value)
		}
		if f >= 0 {
			if w := slices.IndexFunc(facets[f].Values, func(fv facetValue) bool { return fv.Name == value }); w >= 0 {
				word = facets[f].Values[w].Word
			}
		}
		c.add(word)
	}
}

// addField adds one of the line's field tokens to its field's chip.
func (cs *chipSet) addField(term queryapp.Term) {
	c := cs.at(strings.ToUpper(term.Field[:1]) + term.Field[1:])
	word := term.Value
	if term.Negated {
		word = "not " + word
	}
	c.add(word)
	if !slices.Contains(c.fields, term.Field) {
		c.fields = append(c.fields, term.Field)
	}
}

// drawChips draws each chip's link, the listing without its params and its
// fields' tokens, as v's Chips.
func (v *pageView) drawChips(chips chipSet) {
	v.Chips = nil
	for _, c := range chips {
		c.Href = v.href(func(q url.Values) {
			for _, param := range c.params {
				q.Del(param)
				if slices.Contains(c.cleared, param) {
					q.Set(param, inputAny)
				}
			}
			if len(c.fields) > 0 {
				setParam("query", v.Filter.lineWithout(c.fields))(q)
			}
		})
		v.Chips = append(v.Chips, c.chip)
	}
}

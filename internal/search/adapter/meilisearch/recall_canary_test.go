package meilisearch

import (
	"fmt"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// recallPeople, recallProjects and recallSamples are what a reader searches
// a corpus for by name: people, project codes and sample ids, words no
// embedding model reads for their meaning.
var (
	recallPeople   = []string{"Lovelace", "Okonkwo", "Marchetti", "Ólafsdóttir", "Nwosu", "Vries", "Tanaka", "Szymańska"}
	recallProjects = []string{"P0015", "P0016", "P0151", "P1015", "P0007", "P0070"}
	recallSamples  = []string{"S-2026-0412", "S-2026-0421", "SX-118", "SX-181"}
)

// recallCorpus is 240 documents, more than hybridCap, a quarter of them
// naming one person, project or sample each, every name and code in four
// documents, so every query's exact answer is a handful among many near
// neighbours. Codes one character or one digit's place apart sit side by
// side, so a read matching loosely shows.
func recallCorpus() []Document {
	names := slices.Concat(recallPeople, recallProjects, recallSamples)
	var docs []Document
	for i := range 240 {
		body := fmt.Sprintf("Field visit %d. The cores were taken and the samples went to the lab. The plots were dry and the second block responded late.", i)
		if n := i % 60; n < len(names) {
			body = fmt.Sprintf("Field visit %d. The cores were taken by %s; the samples went to the lab under %s. The plots were dry and the second block responded late.", i, names[n], names[(n+5)%len(names)])
		}
		if i%5 == 0 {
			// The name and code deep in a long passage, where a keyword
			// ranks lowest.
			body = strings.Repeat("Soil moisture was logged at every plot and the readings were filed. ", 10) + body
		}
		docs = append(docs, Document{
			Locator: fmt.Sprintf("recall/%03d.md", i), Kind: "meeting", Date: "2026-10-01", Source: "notes",
			Title: fmt.Sprintf("Visit %d", i), Public: true, Markdown: "# Visit\n\n" + body + "\n",
		})
	}
	return docs
}

// recallVector embeds passage i near the query, at a cosine spread from 0.5
// to 0.9 as a model embeds passages of one domain near any query in it: the
// semantic side alone would fill the cap with passages holding no name
// asked for.
func recallVector(i int, query []float32) []float32 {
	cos := 0.5 + 0.4*float64(i%41)/40
	noise := unit(direction(fmt.Sprint("noise", i)))
	var dot float64
	for j := range noise {
		dot += float64(noise[j]) * float64(query[j])
	}
	orth := make([]float32, len(noise))
	for j := range noise {
		orth[j] = noise[j] - float32(dot)*query[j]
	}
	orth = unit(orth)
	sin := math.Sqrt(1 - cos*cos)
	v := make([]float32, len(query))
	for j := range v {
		v[j] = float32(cos)*query[j] + float32(sin)*orth[j]
	}
	return v
}

// hybridCap is the cap serve reads a hybrid answer under (cmd/cappy-corpus's
// meiliHits), restated here since this package cannot import it.
const hybridCap = 100

// TestCanaryHybridFindsEveryDocumentExactSearchFinds is the recall check:
// on a corpus of proper names and codes, embedded so the semantic side
// prefers documents holding no name asked for, a hybrid read under
// HybridRatio and hybridCap answers every document Search, the exact read,
// answers holding the name, code, id or phrase as written. What it does not
// answer, and logs, is the documents Search finds a typo away (P0016 for
// P0015), which the passages nearer the query outrank: Search's typo
// tolerance, not a holder of the code. At HybridRatio 0.4 a quoted phrase
// already loses half its holders, and at 0.5 every name does (2026-11-08).
func TestCanaryHybridFindsEveryDocumentExactSearchFinds(t *testing.T) {
	url, key := os.Getenv(envCanaryURL), os.Getenv(envCanaryKey)
	if url == "" {
		t.Skip("$" + envCanaryURL + " is unset: the canary runs under mise run check, which starts its Meilisearch")
	}
	ctx := t.Context()
	c := New(url, key, WithPollInterval(10*time.Millisecond))
	c.index = "hybrid_recall"
	if err := c.EnsureIndex(ctx); err != nil {
		t.Fatal(err)
	}
	query := unit(direction("a reader's query"))
	var passages []Passage
	docs := map[string]string{}
	for i, doc := range recallCorpus() {
		docs[doc.Locator] = doc.Markdown
		for _, p := range Passages(doc) {
			p.Embedding = recallVector(i, query)
			passages = append(passages, p)
		}
	}
	if err := c.Put(ctx, passages); err != nil {
		t.Fatal(err)
	}

	queries := slices.Concat(recallPeople, recallProjects, recallSamples, []string{`"taken by Lovelace"`, `Tanaka P1015`})
	for _, q := range queries {
		exact, err := c.Search(ctx, "", q, InAll, ListLimit)
		if err != nil {
			t.Fatal(err)
		}
		if len(exact) == 0 {
			t.Fatalf("%s: exact search finds nothing, so the check proves nothing", q)
		}
		hybrid, err := c.Hybrid(ctx, "", q, query, Within{}, hybridCap)
		if err != nil {
			t.Fatal(err)
		}
		found := map[string]bool{}
		for _, h := range hybrid {
			found[h.Locator] = true
		}
		var missed, missedTypo []string
		for _, h := range exact {
			switch {
			case found[h.Locator]:
			case spells(docs[h.Locator], q):
				missed = append(missed, h.Locator)
			default:
				missedTypo = append(missedTypo, h.Locator)
			}
		}
		t.Logf("%-20s exact %3d (%d holding it), hybrid %3d; missed %d holding it, %d a typo away", q, len(exact), literal(docs, q), len(hybrid), len(missed), len(missedTypo))
		if len(missed) > 0 {
			t.Errorf("%s: the hybrid read misses %d of the documents holding it that exact search finds: %v", q, len(missed), missed)
		}
	}
}

// spells is whether markdown holds every word of q, a quoted phrase whole,
// as written: what exact search finds less its typo tolerance.
func spells(markdown, q string) bool {
	words := strings.Fields(q)
	if strings.HasPrefix(q, `"`) {
		words = []string{strings.Trim(q, `"`)}
	}
	for _, w := range words {
		if !strings.Contains(markdown, w) {
			return false
		}
	}
	return true
}

func literal(docs map[string]string, q string) int {
	n := 0
	for _, markdown := range docs {
		if spells(markdown, q) {
			n++
		}
	}
	return n
}

// TestCanaryHybridHonoursEveryNarrowing proves on a real instance that each
// clause Within writes is one Meilisearch applies as meant: a locator or
// source set, its negation, and a date bound passing a passage of no day.
func TestCanaryHybridHonoursEveryNarrowing(t *testing.T) {
	url, key := os.Getenv(envCanaryURL), os.Getenv(envCanaryKey)
	if url == "" {
		t.Skip("$" + envCanaryURL + " is unset: the canary runs under mise run check, which starts its Meilisearch")
	}
	ctx := t.Context()
	c := New(url, key, WithPollInterval(10*time.Millisecond))
	c.index = "hybrid_narrowing"
	if err := c.EnsureIndex(ctx); err != nil {
		t.Fatal(err)
	}
	query := unit(direction("narrowing"))
	var passages []Passage
	for i, doc := range []Document{
		{Locator: "a.md", Source: "slack", Date: "2026-09-30", Public: true},
		{Locator: "b.md", Source: "slack", Date: "2026-10-01", Public: true},
		{Locator: `say "hi".md`, Source: "feed", Date: "2026-10-15", Public: true},
		{Locator: "undated.md", Source: "feed", Public: true},
		{Locator: "private.md", Source: "slack", Date: "2026-10-15", Readers: []string{"b@acme.example"}},
	} {
		doc.Markdown = "# Plot\n\nThe plot was dry.\n"
		for _, p := range Passages(doc) {
			p.Embedding = recallVector(i, query)
			passages = append(passages, p)
		}
	}
	if err := c.Put(ctx, passages); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		within Within
		want   []string
	}{
		"nothing":            {Within{}, []string{"a.md", "b.md", `say "hi".md`, "undated.md"}},
		"locators":           {Within{Sets: []Set{{Attribute: "locator", Values: []string{`say "hi".md`, "private.md"}}}}, []string{`say "hi".md`}},
		"not a locator":      {Within{Sets: []Set{{Attribute: "locator", Values: []string{"a.md"}, Negated: true}}}, []string{"b.md", `say "hi".md`, "undated.md"}},
		"a source":           {Within{Sets: []Set{{Attribute: "source", Values: []string{"slack"}}}}, []string{"a.md", "b.md"}},
		"not a source":       {Within{Sets: []Set{{Attribute: "source", Values: []string{"slack"}, Negated: true}}}, []string{`say "hi".md`, "undated.md"}},
		"no source at all":   {Within{Sets: []Set{{Attribute: "source"}}}, nil},
		"after, undated too": {Within{After: "2026-10-01"}, []string{"b.md", `say "hi".md`, "undated.md"}},
		"before":             {Within{Before: "2026-10-01"}, []string{"a.md", "undated.md"}},
		"a range":            {Within{After: "2026-10-01", Before: "2026-10-15", Sets: []Set{{Attribute: "source", Values: []string{"slack", "feed"}}}}, []string{"b.md", "undated.md"}},
	} {
		hits, err := c.Hybrid(ctx, "a@acme.example", "plot", query, tc.within, hybridCap)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var got []string
		for _, h := range hits {
			got = append(got, h.Locator)
		}
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("%s: a hybrid read answered %q, want %q", name, got, tc.want)
		}
	}
}

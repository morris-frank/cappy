package meilisearch

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	searchapp "github.com/morris-frank/cappy/internal/search/app"
)

// ListLimit is the most documents List answers, and the index's
// pagination.maxTotalHits, which caps every read at Meilisearch's 1000
// otherwise.
const ListLimit = 100_000

// ErrUnreachable is an instance that did not answer: no connection, or a
// 5xx. Not consulted, as ErrNotGranted is, and never no hits.
var ErrUnreachable = errors.New("the index did not answer")

// Hit is one passage a read found, the best of its document's, since the
// index is distinct by locator. Score is Meilisearch's ranking score, which
// only a hybrid read asks for, and Matches the byte spans holding a query
// word, which only a text read asks for: of Text read InAll, of Body read
// InContent, and none read InMeta.
type Hit struct {
	Locator      string   `json:"locator"`
	Ordinal      int      `json:"ordinal"`
	Source       string   `json:"source"`
	Title        string   `json:"title"`
	Text         string   `json:"text"`
	Body         string   `json:"body"`
	Speakers     []string `json:"speakers"`
	Participants []string `json:"participants"`
	Score        float64  `json:"_rankingScore"`
	Matches      []Span   `json:"-"`
}

// In is which of a passage's attributes a read searches.
type In string

const (
	// InAll is what every read searched before body and speakers were
	// written: the title, the text a meeting's turn labels included, and the
	// locator.
	InAll In = ""
	// InContent is what was said or written: Body, a meeting's turn labels
	// left out.
	InContent In = "content"
	// InMeta is what a document is called and who was in it: its title,
	// locator, speakers and participants.
	InMeta In = "meta"
)

// attributes is in as Meilisearch's attributesToSearchOn, and the one whose
// match positions a Hit's Matches are.
func (in In) attributes() (searched []string, marked string, err error) {
	switch in {
	case InAll:
		return []string{"title", "text", "locator"}, "text", nil
	case InContent:
		return []string{"body"}, "body", nil
	case InMeta:
		return []string{"title", "locator", "speakers", "participants"}, "", nil
	}
	return nil, "", fmt.Errorf("meilisearch: a read searches in %q, %q or %q, not %q", InAll, InContent, InMeta, in)
}

// Span is one match in a Hit's Text, in bytes.
type Span struct {
	Start  int `json:"start"`
	Length int `json:"length"`
}

// Everyone is the reader whom no filter narrows: serve's corpus admin, whose
// grant lifts the attendee rule the readers array was written by. No
// verified address is ever "*".
const Everyone = "*"

// sharedPrefix opens the reader Shared names; no verified address starts
// with it, a colon being no part of one before its @.
const sharedPrefix = "shared:"

// Shared is the reader a shared worker's service account is asked as: no
// passage's readers name it, so it reads by kind alone, the kinds serve
// answers it, public or not, and nothing else.
func Shared(kinds ...string) string { return sharedPrefix + strings.Join(kinds, ",") }

// Readable is the filter every read sends for reader: a public passage, or
// one whose readers hold reader, trimmed and lowercased as Passages writes
// them. An empty reader is nobody and
// reads public passages alone, and so does one holding a backslash, whose
// escape Meilisearch's filter grammar leaves unsaid: a handle never holds
// one, and a reader it cannot quote is refused rather than guessed at.
func Readable(reader string) string {
	if reader == Everyone {
		return ""
	}
	if kinds, ok := strings.CutPrefix(reader, sharedPrefix); ok {
		values := strings.Split(kinds, ",")
		for i, kind := range values {
			values[i] = quoted(kind)
		}
		return `(kind IN [` + strings.Join(values, ", ") + `])`
	}
	reader = strings.ToLower(strings.TrimSpace(reader))
	if reader == "" || strings.ContainsAny(reader, "\\\x00\n\r") {
		return `(public = true)`
	}
	return `(public = true OR readers IN ["` + strings.ReplaceAll(reader, `"`, `\"`) + `"])`
}

// Search answers the limit passages reader may read holding every word of
// query (matchingStrategy all) in in's attributes, most relevant first, with
// where each word matched. Nothing beside the hits is read: no facet, no
// count, no typo suggestion, which are drawn from every reader's documents.
func (c *Client) Search(ctx context.Context, reader, query string, in In, limit int) ([]Hit, error) {
	searched, marked, err := in.attributes()
	if err != nil {
		return nil, err
	}
	return c.read(ctx, reader, marked, map[string]any{
		"q":                    query,
		"matchingStrategy":     "all",
		"limit":                limit,
		"attributesToSearchOn": searched,
		"showMatchesPosition":  true,
		"attributesToRetrieve": []string{"locator", "ordinal", "source", "title", "text", "body", "speakers", "participants"},
	})
}

// HybridRatio is the share of a hybrid read's ranking the vector holds, the
// rest the query's words: Meilisearch weighs a hit's keyword score by
// 1 − HybridRatio and its semantic score by HybridRatio, and merges the two
// lists by the weighted score. At 1, as the read once was, a name, a code
// or a quoted phrase was never matched at all. 0.3 is the highest ratio at
// which every document holding a person's name, a project code or a sample
// id as written, or a quoted phrase, still ranks inside the cap when every
// passage without it is embedded nearer the query (cosine 0.5 to 0.9):
// TestCanaryHybridFindsEveryDocumentExactSearchFinds, where 0.4 loses a
// phrase's holders and 0.5, Meilisearch's default, every name's. Since the
// keyword side matches every word (matchingStrategy all), a query whose
// words no passage holds all of is ranked by meaning alone; one they do is
// answered holders first, then the passages nearest it.
const HybridRatio = 0.3

// Hybrid answers the limit passages reader may read, within within, ranked
// by query's words and by nearness to vector, the query as the Embedder's
// model embedded it: a passage holding every word (matchingStrategy all, as
// Search matches them, a quoted phrase as a phrase) from the keyword side,
// the nearest from the semantic side, merged under HybridRatio. Score is
// the ranking score of whichever side ranked the hit.
func (c *Client) Hybrid(ctx context.Context, reader, query string, vector []float32, within Within, limit int) ([]Hit, error) {
	clauses, err := within.clauses()
	if err != nil {
		return nil, err
	}
	return c.read(ctx, reader, "", map[string]any{
		"q":                    query,
		"matchingStrategy":     "all",
		"vector":               vector,
		"hybrid":               map[string]any{"embedder": Embedder, "semanticRatio": HybridRatio},
		"attributesToSearchOn": []string{"title", "text", "locator"},
		"limit":                limit,
		"showRankingScore":     true,
		"attributesToRetrieve": []string{"locator", "ordinal", "source", "title", "text"},
	}, clauses...)
}

// Within narrows a hybrid read beside its reader's filter, never in place of
// it: each Set and each date bound is one clause ANDed after Readable.
type Within struct {
	Sets []Set
	// After and Before are days, YYYY-MM-DD, "" none: a passage dated on or
	// after After and before Before. A passage of no known day passes either,
	// since the index holds the day of a meeting alone and a conversation's
	// day only in its markdown: unknown is not zero, so the caller judges it.
	After, Before string
}

// Set keeps the passages whose Attribute is one of Values, or with Negated
// the passages whose Attribute is none of them. An empty Values keeps
// nothing, or with Negated everything.
type Set struct {
	Attribute string
	Values    []string
	Negated   bool
}

// narrowable are the attributes a Set may name: filterable in settings, and
// neither access attribute, which Readable alone writes.
var narrowable = []string{"locator", "source"}

// clauses is within as filter expressions, or an error naming what the
// index cannot be asked: a Set's attribute not narrowable, or a bound that
// is no day.
func (w Within) clauses() ([]string, error) {
	var clauses []string
	for _, set := range w.Sets {
		clause, err := set.clause()
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, clause)
	}
	for _, bound := range []struct{ day, op string }{{w.After, ">="}, {w.Before, "<"}} {
		if bound.day == "" {
			continue
		}
		clause, err := dateClause(bound.day, bound.op)
		if err != nil {
			return nil, err
		}
		clauses = append(clauses, clause)
	}
	return clauses, nil
}

// clause is set as one parenthesised IN, NOT before it when Negated, or an
// error when its attribute is not narrowable.
func (set Set) clause() (string, error) {
	if !slices.Contains(narrowable, set.Attribute) {
		return "", fmt.Errorf("meilisearch: a read cannot narrow by %q; it narrows by %v", set.Attribute, narrowable)
	}
	values := make([]string, len(set.Values))
	for i, v := range set.Values {
		values[i] = quoted(v)
	}
	clause := set.Attribute + " IN [" + strings.Join(values, ", ") + "]"
	if set.Negated {
		clause = "NOT " + clause
	}
	return "(" + clause + ")", nil
}

// dateClause keeps the passages whose day compares to day by op, or whose
// day is unknown, or is an error when day is no YYYY-MM-DD.
func dateClause(day, op string) (string, error) {
	n := dateNumber(day)
	if n == nil || len(day) != len(time.DateOnly) {
		return "", fmt.Errorf("meilisearch: a date bound is YYYY-MM-DD, not %q", day)
	}
	return "(dateNum " + op + " " + strconv.Itoa(*n) + " OR dateNum NOT EXISTS)", nil
}

// List answers the documents reader may read, by locator, newest first; a
// document of no known day is last.
func (c *Client) List(ctx context.Context, reader string) ([]Hit, error) {
	return c.read(ctx, reader, "", map[string]any{
		"q":                    "",
		"sort":                 []string{"dateNum:desc"},
		"limit":                ListLimit,
		"attributesToRetrieve": []string{"locator"},
	})
}

// read is the one request every read sends, the reader's filter set here
// and nowhere else, so no read leaves without it; narrowing clauses are
// ANDed after it, so none can stand in its place. Each hit's Matches are
// the positions in its marked attribute, none where marked is "".
func (c *Client) read(ctx context.Context, reader, marked string, body map[string]any, narrowing ...string) ([]Hit, error) {
	clauses := narrowing
	if readable := Readable(reader); readable != "" {
		clauses = append([]string{readable}, narrowing...)
	}
	if len(clauses) > 0 {
		body["filter"] = strings.Join(clauses, " AND ")
	}
	var answer struct {
		Hits []struct {
			Hit
			Positions map[string][]Span `json:"_matchesPosition"`
		} `json:"hits"`
	}
	if err := c.do(ctx, http.MethodPost, "/indexes/"+c.index+"/search", body, &answer); err != nil {
		var refused *TaskError
		if errors.As(err, &refused) && refused.Code == "index_not_found" {
			return nil, fmt.Errorf("%w: %w", searchapp.ErrNoIndex, err)
		}
		return nil, err
	}
	hits := make([]Hit, 0, len(answer.Hits))
	for _, h := range answer.Hits {
		hit := h.Hit
		hit.Matches = h.Positions[marked]
		hits = append(hits, hit)
	}
	return hits, nil
}

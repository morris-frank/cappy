package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type fakeSemantic struct {
	passages []Passage
	err      error
}

func (f fakeSemantic) Semantic(context.Context, string, Narrowing) ([]Passage, error) {
	return f.passages, f.err
}

// askedSemantic answers passages and records what it was asked.
type askedSemantic struct {
	passages []Passage
	query    string
	within   Narrowing
}

func (a *askedSemantic) Semantic(_ context.Context, query string, within Narrowing) ([]Passage, error) {
	a.query, a.within = query, within
	return a.passages, nil
}

// A search by meaning sends the index its words, a quoted phrase still
// quoted, and its participant: token as the documents it keeps, so the
// index ranks the phrase as keyword search does and spends its cap on the
// reader's narrowing alone; the page then keeps only the passages holding
// the phrase, and only in the documents the token keeps, whatever the
// index answered.
func TestAQuotedPhraseAndAParticipantNarrowAHybridAnswer(t *testing.T) {
	corpus := rosteredCorpus{docs: append(slices.Clone(dashboard.docs),
		meeting("debrief", "sha256:dd", "teams", "2026-10-03", "ada@acme.example", "bo@acme.example"))}
	near := provenance.Block{Claim: provenance.Inferred, Model: "text-embedding-005"}
	semantic := &askedSemantic{passages: []Passage{
		{Source: "teams", Title: "standup", Locator: "sha256:aa", Passage: "Plot 4: Dry  soil, again.", Provenance: near},
		{Source: "onedrive", Title: "review", Locator: "sha256:bb", Passage: "Dry soil on plot 2.", Provenance: near},
		{Source: "teams", Title: "debrief", Locator: "sha256:dd", Passage: "The soil was dry.", Provenance: near},
	}}
	page := NewPage(NewAnswers(corpus, nil).WithSemantic(semantic), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))

	body := getAs(t, page, "ada@acme.example", "/?mode=meaning&query="+url.QueryEscape(`"dry soil" participant:bo`)).Body.String()
	if got := drawn(body, "standup", "review", "debrief"); !slices.Equal(got, []string{"standup"}) {
		t.Errorf("drawn %v, want standup alone: review has no bo, debrief no phrase", got)
	}
	if semantic.query != `"dry soil"` {
		t.Errorf("the index was asked %q, want the phrase still quoted", semantic.query)
	}
	want := Narrowing{Sets: []NarrowSet{{Field: NarrowLocator, Values: []string{"sha256:aa", "sha256:dd"}}}}
	if !reflect.DeepEqual(semantic.within, want) {
		t.Errorf("the index was narrowed by %+v, want %+v", semantic.within, want)
	}
	if !strings.Contains(body, "Inferred") || !strings.Contains(body, "text-embedding-005") {
		t.Errorf("a hybrid answer lost its inferred claim:\n%s", body)
	}
}

// An index not asked says so and why, with no hits list at all, so no caller
// can read it as an index that found nothing; one asked and empty is [].
func TestASemanticSearchNotConsultedIsNeverNoResults(t *testing.T) {
	route := func(semantic Semantic) map[string]any {
		t.Helper()
		answers := NewAnswers(&fakeCorpus{}, nil)
		if semantic != nil {
			answers.WithSemantic(semantic)
		}
		endpoint, err := New(console.Default(), answers, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
		if err != nil {
			t.Fatal(err)
		}
		status, body := get(t, endpoint.Handler(), http.MethodGet, "/v1/semantic?query=Bodenfeuchte")
		if status != http.StatusOK || body["operation"] != "document-search-semantic" {
			t.Fatalf("status %d, body %v", status, body)
		}
		data, _ := body["data"].(map[string]any)
		return data
	}
	for name, semantic := range map[string]Semantic{
		"no index bound":   nil,
		"a refused grant":  fakeSemantic{err: NotConsulted{Reason: "this service holds no grant on the semantic index"}},
		"an unwritten one": fakeSemantic{err: NotConsulted{Reason: "no pass has written the semantic index"}},
	} {
		data := route(semantic)
		if _, listed := data["hits"]; listed || data["consulted"] != false || data["reason"] == "" {
			t.Errorf("%s: data = %v, want consulted false, a reason and no hits", name, data)
		}
	}
	data := route(fakeSemantic{})
	if hits, ok := data["hits"].([]any); !ok || len(hits) != 0 || data["consulted"] != true {
		t.Errorf("consulted and empty: data = %v, want consulted true and hits []", data)
	}
	data = route(fakeSemantic{passages: []Passage{{Locator: "m1", Passage: "Plot 4 was dry."}}})
	if hits, _ := data["hits"].([]any); len(hits) != 1 || hits[0].(map[string]any)["provenance"] == nil {
		t.Errorf("one passage: data = %v, want it with its provenance block", data)
	}
}

// The page searches by meaning as the row does: an inferred banner naming the
// embedding model above hits in the search's own order, filtered as an exact search is,
// and an index not consulted drawn as that and never as nothing found.
func TestThePageSearchesByMeaningAndSaysWhatKindOfAnswerItIs(t *testing.T) {
	near := provenance.Block{Claim: provenance.Inferred, Model: "text-embedding-005"}
	passages := []Passage{
		{Source: "teams", Title: "standup", Locator: "sha256:aa", Passage: "Plot 4 was dry.", Distance: 0.125, Provenance: near},
		{Source: "onedrive", Title: "review", Locator: "sha256:bb", Passage: "Moisture fell.", Distance: 0.25, Provenance: near},
	}
	page := func(semantic Semantic) *Page {
		answers := NewAnswers(dashboard, nil)
		if semantic != nil {
			answers.WithSemantic(semantic)
		}
		return NewPage(answers, slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	}
	consulted := page(fakeSemantic{passages: passages})

	body := getAs(t, consulted, "ada@acme.example", "/?query=dry+soil&mode=meaning").Body.String()
	for _, want := range []string{"Inferred", "text-embedding-005", "weighed with your words and listed in the search's own order.", "Plot 4 was dry.", `<input type="hidden" name="mode" value="meaning">`} {
		if !strings.Contains(body, want) {
			t.Errorf("a search by meaning lacks %q:\n%s", want, body)
		}
	}
	// The index's order weighs words and vector; its unweighed distance need
	// not follow it, so the page draws none (the payload keeps it).
	if strings.Contains(body, "distance 0.125") || strings.Contains(body, "smaller distance") {
		t.Errorf("a search by meaning draws a distance its order does not follow:\n%s", body)
	}
	if got := drawn(getAs(t, consulted, "ada@acme.example", "/?query=dry&mode=meaning&source=onedrive").Body.String(), "standup", "review"); len(got) != 1 || got[0] != "review" {
		t.Errorf("a search by meaning under onedrive draws %v, want review", got)
	}

	empty := getAs(t, page(fakeSemantic{}), "ada@acme.example", "/?query=dry&mode=meaning").Body.String()
	unasked := getAs(t, page(nil), "ada@acme.example", "/?query=dry&mode=meaning").Body.String()
	if !strings.Contains(empty, "No passage came near") || strings.Contains(empty, "did not run") {
		t.Errorf("consulted and empty is not drawn as no passages:\n%s", empty)
	}
	if !strings.Contains(unasked, "Meaning search did not run") || !strings.Contains(unasked, `href="./?mode=exact&amp;query=dry">Search exact words instead`) || strings.Contains(unasked, "No passage came near") {
		t.Errorf("an index not consulted is not drawn as that state:\n%s", unasked)
	}
	if strings.Contains(unasked, "this listener has no semantic index") {
		t.Errorf("a reason meant for the log reached a reader:\n%s", unasked)
	}

	// With a semantic index a search with no mode is by meaning, the
	// index's hybrid read; without one, by exact words.
	if unmoded := getAs(t, consulted, "ada@acme.example", "/?query=dry").Body.String(); !strings.Contains(unmoded, `<input type="hidden" name="mode" value="meaning">`) || !strings.Contains(unmoded, "text-embedding-005") {
		t.Errorf("a search with no mode beside a semantic index is not by meaning:\n%s", unmoded)
	}
	if unmoded := getAs(t, page(nil), "ada@acme.example", "/?query=soil").Body.String(); !strings.Contains(unmoded, `<input type="hidden" name="mode" value="exact">`) {
		t.Errorf("a search with no mode and no semantic index is not the exact one:\n%s", unmoded)
	}
	exact := getAs(t, consulted, "ada@acme.example", "/?query=soil&mode=exact").Body.String()
	if !strings.Contains(exact, `<input type="hidden" name="mode" value="exact">`) || strings.Contains(exact, "text-embedding-005") {
		t.Errorf("an exact search is not the exact one:\n%s", exact)
	}
	if strings.Contains(exact, "<select") {
		t.Errorf("a search offers a dropdown beside its line:\n%s", exact)
	}
	if rec := getAs(t, consulted, "ada@acme.example", "/?query=soil&mode=fuzzy"); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown mode = %d, want 400", rec.Code)
	}
}

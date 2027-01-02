package app

import (
	"context"
	"strings"
	"testing"

	grant "github.com/morris-frank/cappy/internal/grant/domain"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

type fakeCompleter struct {
	answer      string
	instruction string
	message     string
}

func (f *fakeCompleter) Complete(_ context.Context, instruction, message string) (string, error) {
	f.instruction, f.message = instruction, message
	return f.answer, nil
}

func (f *fakeCompleter) Model() string { return "test/model" }

var rubric = grant.Rubric{
	ID:        "invented",
	Scale:     grant.Scale{Min: 0, Max: 5, Step: 0.5},
	Threshold: 6,
	Criteria: []grant.Criterion{
		{Name: "Excellence", Weight: 1, Threshold: 3, Text: "Excellence", Sub: []string{"Ambition beyond the state of the art."}},
		{Name: "Impact", Weight: 1, Threshold: 3, Text: "Impact", Sub: []string{"Credible pathways to outcomes."}},
	},
}

// An invented draft debugs the grader; its score measures nothing.
const draft = "# Proposal\nOur sensor is the best in the world.\nWe will reach every farmer in Europe by 2027.\n"

func TestGradeScoresEveryCriterionAndKeepsOnlyQuotesTheDraftHolds(t *testing.T) {
	f := &fakeCompleter{answer: "```json\n" + `{"criteria":[
	  {"name":"Excellence","score":3.5,"justification":"j1","penalties":[
	    {"quote":"Our sensor is the best in the world.","reason":"unsupported superlative"},
	    {"quote":"Our sensor is certified.","reason":"not in the draft"}]},
	  {"name":"Impact","score":2.5,"justification":"j2","penalties":[
	    {"quote":"We will reach every farmer in Europe by 2027.","reason":"no pathway"}]}]}` + "\n```"}
	g, err := NewGrader(f).Grade(t.Context(), rubric, draft)
	if err != nil {
		t.Fatal(err)
	}
	if g.Total != 6 || g.Pass {
		t.Errorf("total %v pass %v, want 6 and a fail (Impact under 3)", g.Total, g.Pass)
	}
	if len(g.Criteria) != 2 || len(g.Criteria[0].Penalties) != 1 || g.Criteria[0].Penalties[0].Criterion != "Excellence" {
		t.Fatalf("criteria = %+v", g.Criteria)
	}
	if len(g.Dropped) != 1 || g.Dropped[0].Quote != "Our sensor is certified." {
		t.Errorf("dropped = %+v, want the invented quote", g.Dropped)
	}
	if !strings.Contains(f.instruction, "Ambition beyond the state of the art.") || !strings.Contains(f.message, "best in the world") {
		t.Error("the prompt must carry the funder's sub-criteria and the draft")
	}
	p := g.Provenance
	if p.Claim != provenance.Inferred || p.Model != "test/model" || p.PromptVersion == "" || len(p.Inputs) != 2 {
		t.Errorf("provenance = %+v, want inferred by test/model over draft and rubric", p)
	}
}

func TestGradeRefusesAnAnswerThatDoesNotScoreTheRubric(t *testing.T) {
	for name, answer := range map[string]string{
		"missing criterion": `{"criteria":[{"name":"Excellence","score":3}]}`,
		"off scale":         `{"criteria":[{"name":"Excellence","score":7},{"name":"Impact","score":3}]}`,
		"off step":          `{"criteria":[{"name":"Excellence","score":3.3},{"name":"Impact","score":3}]}`,
		"not json":          `I think it is good.`,
	} {
		if _, err := NewGrader(&fakeCompleter{answer: answer}).Grade(t.Context(), rubric, draft); err == nil {
			t.Errorf("%s: graded", name)
		}
	}
}

// A partner grading its own share of a consortium proposal names that share;
// the prompt tells the model to score only what those sections carry.
func TestGradeCarriesTheScope(t *testing.T) {
	f := &fakeCompleter{answer: `{"criteria":[{"name":"Excellence","score":3},{"name":"Impact","score":3}]}`}
	g, err := NewGrader(f).WithScope("WP3 and section 1.2").Grade(t.Context(), rubric, draft)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.instruction, "WP3 and section 1.2") || g.Scope != "WP3 and section 1.2" {
		t.Errorf("scope missing: grade %q, prompt %q", g.Scope, f.instruction)
	}
	if _, err := NewGrader(f).Grade(t.Context(), rubric, draft); err != nil || strings.Contains(f.instruction, "in scope") {
		t.Error("an unscoped grade must not mention a scope")
	}
}

// Package app grades a grant draft against a funder's published rubric
// through a model, and keeps only what the draft and the rubric support.
package app

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	grant "github.com/morris-frank/cappy/internal/grant/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

// Completer turns one instruction and one message into text; cmd/* hands it
// internal/llm's OpenRouter adapter.
type Completer interface {
	Complete(ctx context.Context, instruction, message string) (string, error)
}

// MaxDraftChars is a cost guard: a Horizon Part B at its page limit is
// well under it, and a file past it is refused before a model is paid.
const MaxDraftChars = 400000

// gradeInstruction anchors the model on the funder's words, asks it to score
// as an evaluator would, and to quote verbatim: a quote the draft does not
// hold is dropped, so paraphrase costs the model its finding.
const gradeInstruction = `You are an expert evaluator for a research funder. Score the proposal draft in the user message against the funder's published evaluation criteria below, exactly as a panel evaluator would: on the funder's scale, per criterion, considering every sub-criterion.

Rules:
- Judge only what the draft says. A claim without evidence in the draft is a weakness, not a strength; missing content scores as missing.
- For every weakness that cost points, quote the draft's sentence that caused it, copied character for character from the draft (one sentence or clause, not a paraphrase, not several sentences joined), with the reason it cost points under that criterion. A weakness that is an absence has no sentence; state it in the justification instead.
- Scores use the scale's step. Do not give credit for intentions the draft does not substantiate.
- Answer with one JSON object and nothing else, in this shape:
{"criteria":[{"name":"<criterion name exactly as given>","score":<number>,"justification":"<two to five sentences, as an evaluator's comment>","penalties":[{"quote":"<verbatim sentence from the draft>","reason":"<why it cost points>"}]}]}

`

// Grade is one draft's grade under one rubric: an inferred claim, with the
// quotes the model gave that the draft does not hold kept apart.
type Grade struct {
	RubricID     string           `json:"rubricId"`
	RubricSource string           `json:"rubricSource,omitempty"`
	Scope        string           `json:"scope,omitempty"`
	DraftSHA256  string           `json:"draftSha256"`
	At           time.Time        `json:"at,omitzero"`
	Criteria     []CriterionScore `json:"criteria"`
	Total        float64          `json:"total"`
	Pass         bool             `json:"passesThresholds"`
	Dropped      []grant.Penalty  `json:"droppedUnverifiedQuotes,omitempty"`
	Provenance   provenance.Block `json:"provenance"`
}

// CriterionScore is one criterion's score and the sentences that cost it.
type CriterionScore struct {
	Name          string          `json:"name"`
	Score         float64         `json:"score"`
	Justification string          `json:"justification"`
	Penalties     []grant.Penalty `json:"penalties,omitempty"`
}

// Grader grades drafts through a Completer.
type Grader struct {
	completer Completer
	scope     string
}

// WithScope narrows the grade to the sections scope names, as when one
// partner grades its own contribution to a consortium proposal: gaps other
// sections own cost no points.
func (g *Grader) WithScope(scope string) *Grader {
	g.scope = strings.TrimSpace(scope)
	return g
}

// NewGrader builds a Grader over the port that answers it.
func NewGrader(c Completer) *Grader { return &Grader{completer: c} }

// Grade scores draft against r. An answer that leaves a criterion unscored or
// scores off the rubric's scale is an error, never a partial grade.
func (g *Grader) Grade(ctx context.Context, r grant.Rubric, draft string) (Grade, error) {
	if strings.TrimSpace(draft) == "" {
		return Grade{}, fmt.Errorf("grade: the draft is empty")
	}
	if n := utf8.RuneCountInString(draft); n > MaxDraftChars {
		return Grade{}, fmt.Errorf("grade: the draft is %d characters, over the %d limit", n, MaxDraftChars)
	}
	instruction := gradeInstruction + criteriaText(r)
	if g.scope != "" {
		instruction += "\nOnly these sections are in scope: " + g.scope + "\nThe rest of the proposal is written by others. Score each criterion only on what the sections in scope are responsible for; a gap another section owns costs no points. Quote penalised sentences verbatim, as above.\n"
	}
	answer, err := g.completer.Complete(ctx, instruction, draft)
	if err != nil {
		return Grade{}, fmt.Errorf("grade: %w", err)
	}
	var parsed struct {
		Criteria []CriterionScore `json:"criteria"`
	}
	if err := json.Unmarshal([]byte(jsonObject(answer)), &parsed); err != nil {
		return Grade{}, fmt.Errorf("grade: the model's answer is not the JSON asked for: %w", err)
	}
	byName := map[string]CriterionScore{}
	for _, c := range parsed.Criteria {
		byName[c.Name] = c
	}
	rubricJSON, _ := json.Marshal(r)
	out := Grade{
		RubricID: r.ID, RubricSource: r.Source, Scope: g.scope, DraftSHA256: contenthash.String(draft),
		Provenance: provenance.Block{
			Claim: provenance.Inferred, Model: modelOf(g.completer), PromptVersion: provenance.Prompt(gradeInstruction),
			Inputs: []string{contenthash.String(draft), contenthash.String(string(rubricJSON))},
		}.Stamped(),
	}
	scores := map[string]float64{}
	for _, c := range r.Criteria {
		s, ok := byName[c.Name]
		if !ok {
			return Grade{}, fmt.Errorf("grade: the model left %q unscored", c.Name)
		}
		if s.Score < r.Scale.Min || s.Score > r.Scale.Max || (r.Scale.Step > 0 && !onStep(s.Score-r.Scale.Min, r.Scale.Step)) {
			return Grade{}, fmt.Errorf("grade: %q scored %v, off the scale %v to %v in steps of %v", c.Name, s.Score, r.Scale.Min, r.Scale.Max, r.Scale.Step)
		}
		for i := range s.Penalties {
			s.Penalties[i].Criterion = c.Name
		}
		kept, dropped := grant.VerifyQuotes(draft, s.Penalties)
		s.Penalties = kept
		out.Dropped = append(out.Dropped, dropped...)
		out.Criteria = append(out.Criteria, s)
		scores[c.Name] = s.Score
	}
	out.Total, out.Pass = r.Total(scores)
	return out, nil
}

func onStep(v, step float64) bool {
	n := v / step
	return math.Abs(n-math.Round(n)) < 1e-9
}

// criteriaText is the rubric in the funder's words, as the prompt carries it.
func criteriaText(r grant.Rubric) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Funder's criteria: %s\nScale: %v to %v", r.Name, r.Scale.Min, r.Scale.Max)
	if r.Scale.Step > 0 {
		fmt.Fprintf(&b, " in steps of %v", r.Scale.Step)
	}
	b.WriteString("\n")
	keys := make([]string, 0, len(r.ScoreMeanings))
	for k := range r.ScoreMeanings {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		fmt.Fprintf(&b, "  %s: %s\n", k, r.ScoreMeanings[k])
	}
	for _, c := range r.Criteria {
		fmt.Fprintf(&b, "\nCriterion: %s (weight %v", c.Name, c.Weight)
		if c.Threshold > 0 {
			fmt.Fprintf(&b, ", threshold %v", c.Threshold)
		}
		fmt.Fprintf(&b, ")\n%s\n", c.Text)
		for _, s := range c.Sub {
			fmt.Fprintf(&b, "- %s\n", s)
		}
	}
	return b.String()
}

// jsonObject is the answer from its first brace to its last, which drops a
// fence or a sentence a model wrapped the object in.
func jsonObject(answer string) string {
	i, j := strings.Index(answer, "{"), strings.LastIndex(answer, "}")
	if i < 0 || j < i {
		return answer
	}
	return answer[i : j+1]
}

func modelOf(port any) string {
	if named, ok := port.(interface{ Model() string }); ok {
		return named.Model()
	}
	return ""
}

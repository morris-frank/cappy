// Package domain is a grant application's rules, as a funder publishes them:
// the rubric its evaluators score against, the formal rules a submission
// must pass, and the measures that say whether a grader's scores rank
// applications as their outcomes did.
package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

// Rubric is a funder's published evaluation criteria. Text and Sub are the
// funder's own words, which a grader is anchored on; Source is where they
// were published, so a score can be traced to the criteria it applied.
type Rubric struct {
	ID            string            `json:"id"`
	Name          string            `json:"name,omitempty"`
	Source        string            `json:"source,omitempty"`
	Scale         Scale             `json:"scale"`
	Threshold     float64           `json:"threshold,omitempty"`
	Criteria      []Criterion       `json:"criteria"`
	ScoreMeanings map[string]string `json:"scoreMeanings,omitempty"`
}

// Scale is the range one criterion is scored on, in steps of Step where the
// funder scores in steps (Horizon Europe: 0 to 5 in halves).
type Scale struct {
	Min  float64 `json:"min"`
	Max  float64 `json:"max"`
	Step float64 `json:"step,omitempty"`
}

// Criterion is one scored criterion: its weight in the total, the score
// under which a proposal fails it, and its sub-criteria.
type Criterion struct {
	Name      string   `json:"name"`
	Weight    float64  `json:"weight"`
	Threshold float64  `json:"threshold,omitempty"`
	Text      string   `json:"text"`
	Sub       []string `json:"sub,omitempty"`
}

// ParseRubric reads a rubric file and refuses one that cannot be scored.
func ParseRubric(raw []byte) (Rubric, error) {
	var r Rubric
	if err := json.Unmarshal(raw, &r); err != nil {
		return Rubric{}, fmt.Errorf("rubric: %w", err)
	}
	switch {
	case r.ID == "":
		return Rubric{}, errors.New("rubric: no id")
	case len(r.Criteria) == 0:
		return Rubric{}, errors.New("rubric: no criteria")
	case r.Scale.Max <= r.Scale.Min:
		return Rubric{}, errors.New("rubric: no scale (max must exceed min)")
	}
	for _, c := range r.Criteria {
		if c.Name == "" || strings.TrimSpace(c.Text) == "" || c.Weight <= 0 {
			return Rubric{}, fmt.Errorf("rubric: criterion %q needs a name, the funder's text and a positive weight", c.Name)
		}
	}
	return r, nil
}

// Total is the weighted sum of scores, and whether every criterion and the
// total meet their thresholds. A criterion without a score counts as failed.
func (r Rubric) Total(scores map[string]float64) (float64, bool) {
	total, pass := 0.0, true
	for _, c := range r.Criteria {
		s, ok := scores[c.Name]
		if !ok || s < c.Threshold {
			pass = false
		}
		total += c.Weight * s
	}
	return total, pass && total >= r.Threshold
}

// Penalty is one sentence of a draft that cost points under a criterion,
// quoted verbatim, and why.
type Penalty struct {
	Criterion string `json:"criterion,omitempty"`
	Quote     string `json:"quote"`
	Reason    string `json:"reason"`
}

var space = regexp.MustCompile(`\s+`)

// normal folds whitespace and typographic quotes, which a model reproduces
// inconsistently; every other difference is a different sentence.
func normal(s string) string {
	s = strings.NewReplacer("\u2018", "'", "\u2019", "'", "\u201c", `"`, "\u201d", `"`, "**", "", "*", "", "_", "").Replace(s)
	return strings.TrimSpace(space.ReplaceAllString(s, " "))
}

// VerifyQuotes keeps the penalties whose quote the draft contains and drops
// the rest: a sentence the draft does not say cost it nothing.
func VerifyQuotes(draft string, penalties []Penalty) (kept, dropped []Penalty) {
	d := normal(draft)
	for _, p := range penalties {
		if q := normal(p.Quote); q != "" && strings.Contains(d, q) {
			kept = append(kept, p)
		} else {
			dropped = append(dropped, p)
		}
	}
	return kept, dropped
}

package domain

import (
	"strings"
	"testing"
)

const draft = `# Invented proposal

## 1 Excellence
We propose a thing.

## 2 Impact
It matters.

## Budget

| Item | Cost (EUR) | Share % |
|---|---|---|
| Personnel | 1,000 | 50 |
| Travel | 600 | 30 |
| Equipment | 400 | 20 |
| **Total** | 2,000 | 100 |
`

func status(results []RuleResult, rule string) Status {
	for _, r := range results {
		if strings.HasPrefix(r.Rule, rule) {
			return r.Status
		}
	}
	return ""
}

func TestComplianceSectionsAndWords(t *testing.T) {
	rules := Rules{
		MaxWords:         1000,
		RequiredSections: []string{"Excellence", "Impact", "Implementation"},
	}
	got := Check(draft, rules)
	if s := status(got, "words"); s != Pass {
		t.Errorf("words: %s, want pass", s)
	}
	if s := status(got, "section Excellence"); s != Pass {
		t.Errorf("section Excellence: %s, want pass", s)
	}
	if s := status(got, "section Implementation"); s != Fail {
		t.Errorf("section Implementation: %s, want fail", s)
	}
	if s := status(Check(draft, Rules{MaxWords: 10}), "words"); s != Fail {
		t.Errorf("a draft over MaxWords: %s, want fail", s)
	}
}

func TestComplianceBudgetArithmetic(t *testing.T) {
	if s := status(Check(draft, Rules{Budget: true}), "budget"); s != Pass {
		t.Fatalf("budget: %s, want pass", s)
	}
	wrong := strings.Replace(draft, "| **Total** | 2,000 |", "| **Total** | 2,100 |", 1)
	got := Check(wrong, Rules{Budget: true})
	if s := status(got, "budget"); s != Fail {
		t.Fatalf("budget with a wrong total: %s, want fail", s)
	}
	wrongShare := strings.Replace(draft, "| 400 | 20 |", "| 400 | 25 |", 1)
	if s := status(Check(wrongShare, Rules{Budget: true}), "budget"); s != Fail {
		t.Fatalf("budget with shares not summing to 100: %s, want fail", s)
	}
	// Unknown is not zero: no table with a total is unchecked, not passed.
	if s := status(Check("# nothing\n", Rules{Budget: true}), "budget"); s != Unknown {
		t.Fatalf("budget with no table: %s, want unknown", s)
	}
}

func TestComplianceEligibilityIsDeclared(t *testing.T) {
	rules := Rules{Eligibility: Eligibility{
		Required: []string{"established in a member state", "SME"},
		Declared: map[string]bool{"established in a member state": true, "SME": false},
	}}
	got := Check(draft, rules)
	if s := status(got, "eligibility established"); s != Pass {
		t.Errorf("declared true: %s, want pass", s)
	}
	if s := status(got, "eligibility SME"); s != Fail {
		t.Errorf("declared false: %s, want fail", s)
	}
	delete(rules.Eligibility.Declared, "SME")
	if s := status(Check(draft, rules), "eligibility SME"); s != Unknown {
		t.Errorf("undeclared: %s, want unknown", s)
	}
}

func TestCompliancePagesAreAnEstimate(t *testing.T) {
	got := Check(draft, Rules{MaxPages: 1, WordsPerPage: 500})
	if s := status(got, "pages"); s != Pass {
		t.Fatalf("pages: %s, want pass", s)
	}
	if !strings.Contains(got[0].Detail, "estimate") {
		t.Fatalf("a page count from words must say it is an estimate: %q", got[0].Detail)
	}
	if s := status(Check(draft, Rules{MaxPages: 1}), "pages"); s != Unknown {
		t.Fatalf("pages without words per page: %s, want unknown", s)
	}
}

// A public proposal's budget mixed "3,104.45" with "20 104,45" in one table;
// both are one number, and the table adds up.
func TestBudgetReadsBothDecimalConventions(t *testing.T) {
	table := "| Item | Cost |\n|---|---|\n| A | 10,000 |\n| B | 3,104.45 |\n| C | 5 195,55 |\n| Total | 18 300,00 |\n"
	if got := Check(table, Rules{Budget: true}); got[0].Status != Pass {
		t.Fatalf("budget: %+v, want pass", got[0])
	}
}

// A subtotal row the table does not label as one ("Direct costs") equals the
// rows above it; it is not one more cost to add into the total.
func TestBudgetRecognisesAnUnlabelledSubtotal(t *testing.T) {
	table := "| Item | Cost |\n|---|---|\n| A | 1 |\n| B | 2 |\n| Direct costs | 3 |\n| Indirect | 1 |\n| Total | 4 |\n"
	if got := Check(table, Rules{Budget: true}); got[0].Status != Pass {
		t.Fatalf("budget: %+v, want pass", got[0])
	}
	// A real cost that happens to equal the rows above it still counts.
	table = "| Item | Cost |\n|---|---|\n| A | 1 |\n| B | 2 |\n| C | 3 |\n| Total | 6 |\n"
	if got := Check(table, Rules{Budget: true}); got[0].Status != Pass {
		t.Fatalf("budget: %+v, want pass", got[0])
	}
	table = "| Item | Cost |\n|---|---|\n| A | 1 |\n| B | 2 |\n| Direct costs | 3 |\n| Indirect | 1 |\n| Total | 5 |\n"
	if got := Check(table, Rules{Budget: true}); got[0].Status != Fail {
		t.Fatalf("budget: %+v, want fail", got[0])
	}
}

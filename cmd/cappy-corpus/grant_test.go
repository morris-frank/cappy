package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	grantapp "github.com/morris-frank/cappy/internal/grant/app"
)

func writeFile(t *testing.T, name, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// Invented fixtures debug the commands; no score here is a measurement.
func TestGrantComplyPrintsARowPerRule(t *testing.T) {
	draft := writeFile(t, "draft.md", "# Excellence\n\n| Item | EUR |\n|---|---|\n| A | 1 |\n| B | 2 |\n| Total | 4 |\n")
	rules := writeFile(t, "rules.json", `{"requiredSections":["Excellence","Impact"],"budget":true}`)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"grant", "comply", draft, "--rules", rules}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"section Excellence  pass", "section Impact      fail", "budget arithmetic   fail"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout lacks %q:\n%s", want, out)
		}
	}
}

func TestGrantBacktestReportsSpearmanAndTopK(t *testing.T) {
	pred := writeFile(t, "pred.tsv", "# id score\na 12\nb 9.5\nc 7\nonly-predicted 3\n")
	out := writeFile(t, "out.tsv", "a 1\nb 0\nc 0\n")
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"grant", "backtest", "--predictions", pred, "--outcomes", out, "--k", "1"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{"applications\t3", "spearman\t0.866", "top-1 accuracy\t1.000"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout.String())
		}
	}
}

func TestGrantBacktestRefusesAMalformedLine(t *testing.T) {
	pred := writeFile(t, "pred.tsv", "a twelve\n")
	out := writeFile(t, "out.tsv", "a 1\n")
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"grant", "backtest", "--predictions", pred, "--outcomes", out}, &stdout, &stderr); code != 2 {
		t.Fatalf("exit %d, want 2: %s", code, stderr.String())
	}
}

type cannedCompleter struct{ answer string }

func (c cannedCompleter) Complete(context.Context, string, string) (string, error) {
	return c.answer, nil
}

func (cannedCompleter) Model() string { return "test/model" }

const inventedRubric = `{"id":"invented","scale":{"min":0,"max":5,"step":0.5},"threshold":6,
 "criteria":[{"name":"Excellence","weight":1,"threshold":3,"text":"Excellence"},{"name":"Impact","weight":1,"threshold":3,"text":"Impact"}]}`

func TestGrantGradeRecordsThePredictionOnceAndNamesTheCostlySentences(t *testing.T) {
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "test")
	newGradeCompleter = func(string) grantapp.Completer {
		return cannedCompleter{`{"criteria":[{"name":"Excellence","score":4,"justification":"clear","penalties":[{"quote":"It is the best.","reason":"unsupported"}]},{"name":"Impact","score":3,"justification":"ok"}]}`}
	}
	t.Cleanup(func() { newGradeCompleter = defaultGradeCompleter })
	draft := writeFile(t, "draft.md", "# Excellence\nIt is the best.\n")
	rubric := writeFile(t, "rubric.json", inventedRubric)
	record := filepath.Join(t.TempDir(), "prediction.json")

	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"grant", "grade", draft, "--rubric", rubric, "--record", record}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	for _, want := range []string{"Excellence", "4", "total 7", "It is the best.", "unsupported"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout lacks %q:\n%s", want, stdout.String())
		}
	}
	raw, err := os.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	var g grantapp.Grade
	if err := json.Unmarshal(raw, &g); err != nil || g.At.IsZero() || g.DraftSHA256 == "" || g.Provenance.Model != "test/model" {
		t.Fatalf("record = %s (%v), want a dated grade naming its model and draft", raw, err)
	}
	// A prediction recorded before a submission is never rewritten.
	if code := run(t.Context(), []string{"grant", "grade", draft, "--rubric", rubric, "--record", record}, &stdout, &stderr); code != 5 {
		t.Fatalf("second record: exit %d, want 5", code)
	}
}

func TestGrantGradeWithoutAKeyIsExitFour(t *testing.T) {
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "")
	t.Setenv("OPENROUTER_API_KEY", "")
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())
	draft := writeFile(t, "draft.md", "# x\n")
	rubric := writeFile(t, "rubric.json", inventedRubric)
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"grant", "grade", draft, "--rubric", rubric}, &stdout, &stderr); code != 4 {
		t.Fatalf("exit %d, want 4: %s", code, stderr.String())
	}
}

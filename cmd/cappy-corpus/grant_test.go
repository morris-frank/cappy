package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

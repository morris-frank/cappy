package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	grantapp "github.com/morris-frank/cappy/internal/grant/app"
	grant "github.com/morris-frank/cappy/internal/grant/domain"
	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// The grant area is cappy-corpus's rather than the desk's: grading asks a
// model, the desk may not link internal/llm (CAPPY_OPENROUTER_API_KEY is not
// the desk's), and a grant draft is written from what custody holds. Comply
// and backtest need no key and sit beside the grader, so one area is one place.

// gradeModel judges a whole proposal against a funder's criteria, which is
// not the reshaping the adapter's small default is for. It takes no
// temperature on OpenRouter (its model list, read 2027-01-02), so two
// grades of one draft may differ: a backtest grades each draft once.
const gradeModel = "anthropic/claude-sonnet-5.6"

func defaultGradeCompleter(apiKey string) grantapp.Completer {
	return llmopenrouter.New(apiKey, llmopenrouter.WithModel(gradeModel))
}

// newGradeCompleter is a variable so tests grade without a paid call.
var newGradeCompleter = defaultGradeCompleter

func newGrantGradeCmd() *cobra.Command {
	var rubricPath, record, scope string
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "grant-grade")
	cmd.Long = "Score a markdown draft against a funder's published evaluation criteria (a JSON\n" +
		"rubric: criteria, sub-criteria in the funder's words, weights, scale, thresholds)\n" +
		"through a model, and list per criterion the draft's sentences that cost points.\n" +
		"A quoted sentence the draft does not contain is dropped and counted. The grade is\n" +
		"a model's inference, never an evaluator's score. --record writes it, dated, to a\n" +
		"new file: a prediction made before a submission is never rewritten (exit 5)."
	cmd.Flags().StringVar(&rubricPath, "rubric", "", "the funder's criteria, as JSON")
	cmd.Flags().StringVar(&record, "record", "", "write the dated grade to this new file")
	cmd.Flags().StringVar(&scope, "scope", "", "the sections in scope, when grading one partner's share of a proposal")
	cmd.Flags().BoolVar(&asJSON, "json", false, "write the grade as JSON instead of text")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if rubricPath == "" {
			return cli.InvalidInvocation(cmd, "name the funder's --rubric")
		}
		draft, err := os.ReadFile(args[0])
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("grade: %w", err))
		}
		raw, err := os.ReadFile(rubricPath)
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("grade: %w", err))
		}
		rubric, err := grant.ParseRubric(raw)
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, err)
		}
		// Refused before a model is paid; WriteNew below is what guarantees it.
		if record != "" {
			if _, err := os.Stat(record); err == nil {
				return cli.NewExitError(exitConflict, fmt.Errorf("grade: %s already holds a prediction", record))
			}
		}
		apiKey, err := secrets.Resolve(openrouterCredentialNames...)
		if err != nil {
			return cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("grade: %w", err))
		}
		g, err := grantapp.NewGrader(newGradeCompleter(apiKey)).WithScope(scope).Grade(cmd.Context(), rubric, string(draft))
		if err != nil {
			return err
		}
		g.At = time.Now().UTC()
		out, err := json.MarshalIndent(g, "", "  ")
		if err != nil {
			return err
		}
		if record != "" {
			if err := atomicfile.WriteNew(record, append(out, '\n'), 0o644); err != nil {
				if errors.Is(err, atomicfile.ErrExists) {
					return cli.NewExitError(exitConflict, fmt.Errorf("grade: %s already holds a prediction", record))
				}
				return fmt.Errorf("grade: %w", err)
			}
		}
		if asJSON {
			cli.Writef(cmd.OutOrStdout(), "%s\n", out)
			return nil
		}
		writeGrade(cmd.OutOrStdout(), rubric, g)
		return nil
	}
	return cmd
}

func writeGrade(w io.Writer, r grant.Rubric, g grantapp.Grade) {
	cli.Writef(w, "%s — inferred by %s\n", r.ID, g.Provenance.Model)
	for i, c := range g.Criteria {
		cli.Writef(w, "\n%s: %v / %v (threshold %v)\n%s\n", c.Name, c.Score, r.Scale.Max, r.Criteria[i].Threshold, c.Justification)
		for _, p := range c.Penalties {
			cli.Writef(w, "  - \"%s\" — %s\n", p.Quote, p.Reason)
		}
	}
	verdict := "meets every threshold"
	if !g.Pass {
		verdict = "under a threshold"
	}
	cli.Writef(w, "\ntotal %v (overall threshold %v): %s\n", g.Total, r.Threshold, verdict)
	if n := len(g.Dropped); n > 0 {
		cli.Writef(w, "%d quoted sentence(s) the draft does not contain were dropped\n", n)
	}
}

func newGrantComplyCmd() *cobra.Command {
	var rulesPath string
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "grant-comply")
	cmd.Long = "Check a markdown draft against a call's formal rules (a JSON file): a word or\n" +
		"page limit, required section headings, budget tables whose total rows must equal\n" +
		"their rows' sum (and % columns 100), and eligibility facts a person declared.\n" +
		"Each rule passes, fails, or is unknown where the draft gives nothing to check;\n" +
		"a page count from markdown is an estimate, and says so."
	cmd.Flags().StringVar(&rulesPath, "rules", "", "the call's rules, as JSON")
	cmd.Flags().BoolVar(&asJSON, "json", false, "write JSON instead of a table")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		if rulesPath == "" {
			return cli.InvalidInvocation(cmd, "name the call's --rules")
		}
		draft, err := os.ReadFile(args[0])
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("comply: %w", err))
		}
		raw, err := os.ReadFile(rulesPath)
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("comply: %w", err))
		}
		rules, err := grant.ParseRules(raw)
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, err)
		}
		results := grant.Check(string(draft), rules)
		if asJSON {
			return json.NewEncoder(cmd.OutOrStdout()).Encode(results)
		}
		tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 0, 2, ' ', 0)
		cli.Writef(tw, "rule\tstatus\tdetail\n")
		for _, r := range results {
			cli.Writef(tw, "%s\t%s\t%s\n", r.Rule, r.Status, r.Detail)
		}
		return tw.Flush()
	}
	return cmd
}

func newGrantBacktestCmd() *cobra.Command {
	var predictions, outcomes string
	var k int
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "grant-backtest")
	cmd.Long = "Compare a grader's predicted scores with applications' outcomes. Each file holds\n" +
		"one application a line, its id and a number (higher is better; an outcome may be\n" +
		"a tier such as 2 funded, 1 shortlisted, 0 rejected), # for a comment. Reports\n" +
		"Spearman's rank correlation and top-k accuracy over the ids both files hold."
	cmd.Flags().StringVar(&predictions, "predictions", "", "predicted scores, id and score a line")
	cmd.Flags().StringVar(&outcomes, "outcomes", "", "outcomes, id and value a line")
	cmd.Flags().IntVar(&k, "k", 3, "how many top-ranked applications top-k accuracy compares")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if predictions == "" || outcomes == "" {
			return cli.InvalidInvocation(cmd, "name --predictions and --outcomes")
		}
		pred, err := readScores(predictions)
		if err != nil {
			return err
		}
		out, err := readScores(outcomes)
		if err != nil {
			return err
		}
		rho, n := grant.Spearman(pred, out)
		cli.Writef(cmd.OutOrStdout(), "applications\t%d\nspearman\t%s\ntop-%d accuracy\t%s\n", n, undefined(rho), k, undefined(grant.TopK(pred, out, k)))
		return nil
	}
	return cmd
}

// undefined draws NaN as a dash: an undefined correlation is not zero.
func undefined(v float64) string {
	if math.IsNaN(v) {
		return "–"
	}
	return strconv.FormatFloat(v, 'f', 3, 64)
}

func readScores(path string) (map[string]float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("backtest: %w", err))
	}
	defer func() { _ = f.Close() }()
	return parseScores(f, path)
}

func parseScores(r io.Reader, name string) (map[string]float64, error) {
	scores := map[string]float64{}
	sc := bufio.NewScanner(r)
	for line := 1; sc.Scan(); line++ {
		t := strings.TrimSpace(sc.Text())
		if t == "" || strings.HasPrefix(t, "#") {
			continue
		}
		fields := strings.Fields(t)
		v, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		if len(fields) < 2 || err != nil {
			return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("backtest: %s:%d: want an id and a number", name, line))
		}
		id := strings.Join(fields[:len(fields)-1], " ")
		if _, dup := scores[id]; dup {
			return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("backtest: %s:%d: %q appears twice", name, line, id))
		}
		scores[id] = v
	}
	return scores, sc.Err()
}

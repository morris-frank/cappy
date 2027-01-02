package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/grant/adapter/bmftr"
	"github.com/morris-frank/cappy/internal/grant/adapter/rvo"
	"github.com/morris-frank/cappy/internal/grant/adapter/sedia"
	"github.com/morris-frank/cappy/internal/grant/app"
	"github.com/morris-frank/cappy/internal/grant/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/provenance"
)

func newGrantWatchCmd() *cobra.Command {
	var profilePath, since string
	var limit int
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "grant-watch")
	cmd.Long = "Read open calls from the EU Funding & Tenders portal (Horizon Europe, LIFE,\n" +
		"Digital Europe), the German research ministry's announcements and RVO's scheme\n" +
		"list, and rank them by which of a capability profile's statements each call's\n" +
		"text needs and whether the profile holds evidence for it. The match is by the\n" +
		"profile's terms alone: what a call needs beyond them is not assessed. A source\n" +
		"that fails is said, not counted as having no calls.\n" +
		"--since keeps calls opened on or after a date, where the source gives one."
	cmd.Flags().StringVar(&profilePath, "profile", "", "the capability profile (markdown: ## capability, terms:, - evidence)")
	cmd.Flags().StringVar(&since, "since", "", "keep calls opened on or after this date (YYYY-MM-DD)")
	cmd.Flags().IntVar(&limit, "limit", 40, "rank at most this many calls")
	cmd.Flags().BoolVar(&asJSON, "json", false, "write JSON instead of markdown")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if profilePath == "" {
			return cli.InvalidInvocation(cmd, "name a capability --profile")
		}
		raw, err := os.ReadFile(profilePath) //nolint:gosec // a profile the operator named
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("watch: %w", err))
		}
		profile, err := domain.ParseProfile(string(raw))
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, err)
		}
		now := time.Now().UTC()
		var from time.Time
		if since != "" {
			if from, err = time.Parse(time.DateOnly, since); err != nil {
				return cli.InvalidInvocation(cmd, "--since is YYYY-MM-DD")
			}
		}
		// BMFTR's listing is walked back two years unless --since says less: a
		// call with no deadline can stay open that long.
		floor := now.AddDate(-2, 0, 0)
		if from.After(floor) {
			floor = from
		}
		client := httpx.New(httpx.WithTimeout(2 * time.Minute))
		sources := []app.Source{
			sedia.New(client, sedia.DefaultBase),
			bmftr.New(client, bmftr.DefaultBase, floor, now),
			rvo.New(client, rvo.DefaultBase),
		}
		report, err := app.Watch(cmd.Context(), sources, profile, now, from)
		if errors.Is(err, app.ErrNoSource) {
			return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("%w: %v", err, report.Sources))
		}
		if err != nil {
			return err
		}
		if asJSON {
			report.Fits = report.Fits[:min(limit, len(report.Fits))]
			return json.NewEncoder(cmd.OutOrStdout()).Encode(struct {
				app.Report
				Provenance provenance.Block `json:"provenance"`
			}{report, provenance.Block{
				Claim: provenance.Derived, Converter: "keyword match",
				Inputs: []string{contenthash.String(string(raw))},
			}.Stamped()})
		}
		writeWatch(cmd.OutOrStdout(), report, limit)
		return nil
	}
	return cmd
}

// writeWatch renders a watch as markdown, best fit first.
func writeWatch(w io.Writer, r app.Report, limit int) {
	day := func(t time.Time) string {
		if t.IsZero() {
			return "unknown"
		}
		return t.Format(time.DateOnly)
	}
	or := func(s string) string {
		if s == "" {
			return "unknown"
		}
		return s
	}
	cli.Writef(w, "Sources:\n\n")
	for _, s := range r.Sources {
		if s.Err != "" {
			cli.Writef(w, "- %s: not consulted (%s)\n", s.Source, s.Err)
		} else {
			cli.Writef(w, "- %s: %d open calls\n", s.Source, s.Calls)
		}
	}
	cli.Writef(w, "\n%d of %d open calls need at least one evidenced capability. Fit is a keyword match of the profile's terms against each call's published text; a call's needs outside the profile are not assessed.\n", len(r.Fits), r.Open)
	for i, f := range r.Fits {
		if i == limit {
			cli.Writef(w, "\n%d further matching calls not shown (--limit).\n", len(r.Fits)-limit)
			break
		}
		c := f.Call
		cli.Writef(w, "\n## %d. %s\n\n", i+1, c.Title)
		cli.Writef(w, "%s · %s · %s · %s\n\n", c.ID, c.Funder, or(c.Programme), or(c.Action))
		cli.Writef(w, "Opens %s · deadline %s · budget %s · %s\n\n", day(c.Opens), day(c.Deadline), or(c.Budget), c.URL)
		cli.Writef(w, "Evidenced (%d):\n\n", len(f.Evidenced))
		for _, m := range f.Evidenced {
			cli.Writef(w, "- **%s** (%s): “%s”. Evidence: %s\n", m.Capability, strings.Join(m.Terms, ", "), m.Quote, strings.Join(m.Evidence, "; "))
		}
		if len(f.Unevidenced) > 0 {
			cli.Writef(w, "\nNeeded, no evidence (%d):\n\n", len(f.Unevidenced))
			for _, m := range f.Unevidenced {
				cli.Writef(w, "- **%s** (%s): “%s”\n", m.Capability, strings.Join(m.Terms, ", "), m.Quote)
			}
		}
	}
}

package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/grant/app"
	"github.com/morris-frank/cappy/internal/grant/domain"
)

func TestGrantWatchNeedsAProfile(t *testing.T) {
	cmd := newRootCmd()
	cmd.SetArgs([]string{"grant", "watch"})
	cmd.SetOut(&bytes.Buffer{})
	cmd.SetErr(&bytes.Buffer{})
	if err := cmd.Execute(); err == nil || !strings.Contains(err.Error(), "--profile") {
		t.Fatalf("err = %v, want a refusal naming --profile", err)
	}
}

func TestWriteWatchSaysEvidenceGapsAndUnconsultedSources(t *testing.T) {
	deadline, _ := time.Parse("2006-01-02", "2027-03-01")
	r := app.Report{
		Open: 3,
		Sources: []app.SourceResult{
			{Source: "A", Calls: 3},
			{Source: "B", Err: "b: 503"},
		},
		Fits: []domain.Fit{{
			Call:        domain.Call{ID: "X-1", Funder: "F", Title: "Invented call", Deadline: deadline, URL: "https://example.org/x"},
			Evidenced:   []domain.Match{{Capability: "Rivers", Terms: []string{"river"}, Quote: "map the river", Evidence: []string{"report: r.md"}}},
			Unevidenced: []domain.Match{{Capability: "Trials", Terms: []string{"trial"}, Quote: "a trial"}},
		}},
	}
	var out bytes.Buffer
	writeWatch(&out, r, 10)
	got := out.String()
	for _, want := range []string{"Invented call", "2027-03-01", "Rivers", "report: r.md", "Trials", "B: not consulted (b: 503)", "not assessed"} {
		if !strings.Contains(got, want) {
			t.Errorf("markdown lacks %q:\n%s", want, got)
		}
	}
}

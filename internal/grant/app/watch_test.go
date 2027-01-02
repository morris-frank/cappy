package app_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/grant/app"
	"github.com/morris-frank/cappy/internal/grant/domain"
)

type fake struct {
	name  string
	calls []domain.Call
	err   error
}

func (f fake) Name() string                                { return f.name }
func (f fake) Open(context.Context) ([]domain.Call, error) { return f.calls, f.err }

func day(s string) time.Time { t, _ := time.Parse("2006-01-02", s); return t }

func TestWatchKeepsOpenCallsAndReportsAFailedSourceAsUnconsulted(t *testing.T) {
	p, err := domain.ParseProfile("## Rivers\nterms: river\n- report: r.md\n")
	if err != nil {
		t.Fatal(err)
	}
	now := day("2027-01-02")
	sources := []app.Source{
		fake{name: "a", calls: []domain.Call{
			{ID: "closed", Topic: "river", Deadline: day("2026-12-01")},
			{ID: "open", Topic: "river", Deadline: day("2027-03-01"), Opens: day("2026-11-01")},
			{ID: "undated", Topic: "river"},
			{ID: "old", Topic: "river", Opens: day("2026-01-01"), Deadline: day("2027-06-01")},
			{ID: "open", Topic: "river", Deadline: day("2027-03-01")}, // a source's duplicate
		}},
		fake{name: "b", err: errors.New("refused")},
	}
	r, err := app.Watch(context.Background(), sources, p, now, day("2026-06-01"))
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, f := range r.Fits {
		ids = append(ids, f.Call.ID)
	}
	if len(ids) != 2 || ids[0] != "open" || ids[1] != "undated" {
		t.Errorf("fits = %v, want [open undated]", ids)
	}
	if r.Sources[0].Calls != 2 || r.Sources[0].Err != "" {
		t.Errorf("source a = %+v, want 2 open calls kept", r.Sources[0])
	}
	if r.Sources[1].Err == "" {
		t.Errorf("source b's failure is not said: %+v", r.Sources[1])
	}
}

func TestWatchFailsWhenNoSourceAnswers(t *testing.T) {
	p, _ := domain.ParseProfile("## Rivers\nterms: river\n- r.md\n")
	_, err := app.Watch(context.Background(), []app.Source{fake{name: "a", err: errors.New("down")}}, p, day("2027-01-02"), time.Time{})
	if !errors.Is(err, app.ErrNoSource) {
		t.Fatalf("err = %v, want ErrNoSource", err)
	}
}

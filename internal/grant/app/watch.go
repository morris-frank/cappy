package app

// Watching: funders' open calls, ranked against a capability profile.

import (
	"context"
	"errors"
	"time"

	"github.com/morris-frank/cappy/internal/grant/domain"
)

// Source is one funder's listing of calls.
type Source interface {
	Name() string
	Open(ctx context.Context) ([]domain.Call, error)
}

// ErrNoSource is a watch where every source failed: nothing was consulted, so
// an empty ranking would be a lie.
var ErrNoSource = errors.New("watch: no source answered")

// SourceResult is what one source gave: how many calls it had open, or why it
// was not consulted.
type SourceResult struct {
	Source string `json:"source"`
	Calls  int    `json:"calls"`
	Err    string `json:"error,omitempty"`
}

// Report is one watch.
type Report struct {
	Fits    []domain.Fit   `json:"fits"`
	Sources []SourceResult `json:"sources"`
	Open    int            `json:"open"` // calls considered, matched or not
}

// Watch asks every source, keeps the calls still open at now (an unknown
// deadline is kept: unknown is not closed) that opened on or after since
// where the opening is known, and ranks them against p.
func Watch(ctx context.Context, sources []Source, p domain.Profile, now, since time.Time) (Report, error) {
	var r Report
	var open []domain.Call
	answered := false
	for _, s := range sources {
		calls, err := s.Open(ctx)
		res := SourceResult{Source: s.Name()}
		if err != nil {
			res.Err = err.Error()
			r.Sources = append(r.Sources, res)
			continue
		}
		answered = true
		seen := map[string]bool{}
		for _, c := range calls {
			if seen[c.ID] || (!c.Deadline.IsZero() && c.Deadline.Before(now)) || (!c.Opens.IsZero() && c.Opens.Before(since)) {
				continue
			}
			seen[c.ID] = true
			open = append(open, c)
			res.Calls++
		}
		r.Sources = append(r.Sources, res)
	}
	if !answered {
		return r, ErrNoSource
	}
	r.Open = len(open)
	r.Fits = domain.Rank(open, p)
	return r, nil
}

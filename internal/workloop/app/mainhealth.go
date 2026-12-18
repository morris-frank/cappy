package app

import (
	"context"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// MainRuns answers with the latest completed GitHub Actions run of each
// workflow on main for one commit, every run's jobs read. An answer it could
// not read is an error, never an empty list: empty is "nothing ran".
type MainRuns interface {
	MainRuns(ctx context.Context, sha string) ([]domain.MainRun, error)
}

// HeadHealth is what main's runs say about one commit, taken together.
type HeadHealth struct {
	SHA    string
	Health domain.MainHealth
	// NotRun is a head no workflow that checks main ran on — Release alone,
	// or nothing at all. Its Health is unknown, and never green.
	NotRun bool
	Runs   []domain.MainRun
}

func (h HeadHealth) String() string {
	if h.NotRun {
		return "not run"
	}
	return h.Health.String()
}

// ReadHeadHealth reads sha's runs and aggregates them: a real failure in any
// run outranks a refused one, and green needs every checking run green. An
// unreadable answer, or a checking run nobody can classify, is unknown.
func ReadHeadHealth(ctx context.Context, runs MainRuns, sha string) (HeadHealth, error) {
	h := HeadHealth{SHA: sha}
	read, err := runs.MainRuns(ctx, sha)
	if err != nil {
		return h, err
	}
	h.Runs = read
	var real, infra, unknown, checked bool
	for _, r := range read {
		if !domain.ChecksMain(r.Path) {
			continue
		}
		checked = true
		switch domain.ClassifyMainRun(r) {
		case domain.MainReal:
			real = true
		case domain.MainInfra:
			infra = true
		case domain.MainUnknown:
			unknown = true
		}
	}
	switch {
	case !checked:
		h.NotRun = true
	case real:
		h.Health = domain.MainReal
	case infra:
		h.Health = domain.MainInfra
	case !unknown:
		h.Health = domain.MainGreen
	}
	return h, nil
}

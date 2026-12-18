package app

// Project inference: which configured project a request belongs to. It was
// internal/routing until its only callers were agentrun and cmd/cappy-worker, and
// moved here unchanged.
//
// Deliberate absence: the depguard rule `routing-foreign` ("inference must not
// know its caller") went with that merge. Caller and inference are now one
// context, so no import crosses that line for a rule to catch; Infer still
// reads only the request and the projects it is handed.

import (
	"context"
	"strings"
)

// Project is the narrow shape inference needs to infer against: a name and the
// folders that belong to it (root folder first, then any additional
// folders). This is inference's own view; ProjectConfig is mapped into it
// at the call site (ResolveProjectAndHarness) rather than shared as a type.
type Project struct {
	Name    string
	Folders []string // Folders[0] is the root folder
}

// ProjectDecision is the result of inference: exactly one project, or none,
// with a confidence that gates whether a caller may act on it without
// asking. Candidates is set only when several projects genuinely fit — the
// one case a caller cannot settle for itself and the only one worth asking a
// human about. Nothing fitting, and one thing fitting weakly, both leave it
// empty: they are equally unclear, and a caller that asked about them would
// be asking a question its own answer list does not contain.
type ProjectDecision struct {
	Project    string
	Confidence float64
	Rationale  string
	Candidates []string // set only on a tie: the projects that genuinely fit
}

// ProjectSelector is the port an LLM-backed adapter implements. It is
// advisory: ProjectInference falls back to deterministic matching whenever
// it is absent, slow, or returns something unparseable, and callers are told
// this happened via ProjectDecision.Rationale.
type ProjectSelector interface {
	SelectProject(ctx context.Context, request string, projects []Project) (ProjectDecision, error)
}

// ProjectInference is the single project-inference selector agentrun
// resolves a request with. agentrun must not reimplement this.
type ProjectInference struct {
	Selector ProjectSelector // nil is valid: deterministic-only
}

// Infer resolves a request to a project. When exactly one project is
// configured it is returned outright with confidence 1 (there is nothing to
// disambiguate). Otherwise it defers to the advisory selector, falling back
// to a deterministic path match when the selector is nil, errors, or returns
// low confidence. A confidence below the caller's threshold (agentrun/app's
// confidenceThreshold) means "ask the caller" — Infer never guesses past that
// line itself; it is the caller's job (agentrun section 1 step 3/4) to ask or
// requeue.
func (p ProjectInference) Infer(ctx context.Context, request string, projects []Project) ProjectDecision {
	if len(projects) == 1 {
		return ProjectDecision{Project: projects[0].Name, Confidence: 1, Rationale: "only one project configured"}
	}
	if p.Selector != nil {
		if decision, err := p.Selector.SelectProject(ctx, request, projects); err == nil {
			return decision
		}
		// Selector absent/slow/unparseable falls through to deterministic
		// fallback.
	}
	return deterministicProjectMatch(request, projects)
}

// deterministicProjectMatch is the fallback: match a project whose folder
// path appears verbatim in the request text. More than one match is a tie
// and carries its candidates; none is reported at confidence 0 with no
// candidates, which is not the same thing.
func deterministicProjectMatch(request string, projects []Project) ProjectDecision {
	var matched []string
	for _, proj := range projects {
		for _, folder := range proj.Folders {
			if folder != "" && strings.Contains(request, folder) {
				matched = append(matched, proj.Name)
				break
			}
		}
	}
	if len(matched) == 1 {
		return ProjectDecision{Project: matched[0], Confidence: 1, Rationale: "matched folder path in request text"}
	}
	if len(matched) > 1 {
		return ProjectDecision{
			Confidence: 0,
			Rationale:  "several projects' folder paths appear in the request text",
			Candidates: matched,
		}
	}
	return ProjectDecision{Confidence: 0, Rationale: "selector unavailable and no folder match"}
}

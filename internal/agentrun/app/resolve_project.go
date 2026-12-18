package app

import (
	"context"
)

// Asker is implemented by an interactive terminal or the chat that submitted
// the task; it is the only way an ambiguous project resolution gets
// answered rather than guessed or dropped.
type Asker interface {
	// AskProject presents candidates and returns the human's choice.
	AskProject(ctx context.Context, request string, candidates []string) (string, error)
}

// Resolution is what ResolveProject decided, and it has exactly three
// shapes: a configured Project, GlobalWorkspace, or Ambiguous.
//
// Ambiguous means a real tie and nothing else — two or more configured
// projects genuinely fitting the request — because that is the only outcome a
// human can settle that cappy cannot. What that tie MEANS is still the
// caller's decision: a non-interactive CLI invocation saves the task back to
// the queue; Telegram instead starts its own asynchronous ask-and-resume
// round-trip (a reply arrives as a separate, later event, so it cannot use
// the synchronous Asker below).
//
// GlobalWorkspace is the other three cases at once — inference unclear, no
// project fitting, one project fitting weakly — and it is why a caller with
// no synchronous asker can always finish. None of the three names a
// candidate worth asking about, and all three mean the same thing: this work
// belongs to no configured project, so it runs at the workspace root with no
// project configuration. The caller supplies that root; agentrun does not
// read the environment.
type Resolution struct {
	Project         string
	GlobalWorkspace bool
	Ambiguous       bool
	Candidates      []string // valid when Ambiguous, and never fewer than two
}

// ResolveProject implements section 1's project-resolution order:
//  1. an explicit project wins outright,
//  2. otherwise the same inference selector (ProjectInference) —
//     one selector, not a duplicate,
//  3. below the confidence threshold with a genuine tie: with a synchronous
//     asker, ask right here and resolve immediately (CLI/TUI's interactive
//     terminal); with asker == nil, report Ambiguous and let the caller
//     decide what "no synchronous asker" means for it,
//  4. below the threshold with no tie: the global workspace. Never guess a
//     project, and never stall a caller that has nobody to ask.
func ResolveProject(
	ctx context.Context,
	inference ProjectInference,
	explicitProject string,
	request string,
	projects []Project,
	asker Asker, // nil when there is no synchronous ask channel: daemon, scheduled run, non-terminal CLI
) (Resolution, error) {
	if explicitProject != "" {
		return Resolution{Project: explicitProject}, nil
	}

	decision := inference.Infer(ctx, request, projects)
	// A confident decision naming nothing is still nothing: with no projects
	// configured the threshold is 0, so every decision clears it, and an
	// empty name would otherwise travel on as a project no caller can find.
	if decision.Project != "" && decision.Confidence >= confidenceThreshold(projects) {
		return Resolution{Project: decision.Project}, nil
	}

	// Step 4: unclear, nothing matched, or one weak match. There is no
	// question to put to a human here — the answer list would be "all of
	// them" or empty — so this work is the workspace's own.
	if len(decision.Candidates) < 2 {
		return Resolution{GlobalWorkspace: true}, nil
	}

	if asker == nil {
		// Step 3: a real tie and nobody to ask synchronously. Never guess —
		// report the candidates and let the caller decide (requeue, or its
		// own async ask).
		return Resolution{Ambiguous: true, Candidates: decision.Candidates}, nil
	}

	chosen, err := asker.AskProject(ctx, request, decision.Candidates)
	if err != nil {
		return Resolution{}, err
	}
	return Resolution{Project: chosen}, nil
}

// confidenceThreshold is 0 when at most one project is configured (inference
// already answers that case at confidence 1, and with none there is nothing to
// pick), otherwise 0.65: the floor below which inference must ask rather than
// guess, ported unchanged from telegram-orchestrator's routing.py ("If root is
// unclear, set confidence below 0.65"). This is its only home, pinned by
// TestTheConfidenceFloorIsTheReferenceImplementations.
func confidenceThreshold(projects []Project) float64 {
	if len(projects) <= 1 {
		return 0
	}
	return 0.65
}

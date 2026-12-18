package app

import (
	"context"
	"fmt"
	"io"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// DispatchRequest is one request going straight to an agent: the words, the
// projects they might belong to, and where the work runs when they belong to
// none of them. The words were dictated and captioned `/dispatch`, or typed in
// chat as a message carrying no command.
//
// It carries no composition and no queue claim, and that is the decision this
// type exists to hold rather than a shortcut taken at a surface. The
// composer's rule — deciding and doing are two acts, and a human confirms the
// object in between — is for a request somebody is still choosing on a form:
// a task picked from chat's `/tasks`, where the mode and the rewrite are
// still open. A dispatch is not that: the act of speaking the words and captioning
// them `/dispatch`, or of typing them and pressing send, IS the confirmation,
// and a form asking "did you mean this" after a deliberate press is a second
// confirmation of one decision. Scoping still runs, and it is a guard and not
// an approval — it decides where the work happens, never whether it may.
//
// Typed chat reached this on 2026-09-23, by operator decision. The rejected
// alternative is what it replaced: a bare message opening the queue composer
// and launching only on 🚀. That second press confirmed words already chosen
// when they were typed, and "say which project" is the one question a form
// answered that a dispatch cannot — which is why a genuine tie is refused with
// its candidates rather than guessed.
//
// Nobody should restore the two-act rule here by reading the absence of a
// confirmation as an oversight. What would change it is a decision that a
// typed or spoken request is weaker evidence than one confirmed on a form,
// which is the opposite of why this type exists.
type DispatchRequest struct {
	// Request is the words the agent is handed, already corrected. This
	// package neither dictates nor corrects: a caller brings the text.
	Request string
	// Inference is the same advisory selector every other resolution uses.
	Inference ProjectInference
	// Projects is the configured project list, mapped at the call site.
	Projects []ProjectConfig
	// Knowledge, when non-nil, is asked first whether the words are a
	// knowledge or research question, and one it says is goes to
	// KnowledgeProject — a notes and context repository — rather than to
	// whichever codebase the words happen to name. No verdict, and a
	// KnowledgeProject that is not in Projects, fall back to the ordinary
	// resolution with the reason on DispatchOutcome.Note; a verdict of "work"
	// falls back silently, and an empty KnowledgeProject asks nobody.
	Knowledge        KnowledgeJudge
	KnowledgeProject string
	// EndpointPin is an optional @endpoint choosing the harness.
	EndpointPin string
	// WorkspaceRoot is where work belonging to no configured project runs.
	// Required: agentrun reports an outcome and never reads an environment,
	// so a caller that cannot say where the workspace is cannot dispatch.
	WorkspaceRoot string
	// SavedTask is the slug of the library task these words are, when they
	// are one — a fired schedule's — and is SessionRequest.SavedTask, so the
	// launch is projected as a task picked from chat's /tasks is.
	SavedTask string
	// OnProjected is SessionRequest.OnProjected, told what each projection
	// of SavedTask did.
	OnProjected func(TaskProjection)

	// Stdout and Stderr are where the agent's output goes; nil discards, and
	// a caller with somebody waiting passes a bounded sink.
	Stdout io.Writer
	Stderr io.Writer
	// OnDone, when non-nil, is called exactly once after this launch's run
	// has been recorded.
	OnDone func(error)
	// OnResume and MayAsk are SessionRequest's, for a caller whose report
	// somebody reads and can answer: chat's.
	OnResume func(Resume)
	MayAsk   bool
	// OnSteer is SessionRequest's, for a caller that writes to the session
	// while it runs.
	OnSteer func(*Steer)
	// OnAsked is SessionRequest's, told the question the session ended on.
	OnAsked func(domain.Question)
	// Member is SessionRequest's: who the dispatch is for.
	Member string
	// Owner is SessionRequest's: SavedTask's Owner, whose subscription pays.
	Owner string
}

// DispatchOutcome is what one press ended in. Exactly one of Launched and
// Refused is true, and a refusal carries the reason: a press that resolved to
// nothing must still be something the speaker can see, or a dispatch that
// quietly did nothing reads exactly like one whose agent is still thinking.
type DispatchOutcome struct {
	Launched bool
	// Project names the configured project the work went to, empty when it
	// went to the workspace root. GlobalWorkspace is what distinguishes the
	// two — an empty name is not a missing answer.
	Project         string
	GlobalWorkspace bool
	Agent           string
	WorkDir         string

	// Refused is true when nothing launched, with Refusal saying why in the
	// speaker's own terms. Candidates is non-empty for the one refusal that
	// has an answer: a genuine tie between configured projects.
	Refused    bool
	Refusal    string
	Candidates []string

	// Note says why a knowledge question was not sent to the knowledge
	// project, and is empty wherever nothing needs saying.
	Note string
	// SliceNotFetched is SessionRequest.OnSliceNotFetched's words, for the
	// launch's Notice; empty where a slice was handed or none was due.
	SliceNotFetched string
}

// KnowledgeJudge decides whether a request is a knowledge or research
// question. Declined names why no verdict stands, and research is then false:
// the port is declared here rather than imported, so how the verdict is
// reached — a model, a rule — is the composition root's choice.
type KnowledgeJudge interface {
	Judge(ctx context.Context, request string) (research bool, declined string)
}

// Dispatch scopes a dictated request and launches it.
//
// The asker is nil and always will be: a resolution this cannot settle is
// reported as a refusal with its candidates rather than answered, because the
// two places a dispatch is pressed — a terminal that has already returned to
// the prompt, and a chat message — have nobody standing by to answer
// synchronously, and the one thing worse than refusing is guessing which of
// two projects somebody's dictation meant. Speaking the request again, naming
// the project, is the answer; `run` on a composer is the other.
//
// A refusal is a value and not an error. An error here would mean cappy could
// not do the work; a tie means cappy will not, and the two must not be read
// the same way by a caller deciding what to say.
//
// It writes no run record of its own — the launch already writes exactly one
// `mario agent` run — and it does not compose, claim a queue task, or cut a
// worktree.
func (s Service) Dispatch(ctx context.Context, req DispatchRequest) (DispatchOutcome, error) {
	request, stop, err := dispatchable(req)
	if stop.Refused || err != nil {
		return stop, err
	}
	resolved, note, stop, err := resolveDispatch(ctx, req, request)
	if stop.Refused || err != nil {
		return stop, err
	}
	workDir, stop := dispatchDir(req, resolved)
	if stop.Refused {
		return stop, nil
	}
	unsliced, err := s.launchDispatch(ctx, req, request, resolved.Harness, workDir)
	if err != nil {
		// A launch that never started already wrote its own run on the way
		// out; the error is what the caller reports, and there is no second
		// record to make here.
		return DispatchOutcome{}, err
	}
	return DispatchOutcome{
		Launched:        true,
		Project:         resolved.Project.Name,
		GlobalWorkspace: resolved.GlobalWorkspace,
		Agent:           resolved.Harness,
		WorkDir:         workDir,
		Note:            note,
		SliceNotFetched: unsliced,
	}, nil
}

// dispatchable is req's trimmed words, refusing words that are empty and
// failing a request with no workspace root to fall back to.
func dispatchable(req DispatchRequest) (string, DispatchOutcome, error) {
	request := strings.TrimSpace(req.Request)
	if request == "" {
		return "", DispatchOutcome{Refused: true, Refusal: "there is nothing to dispatch"}, nil
	}
	if req.WorkspaceRoot == "" {
		return "", DispatchOutcome{}, fmt.Errorf("agentrun: refusing to dispatch with no workspace root to fall back to")
	}
	return request, DispatchOutcome{}, nil
}

// resolveDispatch resolves the project and harness the words go to, with the
// knowledge note, refusing a genuine tie with its candidates.
func resolveDispatch(ctx context.Context, req DispatchRequest, request string) (ResolveOutcome, string, DispatchOutcome, error) {
	explicit, note := knowledgeProject(ctx, req, request)
	outcome, err := ResolveProjectAndHarness(ctx, req.Inference, explicit, req.EndpointPin, request, req.Projects, nil)
	if err != nil {
		return ResolveOutcome{}, "", DispatchOutcome{}, err
	}
	if outcome.Ambiguous {
		return ResolveOutcome{}, "", DispatchOutcome{
			Refused:    true,
			Refusal:    "that could be " + strings.Join(outcome.Candidates, " or ") + "; say which one",
			Candidates: outcome.Candidates,
			Note:       note,
		}, nil
	}
	return outcome, note, DispatchOutcome{}, nil
}

// dispatchDir is where resolved work runs: the workspace root for work
// belonging to no project, else the project's first folder, refusing a
// project that has none.
func dispatchDir(req DispatchRequest, resolved ResolveOutcome) (string, DispatchOutcome) {
	if resolved.GlobalWorkspace {
		return req.WorkspaceRoot, DispatchOutcome{}
	}
	if len(resolved.Project.Folders) == 0 {
		return "", DispatchOutcome{
			Refused: true,
			Refusal: "project " + resolved.Project.Name + " has no configured folder to run in",
		}
	}
	return resolved.Project.Folders[0], DispatchOutcome{}
}

// launchDispatch launches the words with harness in workDir, carrying req's
// sinks and callbacks, and returns the words of a slice that was not fetched.
func (s Service) launchDispatch(ctx context.Context, req DispatchRequest, request, harness, workDir string) (string, error) {
	// The project's root folder, not a worktree cut for this launch. A
	// worktree is the isolation `run` offers and `queue` declines, and
	// choosing between them is a decision somebody makes on a composer with
	// the request in front of them — a dictation is evidence for the words
	// and for nothing else. What that costs is stated rather than hidden: two
	// dispatches into one project share a directory, so they are launches an
	// operator has to space out themselves. What would change it is a
	// worktree this package can name from the dispatch alone.
	var unsliced string
	err := s.Launch(ctx, SessionRequest{
		Agent:   harness,
		Prompt:  request,
		WorkDir: workDir,
		Stdout:  req.Stdout,
		Stderr:  req.Stderr,
		OnDone:  req.OnDone,

		OnResume: req.OnResume,
		MayAsk:   req.MayAsk,
		OnSteer:  req.OnSteer,
		OnAsked:  req.OnAsked,
		Member:   req.Member,
		Owner:    req.Owner,

		SavedTask:         req.SavedTask,
		OnProjected:       req.OnProjected,
		OnSliceNotFetched: func(words string) { unsliced = words },
	})
	return unsliced, err
}

// knowledgeProject is the explicit project a research question resolves to,
// or empty with the reason it was not — the ordinary resolution, tie refusal
// included, then decides. It asks before checking the scope, so a research
// question the scope cannot send there says so instead of quietly
// landing in a codebase.
func knowledgeProject(ctx context.Context, req DispatchRequest, request string) (project, note string) {
	if req.Knowledge == nil || req.KnowledgeProject == "" {
		return "", ""
	}
	research, declined := req.Knowledge.Judge(ctx, request)
	if declined != "" {
		return "", "not judged a research question (" + declined + "); resolved as work"
	}
	if !research {
		return "", ""
	}
	for _, p := range req.Projects {
		if p.Name == req.KnowledgeProject {
			return p.Name, ""
		}
	}
	return "", "a research question, but " + req.KnowledgeProject + " is not a launchable member; resolved as work"
}

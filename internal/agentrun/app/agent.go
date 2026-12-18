// Package app is agentrun's application API: queueing and saving a task, and
// the one contract every other context uses to run an agent. A caller asks it
// to start a working session or for a one-shot completion, and knows an
// agent's argv, subcommands and flags in neither case. That knowledge lives in
// agentrun/domain's registry, so a third agent is a change to one package.
//
// It declares the ports its adapters implement and never imports an adapter,
// and it knows nothing of its callers — see AGENTS.md's dependency law.
package app

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/idgen"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/tail"
)

// ProcessStarter starts a process and returns as soon as it is running.
// onDone, when non-nil, is called exactly once from a goroutine with the
// process's exit error. argv[0] is the program; no shell is involved.
//
// env is KEY=VALUE additions to the child's environment and is what selects
// the subscription this launch is paid for by. It is resolved here rather than
// in the adapter because which subscription runs the work is a decision, and a
// decision taken inside a process starter is one no test can reach.
type ProcessStarter interface {
	// stdin, when non-nil, is the process's stdin for its whole life; nil is
	// no input at all.
	Start(ctx context.Context, workDir string, argv, env []string, stdin io.Reader, stdout, stderr io.Writer, onDone func(error)) error
}

// CommandRunner runs a process to completion and returns its stdout. Used
// for completion agents, whose whole output is the answer. env carries the
// same subscription selection ProcessStarter's does.
//
// The error it returns is read: Complete asks domain.Exhausted whether the
// text names a subscription that is out, so a runner that swallows what the
// process said on its way out is a runner whose failures cannot be told apart.
type CommandRunner interface {
	Run(ctx context.Context, argv, env []string) ([]byte, error)
}

// ToolAgentLaunch is the run log's name for an agent launch. It is a constant
// and not a literal at the two ends because both ends have to agree: the
// composition root writes it onto the run it records, and the queue asks the
// run log for runs by this tool when it needs to tell a claimed task still in
// flight from one whose agent has already finished. Two spellings would make
// every claimed task read as running forever, which is the state this constant
// exists to end.
const ToolAgentLaunch = "mario agent"

// TaskRef identifies the queued task a launch is running, when it has one. A
// session continued from a reply does not: it is more work on an agent already
// launched, not a new claim on the queue.
//
// File is the path to the claimed task file, which is where the queue looks for
// it, and it is recorded as the launch's input rather than derived from ID —
// the queue owns where a claim sits on disk and this package must not restate
// it.
type TaskRef struct {
	ID   string
	File string
}

// GitRef is where a launch's work sat in version control. It is agentrun's own
// type, and the run log's equivalent is reached through RunRecorder rather than
// by importing runlog's domain; a ref both share belongs in the shared kernel
// under internal/platform/kernel.
type GitRef struct {
	RepoPath string
	Branch   string
	Commit   string
}

// AgentRun is what one launch reports once it is over, whether it ended by
// exiting or by never starting at all. Exactly one of these is produced per
// call to Launch.
//
// PromptHash is the content hash of the bytes handed to the agent. It is the
// join between a run and the task file it came from: a task file holds its
// prompt verbatim, so the bytes in the file and the bytes the agent was given
// are the same bytes, and the hash of one finds the other. If those two
// ever diverge the reconciliation answers "not recorded", which leaves a
// finished task reading as in flight rather than dropping a claim.
//
// It is hashed in memory rather than streamed, which contenthash.String's own
// doc reserves for short values. A prompt is one: it reached this package as an
// argv element and is bounded by ARG_MAX, so the case that doc warns about —
// artifact bytes that arrive as a stream and may be gigabytes — is not this
// one. The queue hashes the file itself, streaming, from the other end.
type AgentRun struct {
	Agent string
	// About is what the caller said this launch was for — a work loop pass's
	// agent definition, say — and empty for a launch that is only itself. The
	// run log records it as the launch's own field: a caller that starts three
	// different launches under one harness would otherwise write three
	// identical lines, and which one failed is the whole of what a reader of
	// that log needs.
	About string
	// Trigger is SessionRequest's, recorded as the run's own field.
	Trigger string
	// Member is SessionRequest's, recorded as the run's own field.
	Member string
	// Owner is SessionRequest's, recorded with the launch's facts: whose
	// subscription it was billed to, which is not who caused it.
	Owner string
	// Credential names the subscription this launch ran under, empty when it
	// ran under the ambient environment. It is recorded because a run that
	// ended in a limit and a run that ended in a bug read identically
	// otherwise, and the rotation's whole behaviour — which subscription was
	// picked, and why the next launch picked a different one — is invisible
	// from a log that does not say which one paid.
	Credential string
	// Quota is what that subscription's account was measured to have left
	// when this launch chose it, already rendered — "session 12%, weekly 64%"
	// — and empty where nothing could read it. It rides beside Credential
	// because the two answer one question between them: which subscription
	// paid, and why this one. A log that named the subscription and not the
	// reading shows a rotation moving and never what moved it.
	Quota string
	// FellThrough says why this launch did not run where it would have — a
	// subscription whose credential was refused — and is empty otherwise.
	FellThrough string
	// Skipped names the entries this launch passed over for a reason a person
	// must fix — "frank spend-capped, x seatless" — and is empty otherwise.
	// A spent window refills by itself and is not named here.
	Skipped    string
	Task       TaskRef
	PromptHash string
	StartedAt  time.Time
	FinishedAt time.Time
	GitRefs    []GitRef
	// Session is the agent session the launch ran: the id cappy handed it,
	// or the one its stdout named before the first turn, under the binding's
	// harness. Zero where neither happened.
	Session agentlog.Identity
	// Err is the agent process's exit error, or the error that stopped it from
	// starting. nil is a clean exit.
	Err error
}

// RunRecorder writes the one run an agent launch produces. It is declared here
// beside its consumer and implemented by the composition root over the run
// log's recorder, so agentrun states what a launch did and runlog decides what
// a record looks like.
type RunRecorder interface {
	RecordAgentRun(ctx context.Context, run AgentRun) error
}

// GitRefReader reports where a directory sits in version control. Optional: a
// launch whose working directory is not a repository at all still happened and
// is still recorded, so a reader that cannot answer costs the run its refs and
// nothing else.
type GitRefReader interface {
	Ref(ctx context.Context, dir string) (GitRef, error)
}

// Service is the agent context's use cases. Registry is optional: nil uses
// domain.DefaultRegistry, which is what every composition root wants.
//
// Runs is not optional for Launch. A launch nothing recorded is the defect
// this field exists to make unwriteable: it left a claimed task on disk with
// no outcome, which the queue could only read as "still running", forever.
type Service struct {
	Starter  ProcessStarter
	Runner   CommandRunner
	Registry domain.Registry
	Runs     RunRecorder
	GitRefs  GitRefReader
	// Credentials is the subscription rotation. nil means one implicit slot
	// per agent under the ambient environment, which is what cappy did before
	// a rotation existed and what it still does unconfigured.
	Credentials *Credentials
	// Owners lists the Claude tokens people stored, read into Credentials at
	// every attributed launch (OwnerSlots); nil holds none.
	Owners OwnerTokens
	// Operator is the person this machine's own profiles belong to
	// (CAPPY_API_OPERATOR): their attributed launches may spend every
	// subscription Credentials names, as well as a token they stored. Empty,
	// as on the hosted worker, an owner spends their own account alone.
	Operator string
	// Usage measures what each account has left before a launch spends it,
	// once per launch. nil is the behaviour that came before it: the rotation
	// moves on a phrase matched in what an agent printed on its way out, which
	// is a guess made after the fact. See rotation.go.
	Usage UsageSource
	// Codex reads a codex slot's quota from its home's rollouts, so a spent
	// codex home is parked before a launch as a spent account is. nil leaves
	// it to the phrase match.
	Codex Quotas
	// Pins is the operator's order over the measured one (domain.Pins). An
	// excluded entry is already absent from Credentials; Pins ranks the rest.
	Pins domain.Pins
	// Tracker projects a launch that carries a saved task into the tracker:
	// started when it launches, finished when its run is written ok. nil —
	// which is what an absent credential resolves to — projects nothing and
	// says nothing, and a tracker that refused is a note: see launchTracked.
	Tracker TaskTracker
	// Unavailable keeps refused credentials across processes; nil keeps
	// them in Credentials alone, for this process's life.
	Unavailable UnavailableStore
	// Questions records the question a concluded session that MayAsk ended
	// on, if it ended on one; nil records none, and a report still draws it.
	Questions QuestionStore
	// AsOwner starts a saved task's launch in its owner's home in the agent container; nil, a
	// workstation's, starts every launch as this process's.
	AsOwner *AsOwner
	// Now is the clock a run's own timestamps come from; nil is time.Now.
	// Launch cannot take them from its caller the way runlog's recorder does,
	// because the moment a launch finishes is not a moment its caller is in.
	Now func() time.Time
}

func (s Service) now() time.Time {
	if s.Now == nil {
		return time.Now()
	}
	return s.Now()
}

func (s Service) registry() domain.Registry {
	if s.Registry == nil {
		return domain.DefaultRegistry()
	}
	return s.Registry
}

// Agents lists the agents this service can invoke.
func (s Service) Agents() []string { return s.registry().Names() }

// SessionRequest is one working-session launch: an agent, the prompt it is
// handed verbatim, and the already-validated directory it runs in.
type SessionRequest struct {
	Agent   string
	Prompt  string
	WorkDir string
	// About is a short name for what this launch is, recorded on its run. It
	// is free text and deliberately not a vocabulary: this package knows about
	// agents, prompts and working directories, and a field enumerating a
	// caller's own kinds of work would be agentrun learning the work loop's
	// words.
	About string
	// Trigger is what the caller said started this launch, recorded on its run
	// as a field of its own. Opaque here for About's reason: the words are the
	// work loop's, and the run log validates them.
	Trigger string
	// Member is the roster member who caused this launch, as a saved task's
	// origin names them, recorded on its run and on the question it ends on.
	// A surface sets it for the caller it identified; empty is no member.
	Member string
	// Owner is whose subscription pays for this launch: a saved task's
	// Owner, never the caller's identity, so Member stays who caused the run.
	// Set, only a slot whose account is the owner's may run it, and none
	// free refuses the launch (OwnerWaiting); empty keeps the rotation.
	Owner string
	// Repositories are the directories whose place in version control the
	// run records, one GitRef each — a work-loop lane cut across several
	// repositories works in all of them from one WorkDir. Empty records
	// WorkDir alone, which is every other launch.
	Repositories []string
	Model        string // optional; refused when the agent has no model flag
	// Tools is the allowlist the agent runs under, in the agent's own
	// spelling, and is refused when the agent has no flag for one. Empty asks
	// for nothing, which is what every launch before the work loop did — a
	// blanket skip would be one flag for every launcher and would say nothing
	// about the difference between them, and the difference is the point.
	Tools string
	// Mode is the agent's permission mode, refused like Tools where the agent
	// has no flag for one; empty keeps the operator's own default.
	Mode string
	// Stdout and Stderr are where the agent's own output goes. nil discards
	// it, and a caller with a human waiting on the other end must not pass
	// nil: this field used to be documented as "nil discards, which is what a
	// daemon wants", and a daemon that discarded it is why a chat-launched
	// agent answered with one reaction emoji and no output at all. What a
	// daemon wants is a BOUNDED sink — internal/platform/tail — not no sink,
	// because the alternative to a window is a choice between an unbounded
	// build log in memory and nothing, and nothing is not an answer.
	Stdout io.Writer
	Stderr io.Writer
	// Task is the queued task this launch is running, when there is one. Left
	// zero for a session continued by a reply, which claims nothing.
	Task TaskRef
	// OnDone, when non-nil, is called exactly once with the agent process's
	// exit error. Launch itself never blocks on the session's runtime.
	OnDone func(error)
	// SavedTask is the slug of the saved task this launch is running, when it
	// was picked from the library; empty for every other launch. It is what
	// the Tracker finds the task's issue by, and nothing else reads it.
	SavedTask string
	// OnProjected, when non-nil, is told what each tracker projection of
	// SavedTask did — the start, then the finish or why there was none. It is
	// never called where no Tracker is configured.
	OnProjected func(TaskProjection)
	// OnResume, when non-nil, asks for a session a person can resume: the
	// launch mints a session id, hands it to the agent, and calls OnResume
	// once with how to resume it — before the agent starts, so it always
	// precedes OnDone. A binding that reports its own id (ReportsThread) is
	// told it from the launch's stdout before the first turn, and Launch
	// returns only after; a stream naming none is a Resume with no Session.
	// It is not called when the agent's binding cannot carry an id, which is
	// the answer "no session is known". A launch refused at the door calls it
	// again for the session that replaced it (see onDone).
	OnResume func(Resume)
	// ResumeSession, when set, reopens that session with Prompt as its next
	// turn, under ResumeCredential — the subscription it ran under, because
	// another config directory holds no such session. A binding that cannot
	// resume, or a subscription no longer in the rotation, starts a fresh
	// session instead, and OnResume's Resumed says which happened.
	ResumeSession    string
	ResumeCredential string
	// FreshPrompt, when set, is handed to the agent in Prompt's place when
	// the launch does not reopen a session: Prompt is then a next turn with
	// no conversation before it, as an answer to a question is.
	FreshPrompt string
	// MayAsk says somebody will read the report and can answer a Question,
	// so the agent is told how to ask one (AskInstruction), and only then is
	// the question it ends on recorded or judged. A launch nobody answers is
	// told nothing, or its agent would stop to wait for nobody.
	MayAsk bool
	// OnSteer, when non-nil, asks for a session somebody can write to while
	// it runs: the prompt goes to its stdin rather than its argv, and OnSteer
	// is called once with that stdin, after OnResume and before the agent
	// starts. It is not called where the binding cannot steer.
	OnSteer func(*Steer)
	// OnAsked, when non-nil, is told the question this launch's session
	// ended on once Questions has recorded it, before OnDone. It is never
	// called for a launch that may not ask, a session that asked nothing, or
	// with no store configured.
	OnAsked func(domain.Question)
	// OnSliceNotFetched, when non-nil, is told before the agent starts that
	// an attributed saved task launches without its owner's slice, and why,
	// in the words its Notice says. See slice.
	OnSliceNotFetched func(words string)

	// fellThrough is set on the launch that replaced a refused one.
	fellThrough string
}

// Launch starts a working session. workDir must already be validated by the
// caller — this package does not derive or widen filesystem scope; refusing
// an empty one is the floor, not the check.
//
// Every launch writes exactly one run, and it is written when the launch is
// over rather than when it begins: an agent that never started and an agent
// that exited are both outcomes, and a record that only existed for the second
// would leave the first indistinguishable from work still going. That single
// write is what the queue reads to tell a claim in flight from a claim
// finished, so a launch with no run log is refused here instead of quietly
// producing a task nothing can ever call done.
func (s Service) Launch(ctx context.Context, req SessionRequest) error {
	_, err := s.launch(ctx, req)
	return err
}

// launch is Launch, and says whether a run was recorded when it failed, which
// a launch handed on from a refused one needs to keep one run per launch.
func (s Service) launch(ctx context.Context, req SessionRequest) (recorded bool, err error) {
	if err := s.launchable(req); err != nil {
		return false, err
	}
	orig := req
	s.refreshOwnerSlots(ctx, req)
	readings := s.readings(ctx)
	pay := s.payer(req)
	slot, quota, ok := s.sessionSlot(ctx, readings, req.Agent, req.Model, pay)
	if !ok {
		return true, s.recordWaiting(ctx, req, pay)
	}
	slot, quota, resume, fell := s.resumeSlot(ctx, req, readings, slot, quota)
	handedOn := s.guardCallbacks(&req, slot)
	binding := s.registry().Lookup(slot.Agent)
	prompt, slice := s.composePrompt(ctx, req, binding, resume)
	if slice != nil {
		defer func() {
			if err != nil {
				slice.Remove()
			}
		}()
	}
	inv, err := invocation(req, binding, slot, prompt, resume)
	if err != nil {
		return false, err
	}
	resumeOf := func(id string) Resume {
		return Resume{
			Dir: req.WorkDir, Session: id, Argv: binding.ResumeArgv(id), Env: inv.Env,
			Credential: slot.Credential.Name, Resumed: resume != "" && id == resume,
			FellThrough: fell,
		}
	}
	if inv.SessionID != "" && req.OnResume != nil {
		req.OnResume(resumeOf(inv.SessionID))
	}
	run := s.newRun(ctx, req, readings, slot, quota, fell, binding, inv)

	watch := tail.New(exhaustionWindow)
	st := wireStreams(req, binding, inv, run, prompt, watch, resumeOf)
	stdin, done := st.stdin, st.done
	handOn := s.handOn(ctx, orig, slot, pay, run, handedOn)
	argv, env, input := inv.Argv, inv.Env, stdin
	if pay.handed {
		if argv, input, err = s.AsOwner.wrap(req, inv, slice, stdin); err != nil {
			_ = s.record(ctx, run, err)
			return true, err
		}
		env = nil
	}
	if slice != nil {
		done = removeAfter(slice, done)
	}
	task := s.launchTracked(ctx, req)
	if err := s.Starter.Start(ctx, req.WorkDir, argv, env, input, st.stdout, st.stderr, s.onDone(ctx, run, st.identify, slot, watch, task, handOn, done)); err != nil {
		task.finish(ctx, s.record(ctx, run, err), err)
		if closer, ok := stdin.(*Steer); ok {
			closer.close()
		}
		return true, err
	}
	if st.thread != nil {
		// Held until the stream has said whether it names a thread, so
		// OnResume still precedes Launch's return as it does for an id cappy
		// minted. The process ending decides it too, so this outlives nothing.
		<-st.thread.decided
	}
	return true, nil
}

// launchable refuses a launch that could not record its outcome or start.
func (s Service) launchable(req SessionRequest) error {
	if req.WorkDir == "" {
		return fmt.Errorf("agentrun: refusing to launch %q with no validated working directory", req.Agent)
	}
	if s.Starter == nil {
		return fmt.Errorf("agentrun: no process starter configured")
	}
	if s.Runs == nil {
		return fmt.Errorf("agentrun: refusing to launch %q with no run log to record its outcome in", req.Agent)
	}
	return nil
}

// refreshOwnerSlots refreshes which slots an owned launch's owner holds.
func (s Service) refreshOwnerSlots(ctx context.Context, req SessionRequest) {
	if req.Owner != "" && s.Owners != nil {
		// A store that cannot be read keeps the slots last read: the token
		// still spends only on its owner, and a deleted one is refused by
		// the vendor and marked like any refusal.
		if owned, err := OwnerSlots(ctx, s.Owners); err == nil {
			s.Credentials.Own(owned)
		}
	}
}

// guardCallbacks wraps req's sinks and callbacks for the slot it runs on, and
// returns the flag that silences its OnDone once the launch is handed on.
func (s Service) guardCallbacks(req *SessionRequest, slot domain.Slot) *atomic.Bool {
	// Heard as the caller's sink hears it, and recorded as the caller's own
	// OnDone runs: after the run is written and the stream's last line read.
	ask := s.asking(*req, slot)
	req.Stdout, req.Stderr = ask.hear(req.Stdout), ask.hear(req.Stderr)
	req.OnResume, req.OnDone = ask.resumed(req.OnResume), ask.done(req.OnDone, s.now)
	// Guarded here, inside what the thread and steer wrappers below still
	// run: a launch handed on to the next slot tells its caller nothing, and
	// the launch that replaced it tells them everything.
	handedOn := new(atomic.Bool)
	if final := req.OnDone; final != nil {
		req.OnDone = func(err error) {
			if !handedOn.Load() {
				final(err)
			}
		}
	}
	return handedOn
}

// composePrompt is the prompt the agent is given, and the owner's slice
// staged beside it, if any.
func (s Service) composePrompt(ctx context.Context, req SessionRequest, binding domain.Binding, resume string) (string, *StagedSlice) {
	prompt := req.Prompt
	if req.FreshPrompt != "" && (resume == "" || !binding.Resumes()) {
		prompt = req.FreshPrompt
	}
	if req.MayAsk {
		prompt += "\n\n" + AskInstruction
	}
	slice, missed := s.slice(ctx, req)
	if missed != "" && req.OnSliceNotFetched != nil && req.fellThrough == "" {
		req.OnSliceNotFetched(missed)
	}
	if slice != nil {
		prompt += "\n\n" + SliceInstruction
	}
	return prompt, slice
}

// invocation is the binding's command for this session.
func invocation(req SessionRequest, binding domain.Binding, slot domain.Slot, prompt, resume string) (domain.Invocation, error) {
	// Minted whether or not a caller asked to be told it, because the run
	// records it as its join to the transcript. An id that could not be
	// minted is a footer nobody gets and a run joined by inference, never a
	// launch refused: the work does not depend on it.
	sessionID, _ := idgen.New()
	return binding.Session(domain.SessionInvocation{
		Prompt: prompt, Model: req.Model, Tools: req.Tools, PermissionMode: req.Mode, SessionID: sessionID, Resume: resume,
		Steer: req.OnSteer != nil,
	}, slot.Credential)
}

// newRun is the run a launch records.
//
// Resolved before the process starts, because it describes what the agent
// was given rather than what it did: reading it afterwards would report the
// agent's own first commit as the state it started from.
func (s Service) newRun(ctx context.Context, req SessionRequest, readings map[string]domain.Quota, slot domain.Slot, quota domain.Quota, fell string, binding domain.Binding, inv domain.Invocation) AgentRun {
	started := s.now()
	return AgentRun{
		Agent:       slot.Agent,
		About:       req.About,
		Trigger:     req.Trigger,
		Member:      req.Member,
		Owner:       req.Owner,
		Credential:  slot.Credential.Name,
		Quota:       quota.String(),
		FellThrough: fell,
		Skipped:     s.skipped(ctx, readings, slot),
		Task:        req.Task,
		// The request's bytes and not the instruction appended to them,
		// because this hash is the join to the queued task file.
		PromptHash: contenthash.String(req.Prompt),
		StartedAt:  started,
		GitRefs:    s.gitRefs(ctx, req.WorkDir, req.Repositories),
		Session:    binding.Identity(inv.SessionID),
	}
}

// removeAfter removes slice after the process exits, so its stream has been
// read whole, then calls done.
func removeAfter(slice *StagedSlice, done func(error)) func(error) {
	return func(err error) {
		slice.Remove()
		if done != nil {
			done(err)
		}
	}
}

// recordWaiting ends a launch no slot will pay for: one run recording the
// owner it waits on, the caller told, and the same error returned.
func (s Service) recordWaiting(ctx context.Context, req SessionRequest, pay payer) error {
	waiting := s.ownerWaiting(pay)
	run := AgentRun{
		Agent: req.Agent, About: req.About, Trigger: req.Trigger, Member: req.Member, Owner: req.Owner,
		Task: req.Task, PromptHash: contenthash.String(req.Prompt), StartedAt: s.now(),
	}
	_ = s.record(ctx, run, waiting)
	if req.OnDone != nil {
		req.OnDone(waiting)
	}
	return waiting
}

// resumeSlot is the slot a launch runs on once a resumed session is
// considered, the session it resumes, if any, and why it fell through.
func (s Service) resumeSlot(ctx context.Context, req SessionRequest, readings map[string]domain.Quota, slot domain.Slot, quota domain.Quota) (domain.Slot, domain.Quota, string, string) {
	resume, fell := "", req.fellThrough
	if req.ResumeSession != "" {
		// Its own subscription whether or not it is resting: a resumed
		// session under any other finds nothing to resume. Except where its
		// credential was refused: nothing can reopen it there, so the same
		// worktree gets a fresh session on the next slot, and says so.
		if own, ok := s.slotNamed(req.Agent, req.ResumeCredential, req.Owner); ok {
			if u, out := s.refused(ctx, own); out && !sameSlot(own, slot) {
				fell = fellThrough(req.ResumeSession, own, u, slot)
			} else {
				slot, resume = own, req.ResumeSession
				quota = readings[quotaKey(own)]
			}
		}
	}
	return slot, quota, resume, fell
}

// launchStreams is what a launch's process reads and writes, and what its
// end runs.
type launchStreams struct {
	stdin          io.Reader
	stdout, stderr io.Writer
	done           func(error)
	thread         *threadOutput
	identify       func() agentlog.Identity
}

// wireStreams routes a session's streams through watch, and through the
// thread reader or steer its binding asks for.
//
// The session's output is watched as it goes past, because the only place a
// limit announces itself is in what the agent printed. tail.Writer keeps a
// bounded window and never fails, so a watcher cannot break the agent it is
// describing, and both streams may write to it at once.
func wireStreams(req SessionRequest, binding domain.Binding, inv domain.Invocation, run AgentRun, prompt string, watch *tail.Writer, resumeOf func(string) Resume) launchStreams {
	st := launchStreams{
		stdout: watched(watch, req.Stdout), stderr: watched(watch, req.Stderr),
		done:     req.OnDone,
		identify: func() agentlog.Identity { return run.Session },
	}
	if inv.Input != "" {
		st.stdin = strings.NewReader(inv.Input)
	}
	if binding.ReportsThread {
		// The watch reads the raw stream, where a limit is still announced;
		// the caller's sink reads what the agent said.
		thread := newThreadOutput(req.Stdout)
		st.thread, st.stdout = thread, watched(watch, thread)
		if run.Session == (agentlog.Identity{}) {
			st.identify = func() agentlog.Identity { return binding.Identity(thread.named()) }
		}
		if inv.SessionID == "" && req.OnResume != nil {
			thread.report = func(id string) { req.OnResume(resumeOf(id)) }
		}
		st.done = func(err error) {
			thread.end()
			if req.OnDone != nil {
				req.OnDone(err)
			}
		}
	}
	if inv.Steered {
		steer := newSteer()
		_ = steer.Send(prompt)
		st.stdin, st.stdout = steer, &resultOutput{dst: st.stdout, steer: steer}
		st.done = func(err error) {
			steer.close()
			if req.OnDone != nil {
				req.OnDone(err)
			}
		}
		req.OnSteer(steer)
	}
	return st
}

// handOn relaunches the request on the next slot that is not resting,
// fresh wherever it asked to resume, and reports false where there is
// none — the refusal then ends this launch like any other failure.
func (s Service) handOn(ctx context.Context, orig SessionRequest, slot domain.Slot, pay payer, run AgentRun, handedOn *atomic.Bool) func(domain.Unavailable) bool {
	return func(u domain.Unavailable) bool {
		next, ok := s.nextSlot(ctx, s.readings(ctx), orig.Agent, orig.Model, pay)
		if !ok {
			return false
		}
		handedOn.Store(true)
		again := orig
		again.fellThrough = fellThrough(orig.ResumeSession, slot, u, next.slot)
		again.ResumeSession = ""
		if recorded, err := s.launch(ctx, again); err != nil {
			if !recorded {
				_ = s.record(ctx, run, err)
			}
			if orig.OnDone != nil {
				orig.OnDone(err)
			}
		}
		return true
	}
}

// threadOutput reads a ReportsThread binding's JSONL stdout: the first event
// decides the session — thread.started names it, and any other event before
// it means the stream will not, which is reported as a Resume with no
// Session and is never a refusal. The caller's sink gets each agent_message's
// text and never the JSON; a line that is not an event passes through.
type threadOutput struct {
	dst     io.Writer
	report  func(id string)
	decided chan struct{}
	once    sync.Once
	pending []byte
	// thread is the id decided, read only once decided is closed.
	thread string
}

func newThreadOutput(dst io.Writer) *threadOutput {
	if dst == nil {
		dst = io.Discard
	}
	return &threadOutput{dst: dst, decided: make(chan struct{})}
}

func (t *threadOutput) Write(p []byte) (int, error) {
	t.pending = append(t.pending, p...)
	for {
		i := bytes.IndexByte(t.pending, '\n')
		if i < 0 {
			return len(p), nil
		}
		t.line(t.pending[:i+1])
		t.pending = t.pending[i+1:]
	}
}

func (t *threadOutput) line(line []byte) {
	trimmed := bytes.TrimSpace(line)
	if id, ok := domain.ThreadStarted(trimmed); ok {
		t.decide(id)
		return
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		_, _ = t.dst.Write(line)
		return
	}
	t.decide("")
	if text, ok := domain.AgentMessage(trimmed); ok {
		_, _ = io.WriteString(t.dst, text+"\n")
	}
}

// end is the process exiting: a last unterminated line is still read, and a
// stream that never named a thread is decided as naming none.
func (t *threadOutput) end() {
	if len(t.pending) > 0 {
		t.line(t.pending)
		t.pending = nil
	}
	t.decide("")
}

func (t *threadOutput) decide(id string) {
	t.once.Do(func() {
		t.thread = id
		if t.report != nil {
			t.report(id)
		}
		close(t.decided)
	})
}

// named is the thread the stream decided on, empty while it has not.
func (t *threadOutput) named() string {
	select {
	case <-t.decided:
		return t.thread
	default:
		return ""
	}
}

// tracked is one launch's saved task on its way through the tracker. The zero
// value is a launch that carries none, or a service with no tracker, and every
// method on it is then silence.
type tracked struct {
	tracker   TaskTracker
	task      domain.Task
	projected func(TaskProjection)
}

// launchTracked projects a launch's saved task as started, before the process
// starts so the finish can never overtake it. The projection NEVER stops the
// launch: the work does not depend on its copy.
func (s Service) launchTracked(ctx context.Context, req SessionRequest) tracked {
	if s.Tracker == nil || req.SavedTask == "" {
		return tracked{}
	}
	t := tracked{
		tracker:   s.Tracker,
		task:      domain.Task{ID: req.SavedTask, Prompt: req.Prompt, Status: domain.StatusStarted},
		projected: req.OnProjected,
	}
	ref, err := t.tracker.ProjectStarted(ctx, t.task)
	t.say(attempted(ref, err, "launched"))
	return t
}

// finish projects the task as finished when its run ended ok AND that run was
// written, because the run log is the record and the issue is a copy of it: an
// issue marked done for a launch the log does not hold would be the copy
// getting ahead of the record. A failed run leaves the issue started and says
// so; so does a run the log refused.
func (t tracked) finish(ctx context.Context, recordErr, agentErr error) {
	if t.tracker == nil {
		return
	}
	switch {
	case agentErr != nil:
		t.say(TaskProjection{Note: "the run failed (" + agentErr.Error() + "); left started in the tracker", Attempted: true})
	case recordErr != nil:
		t.say(TaskProjection{Note: "the run was not recorded (" + recordErr.Error() + "); left started in the tracker", Attempted: true})
	default:
		t.task.Status = domain.StatusDone
		ref, err := t.tracker.ProjectFinished(ctx, t.task)
		t.say(attempted(ref, err, "finished"))
	}
}

func (t tracked) say(p TaskProjection) {
	if t.projected != nil {
		t.projected(p)
	}
}

// exhaustionWindow is how much of a session's tail is kept to be read for a
// limit. A limit is announced in the agent's last lines — it is the reason the
// process is stopping — so the window only has to outlast whatever the agent
// prints while giving up.
const exhaustionWindow = 8 << 10

// watched sends the agent's output to the caller's writer AND to the tail the
// rotation reads. A caller that passed nil still gets nothing; what it does
// not do is switch the watching off, because a daemon that discards output is
// exactly the caller that cannot notice a limit by reading it.
func watched(watch io.Writer, w io.Writer) io.Writer {
	if w == nil {
		return watch
	}
	return io.MultiWriter(watch, w)
}

// sessionSlot chooses the subscription a session runs under: this agent's
// best subscription that is not resting, then — only when every one of them
// is parked — another agent's, which is what the optional codex credential is
// for.
//
// A named model blocks that fallthrough. A model names ONE agent's models, so
// switching agent to honour it would either fail on the other agent's missing
// model flag or run something the caller did not ask for; staying put and
// letting the limit be hit is the honest half of that trade.
//
// A subscription whose measurement says it is spent is skipped
// and parked before it is spent on anything, and the rest are taken most
// headroom first (domain.MoreHeadroom) — the whole of what measuring buys over
// matching a phrase in what the last agent printed. It returns the reading it
// took so the run record can say what the choice was made on.
//
// When everything is parked it launches anyway; see ownSlots. A launch with
// an owner does not: it runs on the owner's slot or not at all.
func (s Service) sessionSlot(ctx context.Context, readings map[string]domain.Quota, agent, model string, pay payer) (domain.Slot, domain.Quota, bool) {
	if next, ok := s.nextSlot(ctx, readings, agent, model, pay); ok {
		return next.slot, next.quota, true
	}
	if pay.owner != "" {
		return domain.Slot{}, domain.Quota{}, false
	}
	own := s.ownSlots(agent)[0]
	return own, readings[quotaKey(own)], true
}

// nextSlot is the best slot neither resting nor read as out: agent's own,
// then — where no model and no owner was named — another agent's, codex last.
// An owner keeps only agent's slots under the owner's account.
func (s Service) nextSlot(ctx context.Context, readings map[string]domain.Quota, agent, model string, pay payer) (reading, bool) {
	now := s.now()
	if available := s.unspent(ctx, readings, s.owned(s.Credentials.Available(agent, now), pay)); len(available) > 0 {
		return available[0], true
	}
	if model == "" && pay.owner == "" {
		if fallback := s.unspent(ctx, readings, s.Credentials.Fallback(agent, now)); len(fallback) > 0 {
			return fallback[0], true
		}
	}
	return reading{}, false
}

// payer is who a launch is billed to: owner, "" for no one, and whether it
// runs in its owner's home in the agent container, AsOwner's.
type payer struct {
	owner  string
	handed bool
}

func (s Service) payer(req SessionRequest) payer {
	return payer{owner: req.Owner, handed: s.AsOwner != nil && req.SavedTask != ""}
}

// owned is the slots that may pay for a launch billed to pay (pays).
func (s Service) owned(slots []domain.Slot, pay payer) []domain.Slot {
	var out []domain.Slot
	for _, slot := range slots {
		if s.pays(slot, pay) {
			out = append(out, slot)
		}
	}
	return out
}

// pays is whether slot may pay for a launch billed to pay, by its kind.
// A stored token pays for its own owner's launches alone. A profile pays for
// a run attributed to no one, for an owner logged into it, and for every run of the operator, who owns this
// machine's profiles whichever account each is. A launch handed to its
// agent container (payer.handed) is paid only by a slot whose login travels
// in its environment: a profile or codex home is a directory of the worker's
// own, which that container does not mount, and launched there it is not logged in.
func (s Service) pays(slot domain.Slot, pay payer) bool {
	c, owner := slot.Credential, pay.owner
	switch {
	case c.Owner != "":
		return owner != "" && strings.EqualFold(c.Account, owner)
	case pay.handed:
		return false
	case owner == "":
		return true
	}
	return strings.EqualFold(c.Account, owner) || strings.EqualFold(owner, s.Operator)
}

// OwnerWaiting refuses a launch whose owner has no slot free on this worker:
// Until is zero where the owner has none at all, else when the first of
// theirs comes back.
type OwnerWaiting struct{ domain.Unavailable }

func (w OwnerWaiting) Error() string {
	if w.Until.IsZero() {
		return "waiting: " + w.Name + " has no subscription on this worker"
	}
	return "waiting: " + w.Name + "'s subscription is out until " + w.Until.Format("15:04")
}

// ownerWaiting is why pay's slots are all out, from when each rests until.
func (s Service) ownerWaiting(pay payer) OwnerWaiting {
	w := OwnerWaiting{domain.Unavailable{Name: pay.owner, Reason: domain.ReasonNoSeat}}
	for _, slot := range s.owned(s.Credentials.Slots(), pay) {
		until := s.Credentials.RestingUntil(slot)
		if w.Until.IsZero() || until.Before(w.Until) {
			w.Reason, w.Until = domain.ReasonSpent, until
		}
	}
	return w
}

// reading is a slot and what its account was measured to have, where anything
// measured it. The two travel together because the run record says what the
// choice was made on.
type reading struct {
	slot  domain.Slot
	quota domain.Quota
}

// unspent drops the slots a measurement says have nothing left — a spent
// window, parked until it refills; a spend cap alone is room, since the spend
// pays only for turns past a spent window — and orders the rest most headroom
// first.
//
// A slot nothing measured stays in, behind the measured ones: an unread quota
// is not a spent one. Those are exactly the slots the phrase match still
// covers, which is why that guess is kept rather than replaced.
func (s Service) unspent(ctx context.Context, readings map[string]domain.Quota, slots []domain.Slot) []reading {
	var out []reading
	for _, slot := range slots {
		if _, out := s.refused(ctx, slot); out {
			continue
		}
		quota := readings[quotaKey(slot)]
		if quota.Known() && quota.Spent() {
			s.Credentials.RestUntil(slot, quota.SpentUntil(), s.now())
			continue
		}
		out = append(out, reading{slot: slot, quota: quota})
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i].slot.Credential, out[j].slot.Credential
		if ra, rb := s.Pins.Rank(a.Name, a.Account), s.Pins.Rank(b.Name, b.Account); ra != rb {
			return ra < rb
		}
		return domain.MoreHeadroom(out[i].quota, out[j].quota, s.now())
	})
	return out
}

// skipped is AgentRun.Skipped: this agent's other slots that are seatless or
// spend-capped by a refusal still standing.
func (s Service) skipped(ctx context.Context, readings map[string]domain.Quota, chosen domain.Slot) string {
	var out []string
	for _, slot := range s.Credentials.Slots() {
		if slot.Agent != chosen.Agent || sameSlot(slot, chosen) {
			continue
		}
		u, refused := s.refused(ctx, slot)
		if refused && u.Reason != domain.ReasonSpent {
			out = append(out, slot.Credential.Name+" "+u.Word())
		}
	}
	return strings.Join(out, ", ")
}

// readings is one measurement of every account and codex home, keyed by
// quotaKey, holding only what is fresh (see fresh and CodexReading). A source
// that could not be asked is no readings, which leaves its slots to the phrase
// match.
func (s Service) readings(ctx context.Context) map[string]domain.Quota {
	out := map[string]domain.Quota{}
	if s.Credentials == nil {
		return out
	}
	if s.Usage != nil {
		usage, _ := s.Usage.Usage(ctx)
		for _, u := range usage {
			if q, why := fresh(u, s.now()); why == "" {
				out[strings.ToLower(u.Account)] = q
			}
		}
	}
	for _, slot := range s.Credentials.Slots() {
		if home := codexHome(slot); home != "" && s.Codex != nil {
			q, err := s.Codex.Read(ctx, home)
			if q, why := CodexReading(q, err, s.now()); why == "" {
				out[quotaKey(slot)] = q
			}
		}
	}
	return out
}

// ownSlots lists this agent's own subscriptions in preference order: the ones
// that are not resting, or — when every one of them is parked — all of them
// anyway. Never empty: an agent with nothing configured gets one ambient slot,
// which is what cappy used before a rotation existed.
//
// Launching under a subscription that may still be out is deliberate. Every
// rest is inferred from one phrase in one process's output, and refusing to
// work on the strength of that guess is the worse failure of the two.
func (s Service) ownSlots(agent string) []domain.Slot {
	if available := s.owned(s.Credentials.Available(agent, s.now()), payer{}); len(available) > 0 {
		return available
	}
	var own []domain.Slot
	for _, slot := range s.owned(s.Credentials.Slots(), payer{}) {
		if slot.Agent == agent {
			own = append(own, slot)
		}
	}
	if len(own) == 0 {
		return []domain.Slot{{Agent: agent}}
	}
	return own
}

// slotNamed is agent's slot under the subscription called name, the ambient
// one where the rotation holds none for agent; a stored token's only where
// owner is its own.
func (s Service) slotNamed(agent, name, owner string) (domain.Slot, bool) {
	var own []domain.Slot
	for _, slot := range s.Credentials.Slots() {
		if t := slot.Credential.Owner; t != "" && !strings.EqualFold(t, owner) {
			continue
		}
		if slot.Agent == agent {
			own = append(own, slot)
		}
	}
	if len(own) == 0 {
		own = []domain.Slot{{Agent: agent}}
	}
	for _, slot := range own {
		if slot.Credential.Name == name {
			return slot, true
		}
	}
	return domain.Slot{}, false
}

// onDone wraps the caller's own completion callback so the run is recorded
// first. The caller's callback runs whatever the recording did: a chat message
// that never arrived because the run log was unwritable would be a second
// failure reported in place of the first.
func (s Service) onDone(ctx context.Context, run AgentRun, identify func() agentlog.Identity, slot domain.Slot, watch *tail.Writer, task tracked, handOn func(domain.Unavailable) bool, callerDone func(error)) func(error) {
	return func(agentErr error) {
		// A refused credential is the one ending that IS handed to the next
		// slot, and only when it came within refusalWindow of the start. A
		// seatless or spend-capped account is turned away by the CLI's first
		// request, before a turn — no tool has run and the worktree is as it
		// was handed over — so that is not a session yet, and a second launch
		// over the same tree is still one agent's work inside one claim. A
		// session refused later has been working, and gets what a limit gets:
		// not re-asked, and its slot parked for the next launch.
		if u, refused := domain.Unavailability(watch.Text(), s.now()); refused {
			s.refuse(ctx, slot, u)
			if s.now().Sub(run.StartedAt) < refusalWindow && handOn(u) {
				if callerDone != nil {
					callerDone(agentErr)
				}
				return
			}
		}
		// A session is never re-run under the next subscription. The agent has
		// been editing a working tree, so a second one over the same tree would
		// be two agents' work inside one claim, and the single run this launch
		// writes would have to describe both. What the limit buys is the NEXT
		// launch: the slot is parked, and whatever is queued behind this task
		// starts somewhere that still has quota.
		if domain.Exhausted(watch.Text()) {
			s.Credentials.Exhausted(slot, s.now())
		}
		run.Session = identify()
		task.finish(context.WithoutCancel(ctx), s.record(ctx, run, agentErr), agentErr)
		if callerDone != nil {
			callerDone(agentErr)
		}
	}
}

// record stamps the finishing time on and writes the run.
//
// A failed write is swallowed on purpose, and it is the one place in this
// package that swallows anything: this runs from the process-exit goroutine,
// long after Launch returned, so there is no caller left to return it to. It is
// returned only so a saved task's finish is not projected over it. What
// it costs is bounded and self-repairing — the claimed task keeps reading as in
// flight until a later reconciliation, which is the same state the crash it
// stands in for would have left.
func (s Service) record(ctx context.Context, run AgentRun, agentErr error) error {
	run.FinishedAt = s.now()
	run.Err = agentErr
	// The launch's context is what ENDED this agent when a caller cancelled
	// it, and the run store refuses a cancelled one — so recording under it
	// would lose exactly the launches a caller deliberately stopped, which is
	// the half of one-run-per-launch nothing else can restate. The values
	// carry; the cancellation does not.
	return s.Runs.RecordAgentRun(context.WithoutCancel(ctx), run)
}

// gitRefs asks where each of the launch's repositories sits — its working
// directory when it names none — and leaves out whichever nothing can say
// about. A project folder that is not a git repository is a configuration
// mistake this is not the place to discover.
func (s Service) gitRefs(ctx context.Context, workDir string, repositories []string) []GitRef {
	if s.GitRefs == nil {
		return nil
	}
	if len(repositories) == 0 {
		repositories = []string{workDir}
	}
	var refs []GitRef
	for _, dir := range repositories {
		if ref, err := s.GitRefs.Ref(ctx, dir); err == nil {
			refs = append(refs, ref)
		}
	}
	return refs
}

// CompletionRequest is one one-shot question for a completion agent.
type CompletionRequest struct {
	Agent  string
	Prompt string
	Model  string // optional
	Schema string // optional; requests structured output, refused when unsupported
}

// Complete runs a completion agent to completion and returns its stdout
// verbatim. Callers parse it themselves — this package never interprets an
// agent's answer, so nothing here can turn a malformed reply into a
// confident one.
func (s Service) Complete(ctx context.Context, req CompletionRequest) ([]byte, error) {
	if s.Runner == nil {
		return nil, fmt.Errorf("agentrun: no command runner configured")
	}
	binding := s.registry().Lookup(req.Agent)
	var lastErr error
	for _, slot := range s.completionSlots(ctx, req.Agent) {
		inv, err := binding.CompletionArgs(req.Prompt, req.Model, req.Schema, slot.Credential)
		if err != nil {
			return nil, err
		}
		out, runErr := s.Runner.Run(ctx, inv.Argv, inv.Env)
		if runErr == nil {
			return out, nil
		}
		// Unlike a session, a completion IS re-run: it edits nothing, its whole
		// output is the answer, and a failed one produced none — so asking the
		// next subscription the same question costs a second process and can
		// change nothing but which account paid. Anything that is not a limit
		// is returned as it is, because retrying a malformed prompt against
		// three subscriptions is three identical failures.
		if u, refused := domain.Unavailability(runErr.Error(), s.now()); refused {
			s.refuse(ctx, slot, u)
			lastErr = runErr
			continue
		}
		if !domain.Exhausted(runErr.Error()) {
			return nil, runErr
		}
		s.Credentials.Exhausted(slot, s.now())
		lastErr = runErr
	}
	return nil, lastErr
}

// completionSlots lists the subscriptions a completion may be asked of: this
// agent's own, and never another agent's.
//
// There is no fallthrough here and the asymmetry with a session is deliberate.
// A session's fallback is a second coding agent doing the same job; a
// completion agent's answer is parsed by its caller against a schema it asked
// that agent for, so a different agent is a different answer shape rather than
// the same work paid for elsewhere.
func (s Service) completionSlots(ctx context.Context, agent string) []domain.Slot {
	own := s.ownSlots(agent)
	usable := s.unspent(ctx, s.readings(ctx), own)
	if len(usable) == 0 {
		// Every one of them reads as spent. Asking anyway is the same trade
		// ownSlots makes: a reading can be stale or wrong, and refusing to
		// answer at all is the worse of the two failures.
		return own
	}
	slots := make([]domain.Slot, 0, len(usable))
	for _, r := range usable {
		slots = append(slots, r.slot)
	}
	return slots
}

// Completer binds a Service to one agent and model, so a caller that only
// ever asks one agent for text can depend on a two-argument Complete rather
// than on this whole package's request types. It is what project inference's advisory
// selector and agentrun's own prompt rewriting both hold — one bridge,
// declared where agents live, instead of a copy in each caller's adapter.
type Completer struct {
	Service Service
	Agent   string
	Model   string
}

// Complete asks the bound agent for one answer. schema, when non-empty,
// requests structured output.
func (c Completer) Complete(ctx context.Context, prompt, schema string) ([]byte, error) {
	return c.Service.Complete(ctx, CompletionRequest{Agent: c.Agent, Prompt: prompt, Model: c.Model, Schema: schema})
}

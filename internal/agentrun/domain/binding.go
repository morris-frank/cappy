package domain

import (
	"fmt"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// Binding is how one agent is invoked, as argv — never as a command line.
// Every field is a separate argv element, so nothing a prompt contains can
// ever be read as syntax: there is no shell for it to reach.
type Binding struct {
	// Name is what configuration, chat, and the CLI call this agent.
	Name string
	// Harness is the agent harness this binding runs, which is what makes a
	// session id it carries name a session (Identity). Empty for an agent
	// whose sessions nothing in cappy reads.
	Harness agentlog.Harness
	// Command is argv[0] plus any fixed leading subcommand, e.g.
	// {"codex", "exec"}. Empty means "the agent's own name, no subcommand".
	Command []string
	// ModelFlag carries a model choice, e.g. "-m"; empty when the agent has
	// no model flag, in which case a requested model is refused rather than
	// silently dropped.
	ModelFlag string
	// SchemaFlag requests structured output, e.g. "--schema"; empty when the
	// agent cannot be asked for it, in which case a requested schema is
	// refused rather than silently dropped.
	SchemaFlag string
	// ToolsFlag carries a tool allowlist, e.g. "--allowedTools"; empty when
	// the agent has no such flag, in which case a requested allowlist is
	// refused rather than silently dropped — the third member of a family
	// whose whole point is that an agent never runs with less than it was
	// asked for and nobody told.
	ToolsFlag string
	// PermissionModeFlag sets a session's permission mode, e.g.
	// "--permission-mode"; empty refuses a requested mode, as ToolsFlag does.
	PermissionModeFlag string
	// SessionFlags are fixed argv elements a working session needs and a
	// completion does not. claude's is `-p`, and it is not a preference: the
	// CLI starts an interactive session by default, so a launch made with no
	// terminal attached to it is a launch waiting for a keypress nobody is
	// there to make.
	SessionFlags []string
	// SessionIDFlag hands a session a caller-chosen id, e.g. "--session-id",
	// and ResumeFlag reopens one by that id, e.g. "-r". A binding needs both
	// or neither: an id nothing can resume by is not worth telling anyone.
	// Unlike the flags above, an id the binding cannot carry is dropped and
	// not refused — it changes nothing about the work, only whether a person
	// is told how to pick it up, and Invocation.SessionID says which happened.
	SessionIDFlag string
	ResumeFlag    string
	// ReportsThread is a binding that chooses its own session id and says
	// which on stdout: SessionFlags make stdout a JSONL event stream whose
	// thread.started line (ThreadStarted) names the id, and whose
	// agent_message items (AgentMessage) are what the agent said.
	// ResumeCommand then reopens that id as a subcommand after Command,
	// e.g. {"resume"}, where ResumeFlag would be a flag.
	ReportsThread bool
	ResumeCommand []string
	// SteerFlags make a session read its turns from stdin, one stream-json
	// user message per line, so a message written while it runs reaches the
	// turn in progress. The prompt is then written to stdin rather than
	// handed as an argument, and stdout is stream-json whose result line
	// (StreamResult) is what the text output would have been. Empty is a
	// binding nobody can steer.
	SteerFlags []string
	// PromptOnStdin hands a session's prompt to its stdin rather than as its
	// trailing argument: Linux refuses any one argument over 128 KiB, and a
	// pass's prompt carries the whole saved-task library (E2BIG on the
	// worker, 2026-10-26, at 821 tasks). Invocation.Input is then the prompt.
	PromptOnStdin bool
	// Completion is true when this agent answers one-shot on stdout — an
	// LLM CLI rather than a coding agent that edits a working tree.
	// Complete refuses a non-completion agent, and a session Launch refuses
	// a completion-only one, so the two never get crossed.
	Completion bool
}

// sessionSettings is the --settings every claude session is launched with.
const sessionSettings = `{"fastMode":false,"env":{"CLAUDE_CODE_DISABLE_BACKGROUND_TASKS":"1","BASH_MAX_TIMEOUT_MS":"3600000"}}`

// Registry resolves an agent name to its binding.
type Registry map[string]Binding

// DefaultRegistry is the set of agents this package knows how to invoke. An
// agent absent from it still works — Lookup falls back to the passthrough
// binding below, which is exactly what every harness name in config.toml
// meant before this registry existed — but naming it here is what buys a
// non-default argv, a model flag, or structured output.
func DefaultRegistry() Registry {
	return Registry{
		// claude takes the prompt as a trailing positional argument, and `-p`
		// is what makes it answer instead of opening a session: every launch
		// cappy makes is headless, its output going to writers a caller
		// supplied, and an interactive claude on the other end of those is a
		// process waiting forever. The two flags below were absent while the
		// only thing that launched claude was a chat message, which is also
		// why a model request used to be refused outright.
		"claude": {
			Name:      "claude",
			Harness:   agentlog.HarnessClaudeCode,
			ModelFlag: "--model",
			ToolsFlag: "--allowedTools",
			// Wins over settings.json's defaultMode, auto on the operator's
			// machine; only a caller asking for a mode gets the flag.
			PermissionModeFlag: "--permission-mode",
			// Fast mode off is pinned, not inherited: settings.json sets
			// "fastMode": true and every rotation profile links to it, and a
			// loop billed at fast rates burns quota faster than the cap and
			// burn assume. Measured 2026-10-02 against claude 2.1.287: under
			// `-p` the file's setting is already ignored (fast_mode_state
			// "off", reason sdk_opt_in_required) and only --settings turns it
			// on, so this pins today's default; removing it lets any later
			// opt-in re-enable fast mode for every launch.
			//
			// Background tasks are off for the same reason a session is `-p`:
			// nothing is there to wake it. On 2026-10-04 an integrator pass
			// backgrounded `mise run check`, ended its turn "waiting", and the
			// session ended with three PRs unmerged and its run ok. Measured
			// against claude 2.1.289: this env drops run_in_background from
			// the Bash tool, and the hour's ceiling lets a check under load
			// finish in the foreground instead.
			SessionFlags:  []string{"-p", "--settings", sessionSettings},
			SessionIDFlag: "--session-id",
			ResumeFlag:    "-r",
			// Measured 2026-09-25 against claude 2.1.282: a user message
			// written to this stdin while a `-p` turn runs a tool is taken
			// at the next tool boundary and answered in that same turn, with
			// one result line; stream-json input refuses any other output
			// format; and the process outlives its result until stdin
			// closes, which is why the launch closes it on the result.
			SteerFlags: []string{"--input-format", "stream-json", "--output-format", "stream-json", "--verbose"},
			// Measured 2026-10-26 against claude on this machine: `-p` reads
			// the prompt from stdin, a `-r` resume's next turn too.
			PromptOnStdin: true,
		},
		// codex needs its non-interactive subcommand; without `exec` it
		// opens its TUI, which has no terminal to attach to here. Measured
		// 2026-09-25 against codex-cli 0.156.1: `--json`'s first line is
		// thread.started naming the thread, and `codex exec resume <id>
		// <prompt>` continues it, found only under the CODEX_HOME it ran in.
		"codex": {
			Name: "codex", Harness: agentlog.HarnessCodex, Command: []string{"codex", "exec"}, SessionFlags: []string{"--json"},
			ReportsThread: true, ResumeCommand: []string{"resume"},
		},
		// llm (https://llm.datasette.io) is the completion agent project inference's
		// advisory selector and agentrun's prompt rewriting run through. It
		// is the only binding today that is not a coding agent.
		"llm": {Name: "llm", ModelFlag: "-m", SchemaFlag: "--schema", Completion: true},
	}
}

// Lookup returns the binding for name. An unregistered name resolves to a
// passthrough binding — argv[0] is the name, the prompt is its one trailing
// argument — which keeps a harness configured in config.toml but unknown
// here working exactly as it did before the registry existed, rather than
// failing a launch over an agent this registry merely has no opinion about.
func (r Registry) Lookup(name string) Binding {
	if b, ok := r[name]; ok {
		return b
	}
	return Binding{Name: name}
}

// Names lists every registered agent, for a caller that wants to show the
// choice rather than make it.
func (r Registry) Names() []string {
	names := make([]string, 0, len(r))
	for name := range r {
		names = append(names, name)
	}
	return names
}

// Invocation is one fully resolved argv, ready for a process starter, and the
// environment additions that say which subscription pays for it.
//
// Env is a Credential's, carried here rather than resolved by whatever starts
// the process: which subscription a launch runs under is a decision, and a
// decision made in an adapter is one nothing can assert about.
type Invocation struct {
	Argv []string
	Env  []string
	// SessionID is the id the session was handed, empty when none was asked
	// for or the binding could not carry one.
	SessionID string
	// Steered is true when the prompt is not in Argv and must be written to
	// stdin as StreamUserMessage, as every later turn is.
	Steered bool
	// Input is the prompt where it is not in Argv and is the process's whole
	// stdin (Binding.PromptOnStdin); empty otherwise.
	Input string
}

// SessionArgs builds the argv that runs agent on prompt as a working
// session: it edits a working tree and reports through its own channels. cred
// selects the subscription; its zero value is the ambient environment.
func (b Binding) SessionArgs(prompt, model string, cred Credential) (Invocation, error) {
	return b.Session(SessionInvocation{Prompt: prompt, Model: model}, cred)
}

// SessionInvocation is everything a working session can be asked for beyond
// the prompt. It is a struct and not three more parameters because the list
// grew a third member the day a launcher needed a tool allowlist, and a
// fourth is likelier than not.
type SessionInvocation struct {
	Prompt string
	Model  string
	// Tools is the allowlist handed to the agent, already in the agent's own
	// spelling — comma-separated for claude. Empty asks for nothing and is
	// what every launch before a work loop existed did.
	Tools string
	// PermissionMode is passed through PermissionModeFlag; empty asks for none.
	PermissionMode string
	// SessionID is a UUID the caller minted, passed through SessionIDFlag.
	SessionID string
	// Resume is an existing session's id, reopened through ResumeFlag with
	// the prompt as its next turn. It outranks SessionID where the binding
	// can resume and is dropped where it cannot, as SessionID is.
	Resume string
	// Steer asks for a session that reads its turns from stdin. Dropped where
	// the binding has no SteerFlags, and Invocation.Steered says which.
	Steer bool
}

// Session builds the argv that runs one working session.
func (b Binding) Session(req SessionInvocation, cred Credential) (Invocation, error) {
	if b.Completion {
		return Invocation{}, fmt.Errorf("harness: %q is a completion agent and cannot run a session", b.Name)
	}
	fixed, id := b.SessionFlags, ""
	switch resumable := b.Resumes(); {
	case resumable && req.Resume != "" && len(b.ResumeCommand) > 0:
		fixed, id = append(append(append([]string{}, b.ResumeCommand...), fixed...), req.Resume), req.Resume
	case resumable && req.Resume != "":
		fixed, id = append(append([]string{}, fixed...), b.ResumeFlag, req.Resume), req.Resume
	case resumable && req.SessionID != "" && b.SessionIDFlag != "":
		fixed, id = append(append([]string{}, fixed...), b.SessionIDFlag, req.SessionID), req.SessionID
	}
	steered := req.Steer && b.Steers()
	if steered {
		fixed = append(append([]string{}, fixed...), b.SteerFlags...)
	}
	if req.PermissionMode != "" {
		if b.PermissionModeFlag == "" {
			return Invocation{}, fmt.Errorf("harness: agent %q has no permission mode flag; refusing to drop mode %q", b.Name, req.PermissionMode)
		}
		fixed = append(append([]string{}, fixed...), b.PermissionModeFlag, req.PermissionMode)
	}
	inv, err := b.build(req.Prompt, req.Model, "", req.Tools, fixed, cred)
	if err == nil {
		inv.SessionID = id
		switch {
		case steered:
			inv.Argv, inv.Steered = inv.Argv[:len(inv.Argv)-1], true
		case b.PromptOnStdin:
			inv.Argv, inv.Input = inv.Argv[:len(inv.Argv)-1], req.Prompt
		}
	}
	return inv, err
}

// Identity is session id as the shared kernel names it: under this binding's
// harness, and nothing where either is missing.
func (b Binding) Identity(id string) agentlog.Identity {
	if b.Harness == "" || id == "" {
		return agentlog.Identity{}
	}
	return agentlog.Identity{Harness: b.Harness, SessionID: id}
}

// Steers is whether a session under this binding can read turns from stdin.
func (b Binding) Steers() bool { return len(b.SteerFlags) > 0 }

// Resumes is whether the binding can reopen a session by id: it needs a way
// to learn the id — handing one out, or reading the one it reported — and a
// way to reopen by it.
func (b Binding) Resumes() bool {
	return b.SessionIDFlag != "" && b.ResumeFlag != "" || b.ReportsThread && len(b.ResumeCommand) > 0
}

// ResumeArgv is the argv that reopens session id interactively, nil when the
// binding cannot resume one.
func (b Binding) ResumeArgv(id string) []string {
	if id == "" || !b.Resumes() {
		return nil
	}
	argv := []string{b.Name}
	if len(b.Command) > 0 {
		argv = []string{b.Command[0]}
	}
	if len(b.ResumeCommand) > 0 {
		return append(append(argv, b.ResumeCommand...), id)
	}
	return append(argv, b.ResumeFlag, id)
}

// CompletionArgs builds the argv that asks agent for one answer on stdout.
// schema, when non-empty, requests structured output. cred selects the
// subscription; its zero value is the ambient environment.
func (b Binding) CompletionArgs(prompt, model, schema string, cred Credential) (Invocation, error) {
	if !b.Completion {
		return Invocation{}, fmt.Errorf("harness: %q is a session agent and cannot answer a one-shot completion", b.Name)
	}
	return b.build(prompt, model, schema, "", nil, cred)
}

// build is the one place an agent's argv is assembled. A model or schema the
// binding has no flag for is an error, never a silent drop: a caller that
// asked for a model and got the default back would be told a lie about what
// ran.
func (b Binding) build(prompt, model, schema, tools string, fixed []string, cred Credential) (Invocation, error) {
	if strings.TrimSpace(b.Name) == "" {
		return Invocation{}, fmt.Errorf("harness: an agent binding needs a name")
	}
	argv := append([]string{}, b.Command...)
	if len(argv) == 0 {
		argv = []string{b.Name}
	}
	argv = append(argv, fixed...)
	if tools != "" {
		if b.ToolsFlag == "" {
			return Invocation{}, fmt.Errorf("harness: agent %q has no tool allowlist flag; refusing to run it with more than it was asked for", b.Name)
		}
		// One argument, joined by "=": claude's --allowedTools is variadic,
		// so with no flag after it the prompt was taken as a tool and `-p`
		// exited 1 with no input (the cockpit's overview, 2026-10-05).
		argv = append(argv, b.ToolsFlag+"="+tools)
	}
	if schema != "" {
		if b.SchemaFlag == "" {
			return Invocation{}, fmt.Errorf("harness: agent %q cannot be asked for structured output", b.Name)
		}
		argv = append(argv, b.SchemaFlag, schema)
	}
	if model != "" {
		if b.ModelFlag == "" {
			return Invocation{}, fmt.Errorf("harness: agent %q has no model flag; refusing to drop model %q", b.Name, model)
		}
		argv = append(argv, b.ModelFlag, model)
	}
	return Invocation{Argv: append(argv, prompt), Env: cred.Env}, nil
}

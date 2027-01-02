// Package app is the worker's API: the catalogue's `api` rows rendered as
// routes, the ports behind them, and the events stream a desk client draws
// live tabs and notifications from.
//
// It is a driving adapter with no inbound edges, started by `cappy-worker watch`,
// which owns the listener and binds every port below. What lives here is the
// routing table and the rules about what a caller may ask for; what an act
// may do is the context's, asked by the port on every call — a worktree is
// removed where domain.RemovableWorktree allows it whoever confirmed it on
// whichever screen, because the y is the client's and the rule is not.
//
// # Who may call it
//
// Every request is identified before any route runs, save a GitHub webhook
// delivery, which its signature verifies instead (GitHubWebhookPath), and a
// request nobody verified is 401: hosted, the IAP assertion internal/platform/iap verifies,
// as `cappy-corpus serve` does; on a workstation, Operator, which believes the
// configured operator because the listener binds loopback alone. The bind is
// the composition root's, and it refuses to widen one without the other.
//
// # The shape of a route
//
// The verb is the row's name: `POST /v1/task-delete`. A mutating row is POST
// and takes a JSON object with one string per word of its Argument, nothing
// more; a read is GET and takes nothing, save one naming what it reads, a
// session or a file, by the path's last segment — a file answered as the
// bytes themselves. `backlog-add` alone also takes `{"tasks": [...]}`, one
// task per string, drafted together: the tasks tab's scratch pad. Either may
// say `"shared": true` beside it, releasing the task to the team rather than
// saving it as its caller's, `"idle": true`, starting it only while the
// work loop's demand is low, `"raw": true`, saving the words as typed without
// the model's draft, and `"review": true`, leaving its pull requests open for
// a person to merge: the row's Flags, the only booleans a body here carries.
// A recording is the request's body itself, as chat's voice note is. A
// refusal (ErrRefused, ErrNotFound, ErrUnavailable, an invalid request) is
// said in its own words, because the caller is somebody verified and a rule's
// reason is what they act on; any
// other failure is logged and answered as "the operation failed", because a
// failure's words name this machine's paths and vendors.
package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// Prefix is what every route sits under.
const Prefix = "/v1"

const (
	// maxArguments bounds a JSON body: arguments are identifiers and a
	// sentence or two, never a document.
	maxArguments = 1 << 20
	// maxRecording bounds an uploaded recording. It is staged to disk and
	// transcoded on the worker, so the bound is disk, not memory: an hour of
	// 48 kHz 24-bit stereo WAV, as a studio export arrives, is about 1 GB.
	maxRecording = 1 << 30
)

// The errors a port wraps to say which kind of no an answer is. Each is said
// to the caller in the port's own words.
var (
	// ErrRefused is a rule refusing the act: a dirty worktree, a task
	// something ran, a session still running. 409.
	ErrRefused = errors.New("refused")
	// ErrNotFound is an argument naming nothing the worker holds. 404.
	ErrNotFound = errors.New("not found")
	// ErrUnavailable is a dependency the worker cannot reach: a credential,
	// a configuration, a supervisor. 503.
	ErrUnavailable = errors.New("unavailable")
	// ErrInvalid is a request this surface or its port could not read. 400.
	ErrInvalid = errors.New("invalid request")
)

// Answer is what a port answers with: the envelope's summary and data. A
// partial answer says so, as every surface's envelope does.
type Answer struct {
	Summary string
	Data    map[string]any
	Partial bool
}

// Identifier says who sent a request, from a credential this process
// verified. An error is a request nobody verified; the reason is for the log.
type Identifier interface {
	Identify(r *http.Request) (string, error)
}

// Operator is a workstation's Identifier: every request naming this machine
// is the configured operator's. It is only as true as the listener's bind,
// which is why the composition root pairs it with loopback and nothing else,
// and a request naming any other host is a page that rebound a name of its
// own to this address, so is nobody, as cappy-corpus's loopbackOperator.
type Operator string

// Identify answers the operator, or refuses where none is configured or the
// request names a host other than this machine.
func (o Operator) Identify(r *http.Request) (string, error) {
	if strings.TrimSpace(string(o)) == "" {
		return "", errors.New("no operator is configured, so nobody may call this worker")
	}
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if ip := net.ParseIP(host); host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return "", fmt.Errorf("a request naming host %q, not this machine", r.Host)
	}
	return string(o), nil
}

type callerKey struct{}

// CallerFrom answers the verified caller a request is answered for.
func CallerFrom(ctx context.Context) (string, bool) {
	caller, ok := ctx.Value(callerKey{}).(string)
	return caller, ok && caller != ""
}

// Reads are the rows a client refreshes with a plain GET.
type Reads interface {
	Runs(ctx context.Context) (Answer, error)
	Status(ctx context.Context) (Answer, error)
	Tasks(ctx context.Context) (Answer, error)
	// Mine is the saved tasks caller owns, each with its run status and pull
	// request, under "tasks".
	Mine(ctx context.Context, caller string) (Answer, error)
	Questions(ctx context.Context) (Answer, error)
	// Board is every reading a desk client's board draws, under BoardSnapshot.
	Board(ctx context.Context) (Answer, error)
	// AgentSessions is every agent session in the worker's workspace, under
	// AgentSessionsKey, read without the board's workspace walk.
	AgentSessions(ctx context.Context) (Answer, error)
	// Transcript is the tail of one agent session's transcript, by its id:
	// under TranscriptPath, empty where none is filed, and TranscriptTurns.
	Transcript(ctx context.Context, session string) (Answer, error)
}

// BatchLines is SaveBatch's data key: one BatchLine per non-empty line, in
// the lines' order.
const BatchLines = "lines"

// BatchLine is what became of one line of a batch: the task it was saved as,
// or the words of why it was not. Note is said beside a saved one.
type BatchLine struct {
	Line  string `json:"line"`
	Task  string `json:"task,omitempty"`
	Title string `json:"title,omitempty"`
	Note  string `json:"note,omitempty"`
	Error string `json:"error,omitempty"`
}

// The transcript answer's data keys: the worker's path to the file, and its
// tail's turns in the shared kernel's shape.
const (
	TranscriptPath  = "path"
	TranscriptTurns = "turns"
)

// AgentSessionsKey is the session-list answer's data key: the sessions in the
// workspace context's own type.
const AgentSessionsKey = "sessions"

// BoardSnapshot is the board answer's first data key: the snapshot the desk's board
// draws, in the board's own types, each reading beside whether it could be
// taken. This surface carries it and reads none of it.
const BoardSnapshot = "snapshot"

// BoardDesk is the board answer's desk quota reading: each subscription's
// windows and the burn, as the menu bar and morris-frank/launchpad-status-grid's
// pads draw them.
const BoardDesk = "desk"

// BoardAt is when the worker took the board answer's readings, as a time;
// an answer without it says nothing of its age.
const BoardAt = "at"

// BoardCaller is the verified caller the board answer is for, so a desk finds
// its own seat among BoardDesk's by owner without knowing who it signed in as.
const BoardCaller = "caller"

// SaveAs is what a save says beyond its words, one field per flag on
// backlog-add's row.
type SaveAs struct {
	// Shared saves the task as nobody's rather than its caller's.
	Shared bool
	// Idle starts the task only while the work loop's demand is low.
	Idle bool
	// Raw saves the words as typed, without the model's draft.
	Raw bool
	// Review leaves the task's pull requests open for a person to merge.
	Review bool
}

// Library is the saved-task library's writes.
type Library interface {
	// Save saves task as its caller's, or as nobody's when shared.
	Save(ctx context.Context, caller, task string, as SaveAs) (Answer, error)
	// SaveBatch saves one task per non-empty line, drafted as one set, and
	// answers what became of each line under BatchLines.
	SaveBatch(ctx context.Context, caller string, lines []string, as SaveAs) (Answer, error)
	Delete(ctx context.Context, caller, task string) (Answer, error)
	Launch(ctx context.Context, caller, task string) (Answer, error)
	Schedule(ctx context.Context, caller, task, when string) (Answer, error)
	Unschedule(ctx context.Context, caller, task string) (Answer, error)
}

// Questions answers and dismisses what an agent asked.
type Questions interface {
	Answer(ctx context.Context, caller, question, answer string) (Answer, error)
	Dismiss(ctx context.Context, caller, question string) (Answer, error)
}

// Sessions starts and resumes agent sessions. Each returns once the session
// is running; its ending is an event, never this request's reply.
type Sessions interface {
	Resume(ctx context.Context, caller, session, message string) (Answer, error)
	Review(ctx context.Context, caller, repository string, pullRequest int) (Answer, error)
	Overview(ctx context.Context, caller string) (Answer, error)
	// Locate says where a session is reopened by hand, starting nothing.
	Locate(ctx context.Context, caller, session string) (Answer, error)
	// Research starts an agent on question in the knowledge repository,
	// answering its session under ResearchSession where one is known.
	Research(ctx context.Context, caller, question string) (Answer, error)
}

// The research answer's data keys: the session the agent runs as, empty
// where its harness names none at launch, and where it runs.
const (
	ResearchSession = "session"
	ResearchScope   = "scope"
)

// Workspace removes what the board would: a repository is its slug, never a
// path on the worker's disk a client cannot see.
type Workspace interface {
	RemoveWorktree(ctx context.Context, caller, repository, branch string) (Answer, error)
	DeleteBranch(ctx context.Context, caller, repository, branch string) (Answer, error)
}

// PacingChange is which of the pacing button's four presses a call is.
type PacingChange string

const (
	PacingBoost   PacingChange = "boost"
	PacingUnboost PacingChange = "unboost"
	PacingLift    PacingChange = "lift"
	// PacingHold is the operator's hold, spelled as the integrator's WAVE
	// line is — `hold [minutes] [why]` — whose words follow it in the change.
	PacingHold PacingChange = "hold"
)

// Loop is the work loop's board write. Pacing's hold is the words after
// PacingHold, empty for every other change.
type Loop interface {
	Pacing(ctx context.Context, caller string, change PacingChange, hold string) (Answer, error)
}

// Want is where a recording's words were asked to go, and Dictated's
// Destination where they went.
type Want string

const (
	// WantTask saves the words as a task.
	WantTask Want = "task"
	// WantDispatch makes them running work.
	WantDispatch Want = "dispatch"
	// WantRoute lets the worker's router choose a task or a dispatch.
	WantRoute Want = "route"
	// WantText is a dictation: the corrected words, applied nowhere.
	WantText Want = "text"
	// WantTranscript is a transcription: the raw words, applied nowhere.
	WantTranscript Want = "transcript"
)

// Recording is an uploaded recording: the request's body.
type Recording struct {
	Body        io.Reader
	ContentType string
}

// Dictated is a recording transcribed, corrected and sent where it was
// asked. Destination always names where the words went, and Applied says
// whether the worker put them there or hands them back to be put.
type Dictated struct {
	Destination Want
	Applied     bool
	Text        string
	// Detail is the act's own line: the saved task, the agent on it.
	Detail string
	// Note is said beside it: a declined correction, a refused projection.
	Note string
	// Provenance is Text's, where a correction pass made or declined it.
	Provenance *provenance.Block
}

// Dictation is transcription on the worker: the speech key is here, never on
// the desk.
type Dictation interface {
	Dictate(ctx context.Context, caller string, want Want, rec Recording) (Dictated, error)
}

// Audio is speech the worker synthesized, for the desk to play: the speech
// key is the worker's, and the speaker is the desk's.
type Audio struct {
	Bytes  []byte
	Format string
	// Script is what explain's rewrite said, or the model and cast a
	// revoicing spoke with; empty for speak.
	Script string
}

// Speech is speak and explain on the worker.
type Speech interface {
	Speak(ctx context.Context, caller, text string) (Audio, error)
	Explain(ctx context.Context, caller, text string) (Audio, error)
	// Dialogue speaks a transcript's text, a voice per speaker.
	Dialogue(ctx context.Context, caller, transcript string) (Audio, error)
	// Revoice speaks a conversation's transcript in a stock cast drawn afresh,
	// several turns a request.
	Revoice(ctx context.Context, caller, transcript string) (Audio, error)
	// SetSpeechModel chooses the model every speech request speaks with.
	SetSpeechModel(ctx context.Context, caller, model string) (Answer, error)
}

// Releases reads a file of the latest release, for a desk that holds no
// credential to read one: its signature, checked there, vouches for it.
type Releases interface {
	ReleaseFile(ctx context.Context, name string) (io.ReadCloser, int64, error)
}

// ClaudeTokens is the caller's own Claude token on the worker: no method
// names another owner, and none answers the token.
type ClaudeTokens interface {
	ShowClaudeToken(ctx context.Context, caller string) (agentrun.StoredClaudeToken, error)
	SetClaudeToken(ctx context.Context, caller string, token secrets.Value) error
	DeleteClaudeToken(ctx context.Context, caller string) error
}

// Quotas keeps quota readings measured elsewhere: reading is one
// schemas/quota-reading.schema.json document, a reading the port refuses to
// parse is invalid, and one older than the reading kept is answered, not kept.
type Quotas interface {
	PushQuota(ctx context.Context, caller, reading string) (Answer, error)
}

// Ports is everything this surface is answered by.
type Ports struct {
	Reads     Reads
	Library   Library
	Questions Questions
	Sessions  Sessions
	Workspace Workspace
	Loop      Loop
	Dictation Dictation
	Speech    Speech
	Releases  Releases
	Tokens    ClaudeTokens
	Quotas    Quotas
	Events    *Broker
	// GitHub answers GitHubWebhookPath, outside the identifier; nil mounts
	// no such route.
	GitHub *GitHubWebhook
}

// Endpoint answers the catalogue's api rows.
type Endpoint struct {
	catalogue  console.Catalogue
	ports      Ports
	identifier Identifier
	roster     Roster
	logger     *slog.Logger
	// nav is where the shared frame's links go (WithNav).
	nav web.Nav
}

// New builds the endpoint, refusing at construction what would otherwise be
// a defect at the first request: a port nothing binds, a caller nobody
// identifies, and a catalogue that disagrees with the routing table in
// either direction — a row nothing routes, or a route no row names.
func New(catalogue console.Catalogue, ports Ports, identifier Identifier, roster Roster, logger *slog.Logger) (*Endpoint, error) {
	if ports.Reads == nil || ports.Library == nil || ports.Questions == nil || ports.Sessions == nil ||
		ports.Workspace == nil || ports.Loop == nil || ports.Dictation == nil || ports.Speech == nil || ports.Releases == nil || ports.Tokens == nil || ports.Quotas == nil || ports.Events == nil {
		return nil, errors.New("surface/api: every port must be bound")
	}
	if identifier == nil {
		return nil, errors.New("surface/api: a worker's API identifies every caller, and none was given")
	}
	if logger == nil {
		logger = slog.Default()
	}
	endpoint := &Endpoint{catalogue: catalogue, ports: ports, identifier: identifier, roster: roster, logger: logger}

	routes := endpoint.routes()
	routed := make([]string, 0, len(routes))
	for name := range routes {
		routed = append(routed, name)
	}
	if err := catalogue.Conformance(console.SurfaceAPI, routed); err != nil {
		return nil, fmt.Errorf("surface/api: %w", err)
	}
	for _, op := range catalogue.For(console.SurfaceAPI) {
		if err := routes[op.Name].fits(op); err != nil {
			return nil, err
		}
	}
	return endpoint, nil
}

// route is how one operation is answered. Exactly one of read, lookup, write,
// file and stream is set; record may stand beside write, for a row that takes typed
// words or a recording, or alone, for a row that takes only a recording.
type route struct {
	read func(ctx context.Context) (Answer, error)
	// lookup is a read of one thing, named by the path's last segment.
	lookup func(ctx context.Context, caller, name string) (Answer, error)
	write  func(ctx context.Context, caller string, args []string) (Answer, error)
	// batch stands beside write, for a body naming the row's List in its
	// stead. The row's Flags reach write as its last arguments, in the row's
	// order, each "true" or "false", and batch by name.
	batch  func(ctx context.Context, caller string, lines []string, flags map[string]bool) (Answer, error)
	record func(ctx context.Context, caller string, rec Recording) (Answer, error)
	file   func(ctx context.Context, name string) (io.ReadCloser, int64, error)
	stream bool
}

// fits checks one route against its row: a write is mutating, a read and the
// stream are not, and a row that takes only a recording takes no argument.
func (r route) fits(op console.Operation) error {
	arity := op.ArityFor(console.SurfaceAPI)
	switch {
	case (r.write != nil || r.record != nil) != op.Mutating:
		return fmt.Errorf("surface/api: %s is routed as a %s and its row says otherwise", op.Name, r.kind())
	case r.write == nil && r.record != nil && arity != console.ArityNone:
		return fmt.Errorf("surface/api: %s takes only a recording and its row names %q", op.Name, op.ArgumentFor(console.SurfaceAPI))
	case r.read != nil && arity != console.ArityNone, r.stream && arity != console.ArityNone:
		return fmt.Errorf("surface/api: %s is a GET and a GET here takes no argument", op.Name)
	case (r.file != nil || r.lookup != nil) && arity != console.ArityOne:
		return fmt.Errorf("surface/api: %s names what it reads, and that is its one argument", op.Name)
	case (r.batch != nil) != (op.ListFor(console.SurfaceAPI) != ""):
		return fmt.Errorf("surface/api: %s's batch route and its row's List (%q) disagree", op.Name, op.ListFor(console.SurfaceAPI))
	case r.write == nil && len(op.FlagsFor(console.SurfaceAPI)) != 0:
		return fmt.Errorf("surface/api: %s's row names flags %q and no write reads them", op.Name, op.FlagsFor(console.SurfaceAPI))
	}
	return nil
}

func (r route) kind() string {
	if r.write != nil || r.record != nil {
		return "write"
	}
	return "read"
}

// routes is the routing table: the one place this surface says what it can
// answer, keyed by catalogue name so the conformance walk compares operations
// with operations.
func (e *Endpoint) routes() map[string]route {
	p, dictate := e.ports, e.dictate
	return map[string]route{
		"account-runs":       {read: func(ctx context.Context) (Answer, error) { return p.Reads.Runs(ctx) }},
		"workspace-show":     {read: func(ctx context.Context) (Answer, error) { return p.Reads.Status(ctx) }},
		"backlog-list":       {read: func(ctx context.Context) (Answer, error) { return p.Reads.Tasks(ctx) }},
		"backlog-mine":       {read: e.backlogMine},
		"account-token-show": {read: e.accountTokenShow},
		// The token is the request's and the store's alone: the answer is a
		// word, and a refusal's words never quote it.
		"account-token-set": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return Answer{Summary: "stored"}, p.Tokens.SetClaudeToken(ctx, caller, secrets.Value(a[0]))
		}},
		"account-token-delete": {write: func(ctx context.Context, caller string, _ []string) (Answer, error) {
			return Answer{Summary: "deleted"}, p.Tokens.DeleteClaudeToken(ctx, caller)
		}},
		"quota-push": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Quotas.PushQuota(ctx, caller, a[0])
		}},
		"question-list": {read: func(ctx context.Context) (Answer, error) { return p.Reads.Questions(ctx) }},
		"board":         {read: e.board},
		"session-list":  {read: func(ctx context.Context) (Answer, error) { return p.Reads.AgentSessions(ctx) }},
		"session-show": {lookup: func(ctx context.Context, _, session string) (Answer, error) {
			return p.Reads.Transcript(ctx, session)
		}},
		"speech-say": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return spoken(p.Speech.Speak(ctx, caller, a[0]))
		}},
		"speech-narrate": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return spoken(p.Speech.Explain(ctx, caller, a[0]))
		}},
		"speech-dialogue": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return spoken(p.Speech.Dialogue(ctx, caller, a[0]))
		}},
		"speech-revoice": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return spoken(p.Speech.Revoice(ctx, caller, a[0]))
		}},
		"speech-model-set": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Speech.SetSpeechModel(ctx, caller, a[0])
		}},
		"recording-transcribe": {record: dictate(WantTranscript)},
		"recording-clean":      {record: dictate(WantText)},
		"events":               {stream: true},
		"release": {file: func(ctx context.Context, name string) (io.ReadCloser, int64, error) {
			return p.Releases.ReleaseFile(ctx, name)
		}},
		"backlog-add": {
			write: func(ctx context.Context, caller string, a []string) (Answer, error) {
				return p.Library.Save(ctx, caller, a[0], SaveAs{Shared: a[1] == "true", Idle: a[2] == "true", Raw: a[3] == "true", Review: a[4] == "true"})
			},
			batch: func(ctx context.Context, caller string, lines []string, flags map[string]bool) (Answer, error) {
				return p.Library.SaveBatch(ctx, caller, lines, SaveAs{Shared: flags["shared"], Idle: flags["idle"], Raw: flags["raw"], Review: flags["review"]})
			},
		},
		"backlog-delete": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Library.Delete(ctx, caller, a[0])
		}},
		"backlog-start": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Library.Launch(ctx, caller, a[0])
		}},
		"backlog-schedule": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Library.Schedule(ctx, caller, a[0], a[1])
		}},
		"backlog-unschedule": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Library.Unschedule(ctx, caller, a[0])
		}},
		"question-answer": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Questions.Answer(ctx, caller, a[0], a[1])
		}},
		"question-dismiss": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Questions.Dismiss(ctx, caller, a[0])
		}},
		"session-locate": {lookup: func(ctx context.Context, caller, session string) (Answer, error) {
			return p.Sessions.Locate(ctx, caller, session)
		}},
		"session-continue": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Sessions.Resume(ctx, caller, a[0], a[1])
		}},
		"workspace-review": {write: e.workspaceReview},
		"workspace-research": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Sessions.Research(ctx, caller, a[0])
		}},
		"workspace-summarize": {write: func(ctx context.Context, caller string, _ []string) (Answer, error) {
			return p.Sessions.Overview(ctx, caller)
		}},
		"workspace-remove-worktree": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Workspace.RemoveWorktree(ctx, caller, a[0], a[1])
		}},
		"workspace-delete-branch": {write: func(ctx context.Context, caller string, a []string) (Answer, error) {
			return p.Workspace.DeleteBranch(ctx, caller, a[0], a[1])
		}},
		"loop-set-pace":    {write: e.loopSetPace},
		"recording-start":  {record: dictate(WantDispatch)},
		"recording-decide": {record: dictate(WantRoute)},
	}
}

// dictate routes a recording to the dictation port, wanting want of it.
func (e *Endpoint) dictate(want Want) func(context.Context, string, Recording) (Answer, error) {
	return func(ctx context.Context, caller string, rec Recording) (Answer, error) {
		done, err := e.ports.Dictation.Dictate(ctx, caller, want, rec)
		if err != nil {
			return Answer{}, err
		}
		return done.answer(), nil
	}
}

// backlogMine is backlog-mine: the caller's own tasks.
func (e *Endpoint) backlogMine(ctx context.Context) (Answer, error) {
	caller, _ := CallerFrom(ctx)
	return e.ports.Reads.Mine(ctx, caller)
}

// accountTokenShow is account-token-show: whether, and since when, the
// caller's Claude token is stored, never the token.
func (e *Endpoint) accountTokenShow(ctx context.Context) (Answer, error) {
	caller, _ := CallerFrom(ctx)
	shown, err := e.ports.Tokens.ShowClaudeToken(ctx, caller)
	if err != nil || !shown.Stored {
		return Answer{Summary: "no Claude token stored", Data: map[string]any{"stored": false}}, err
	}
	return Answer{
		Summary: "a Claude token stored since " + shown.Since.UTC().Format(time.RFC3339),
		Data:    map[string]any{"stored": true, "since": shown.Since},
	}, nil
}

// board is the board read, stamped with the caller it was read for.
func (e *Endpoint) board(ctx context.Context) (Answer, error) {
	a, err := e.ports.Reads.Board(ctx)
	if caller, ok := CallerFrom(ctx); ok && err == nil {
		// A shared read's map is another request's too.
		a.Data = maps.Clone(a.Data)
		if a.Data == nil {
			a.Data = map[string]any{}
		}
		a.Data[BoardCaller] = caller
	}
	return a, err
}

// workspaceReview is workspace-review: its second argument must be a pull
// request's number.
func (e *Endpoint) workspaceReview(ctx context.Context, caller string, a []string) (Answer, error) {
	number, err := strconv.Atoi(a[1])
	if err != nil || number <= 0 {
		return Answer{}, fmt.Errorf("%w: pull-request %q is not a pull request's number", ErrInvalid, a[1])
	}
	return e.ports.Sessions.Review(ctx, caller, a[0], number)
}

// loopSetPace is loop-set-pace: a pacing verb, and only hold takes the rest.
func (e *Endpoint) loopSetPace(ctx context.Context, caller string, a []string) (Answer, error) {
	verb, hold, _ := strings.Cut(a[0], " ")
	change := PacingChange(verb)
	if !slices.Contains([]PacingChange{PacingBoost, PacingUnboost, PacingLift, PacingHold}, change) ||
		(hold != "" && change != PacingHold) {
		return Answer{}, fmt.Errorf("%w: change %q is none of boost, unboost, lift and hold [minutes] [why]", ErrInvalid, a[0])
	}
	return e.ports.Loop.Pacing(ctx, caller, change, strings.TrimSpace(hold))
}

// spoken is speech as the envelope carries it: JSON spells the bytes base64.
func spoken(audio Audio, err error) (Answer, error) {
	if err != nil {
		return Answer{}, err
	}
	data := map[string]any{"audio": audio.Bytes, "format": audio.Format}
	if audio.Script != "" {
		data["script"] = audio.Script
	}
	return Answer{Summary: fmt.Sprintf("%d bytes of %s", len(audio.Bytes), audio.Format), Data: data}, nil
}

func (d Dictated) answer() Answer {
	summary := string(d.Destination) + ": " + d.Detail
	if d.Detail == "" {
		summary = string(d.Destination)
	}
	if d.Text == "" {
		summary = "no speech in that recording"
	}
	data := map[string]any{"destination": d.Destination, "applied": d.Applied, "text": d.Text}
	if d.Note != "" {
		data["note"] = d.Note
	}
	if d.Provenance != nil {
		data["provenance"] = d.Provenance
	}
	return Answer{Summary: summary, Data: data}
}

// Handler renders the routes from the catalogue, every one behind the
// identifier, and beside them the GitHub webhook, the one route outside it
// (GitHubWebhookPath's doc says why).
func (e *Endpoint) Handler() http.Handler {
	identified := e.identified(e.rows())
	if e.ports.GitHub == nil {
		return identified
	}
	outer := http.NewServeMux()
	outer.Handle("POST "+GitHubWebhookPath, e.ports.GitHub)
	outer.Handle("/", identified)
	return outer
}

// rows is the catalogue's routes and the token page, unidentified.
func (e *Endpoint) rows() http.Handler {
	mux := http.NewServeMux()
	routes := e.routes()
	for _, op := range e.catalogue.For(console.SurfaceAPI) {
		op, r := op, routes[op.Name]
		method := http.MethodGet
		if op.Mutating {
			method = http.MethodPost
		}
		handle := func(w http.ResponseWriter, req *http.Request) {
			started := time.Now()
			caller, _ := CallerFrom(req.Context())
			status := http.StatusForbidden
			if e.roster.Entitled(caller, op.Name) {
				status = e.serve(w, req, op, r)
			} else {
				writeJSON(w, status, map[string]string{"operation": op.Name, "error": notEntitled(op.Name)})
			}
			e.logger.InfoContext(req.Context(), "api surface",
				"method", req.Method, "operation", op.Name, "caller", caller,
				"status", status, "ms", time.Since(started).Milliseconds())
		}
		pattern := method + " " + Prefix + "/" + op.Verb(console.SurfaceAPI)
		if r.file != nil || r.lookup != nil {
			pattern += "/{name}"
		}
		mux.HandleFunc(pattern, handle)
	}
	e.tokenPage(mux)
	return mux
}

// identified answers a request only once the identifier verified who sent
// it, before any route runs. The refusal names no reason.
func (e *Endpoint) identified(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		caller, err := e.identifier.Identify(r)
		if err == nil && caller == "" {
			err = errors.New("the credential verified and named nobody")
		}
		if err != nil {
			e.logger.WarnContext(r.Context(), "api surface: an unverified request", "err", err)
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "unverified"})
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), callerKey{}, caller)))
	})
}

func (e *Endpoint) serve(w http.ResponseWriter, r *http.Request, op console.Operation, rt route) int {
	ctx := r.Context()
	caller, _ := CallerFrom(ctx)
	var (
		answer Answer
		err    error
	)
	switch {
	case rt.stream:
		return e.stream(w, r)
	case rt.file != nil:
		return e.file(w, r, op.Name, rt.file)
	case rt.read != nil:
		answer, err = rt.read(ctx)
	case rt.lookup != nil:
		answer, err = rt.lookup(ctx, caller, r.PathValue("name"))
	case rt.record != nil && (rt.write == nil || isRecording(r)):
		r.Body = http.MaxBytesReader(w, r.Body, maxRecording)
		var rec Recording
		if rec, err = recording(r); err == nil {
			answer, err = rt.record(ctx, caller, rec)
		}
	case rt.batch != nil && isBatch(w, r, op.ListFor(console.SurfaceAPI)):
		var (
			lines []string
			flags map[string]bool
		)
		if lines, flags, err = batchLines(r, op); err == nil {
			answer, err = rt.batch(ctx, caller, lines, flags)
		}
	default:
		var args []string
		if args, err = arguments(w, r, op); err == nil {
			answer, err = rt.write(ctx, caller, args)
		}
	}
	if err != nil {
		return e.refuse(w, r, op.Name, err)
	}
	status := console.StatusOK
	if answer.Partial {
		status = console.StatusPartial
	}
	envelope, err := console.Result{Operation: op.Name, Status: status, Summary: answer.Summary, Data: answer.Data}.Envelope()
	if err != nil {
		return e.refuse(w, r, op.Name, err)
	}
	return writeJSON(w, http.StatusOK, envelope)
}

// file answers a file's bytes as they are read, never held whole.
func (e *Endpoint) file(w http.ResponseWriter, r *http.Request, operation string,
	open func(context.Context, string) (io.ReadCloser, int64, error),
) int {
	body, size, err := open(r.Context(), r.PathValue("name"))
	if err != nil {
		return e.refuse(w, r, operation, err)
	}
	defer func() { _ = body.Close() }()
	w.Header().Set("Content-Type", "application/octet-stream")
	if size >= 0 {
		w.Header().Set("Content-Length", strconv.FormatInt(size, 10))
	}
	w.WriteHeader(http.StatusOK)
	if _, err := io.Copy(w, body); err != nil {
		e.logger.WarnContext(r.Context(), "api surface: a file was cut short", "operation", operation, "err", err)
	}
	return http.StatusOK
}

// refuse says a refusal in its own words and a failure in none.
func (e *Endpoint) refuse(w http.ResponseWriter, r *http.Request, operation string, err error) int {
	code, words := e.refusal(r, operation, err)
	return writeJSON(w, code, map[string]string{"operation": operation, "error": words})
}

// refusal is an error's status and the words a caller is told.
func (e *Endpoint) refusal(r *http.Request, operation string, err error) (int, string) {
	var tooLarge *http.MaxBytesError
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrInvalid), errors.Is(err, errEmptyRecording):
		code = http.StatusBadRequest
	case errors.As(err, &tooLarge):
		code = http.StatusRequestEntityTooLarge
	case errors.Is(err, ErrRefused):
		code = http.StatusConflict
	case errors.Is(err, ErrNotFound):
		code = http.StatusNotFound
	case errors.Is(err, ErrUnavailable):
		code = http.StatusServiceUnavailable
	}
	words := err.Error()
	if code == http.StatusInternalServerError {
		e.logger.ErrorContext(r.Context(), "api surface: an operation failed", "operation", operation, "err", err)
		words = "the operation failed"
	}
	return code, words
}

// arguments reads a write's JSON body: one non-empty string per word of the
// row's Argument, the row's Flags, and no other field. Each flag is an
// argument after the words, in the row's order, "true" or "false", false
// where the body is silent.
func arguments(w http.ResponseWriter, r *http.Request, op console.Operation) ([]string, error) {
	words := strings.Fields(op.ArgumentFor(console.SurfaceAPI))
	if len(words) == 0 {
		return nil, nil
	}
	var body map[string]json.RawMessage
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxArguments))
	if err := decoder.Decode(&body); err != nil {
		return nil, fmt.Errorf("%w: a JSON object of strings naming %s: %w", ErrInvalid, strings.Join(words, " and "), err)
	}
	args := make([]string, 0, len(words)+1)
	for _, word := range words {
		var value string
		if raw, ok := body[word]; ok {
			if err := json.Unmarshal(raw, &value); err != nil {
				return nil, fmt.Errorf("%w: %s's %q is a string: %w", ErrInvalid, op.Name, word, err)
			}
		}
		if value = strings.TrimSpace(value); value == "" {
			return nil, fmt.Errorf("%w: %s takes %q, and the body has none", ErrInvalid, op.Name, word)
		}
		args = append(args, value)
		delete(body, word)
	}
	for _, flag := range op.FlagsFor(console.SurfaceAPI) {
		set, err := flagOf(body, op.Name, flag)
		if err != nil {
			return nil, err
		}
		args = append(args, strconv.FormatBool(set))
	}
	for extra := range body {
		return nil, fmt.Errorf("%w: %s takes no %q", ErrInvalid, op.Name, extra)
	}
	return args, nil
}

// flagOf takes flag out of body: false where it is absent, refused where it
// is anything but a boolean.
func flagOf(body map[string]json.RawMessage, operation, flag string) (bool, error) {
	raw, ok := body[flag]
	if !ok {
		return false, nil
	}
	delete(body, flag)
	var set bool
	if err := json.Unmarshal(raw, &set); err != nil {
		return false, fmt.Errorf("%w: %s's %q is true or false: %w", ErrInvalid, operation, flag, err)
	}
	return set, nil
}

// isBatch reads the body whole, so either reading of it can follow, and says
// whether it names list.
func isBatch(w http.ResponseWriter, r *http.Request, list string) bool {
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxArguments))
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return false
	}
	var body map[string]json.RawMessage
	_ = json.Unmarshal(raw, &body)
	_, ok := body[list]
	return ok
}

// batchLines reads a batch's body: a list of strings under the row's List, at
// least one of them not blank, the row's Flags by name, and no other field.
func batchLines(r *http.Request, op console.Operation) ([]string, map[string]bool, error) {
	list := op.ListFor(console.SurfaceAPI)
	var body map[string]json.RawMessage
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		return nil, nil, fmt.Errorf("%w: a JSON object naming %s, a list of strings: %w", ErrInvalid, list, err)
	}
	var tasks []string
	if err := json.Unmarshal(body[list], &tasks); err != nil {
		return nil, nil, fmt.Errorf("%w: a JSON object naming %s, a list of strings: %w", ErrInvalid, list, err)
	}
	delete(body, list)
	flags := map[string]bool{}
	for _, flag := range op.FlagsFor(console.SurfaceAPI) {
		set, err := flagOf(body, op.Name, flag)
		if err != nil {
			return nil, nil, err
		}
		flags[flag] = set
	}
	for extra := range body {
		return nil, nil, fmt.Errorf("%w: a batch takes no %q", ErrInvalid, extra)
	}
	if !slices.ContainsFunc(tasks, func(line string) bool { return strings.TrimSpace(line) != "" }) {
		return nil, nil, fmt.Errorf("%w: %s names no %s", ErrInvalid, list, op.ArgumentFor(console.SurfaceAPI))
	}
	return tasks, flags, nil
}

// isRecording says a request's body is a recording rather than arguments.
func isRecording(r *http.Request) bool {
	media, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && (strings.HasPrefix(media, "audio/") || strings.HasPrefix(media, "video/") || media == "application/octet-stream")
}

var errEmptyRecording = errors.New("the request carries no recording")

// recording peeks the body's first byte, so an empty upload is the caller's
// mistake, refused before a port spends a transcription on nothing.
func recording(r *http.Request) (Recording, error) {
	body := bufio.NewReader(r.Body)
	if _, err := body.Peek(1); err != nil {
		if errors.Is(err, io.EOF) {
			return Recording{}, errEmptyRecording
		}
		return Recording{}, err
	}
	return Recording{Body: body, ContentType: r.Header.Get("Content-Type")}, nil
}

func writeJSON(w http.ResponseWriter, status int, body any) int {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
	return status
}

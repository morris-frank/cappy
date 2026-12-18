package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// frameWidth and frameHeight are the size --frame renders at, fixed so a
// frame can be diffed whoever captured it.
const (
	frameWidth  = 100
	frameHeight = 32
)

func newLaunchCmd() *cobra.Command {
	var report, frame bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "workspace-show")
	// The board takes the alternate screen, so a banner above it is what the
	// dev is left looking at when they quit; --report and --frame are piped.
	cmd.Annotations = map[string]string{cli.AnnotationBanner: cli.BannerNone}
	cmd.Long = "At a terminal, run the workspace board, every tab drawn from the worker's\n" +
		"board row and its event stream: cockpit, repos, tasks, sessions,\n" +
		"quota and log. Every key that acts — n, x, p, v, o, u, an answer, a\n" +
		"schedule — is a call to the worker after its y; nothing is read from or\n" +
		"written to this machine's disk but the dev's hotkey binding and, after\n" +
		"W's y, which worker cappy sends to.\n\n" +
		"While it is open it runs the desk\n" +
		"unless `cappy watch` already does.\n\n" +
		"Piped or redirected, or with --report, print one line per repository\n" +
		"instead. A worker that cannot be reached is said, exit 4."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		out := cmd.OutOrStdout()
		if report && frame {
			return cli.InvalidInvocation(cmd, "launch accepts --report or --frame, not both")
		}
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		boards := newBoardReader(w)
		switch {
		case frame:
			return launchFrame(cmd.Context(), out, w, boards)
		case report || !isTerminal(out):
			return launchReport(cmd.Context(), out, boards)
		default:
			return launchBoard(cmd.Context(), out, w, boards)
		}
	}
	cmd.Flags().BoolVar(&report, "report", false, "print one line per repository and exit, instead of the live board")
	cmd.Flags().BoolVar(&frame, "frame", false,
		fmt.Sprintf("print one cockpit frame at %dx%d and exit, for capture and review", frameWidth, frameHeight))
	return cmd
}

func isTerminal(w io.Writer) bool {
	f, ok := w.(*os.File)
	return ok && term.IsTerminal(f.Fd())
}

// reachable is one read of the board before anything is drawn, so a worker
// that is not there is said in words rather than as a screen of failures.
func reachable(ctx context.Context, boards *boardReader) (tui.Snapshot, error) {
	s, err := boards.snapshot(ctx)
	if err != nil {
		return tui.Snapshot{}, err
	}
	if why, failed := s.Failed["Board"]; failed {
		return s, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("the worker could not read the workspace: %s", why))
	}
	return s, nil
}

// seededRemote is the board's readings after reachable, whose read draws the
// first frame: a read through the worker can take a minute, and the first
// frame waits on one.
func seededRemote(ctx context.Context, boards *boardReader) (*tui.Remote, tui.Snapshot, error) {
	s, err := reachable(ctx, boards)
	if err != nil {
		return nil, s, err
	}
	remote := tui.NewRemote(boards.snapshot, 0)
	remote.Seed(s)
	return remote, s, nil
}

// launchBoard runs the live board until the dev quits. w's worktree path, a
// badge's line and every session or directory the board opens are the
// worker's, which are this machine's only when the worker is local.
func launchBoard(ctx context.Context, stdout io.Writer, w *worker, boards *boardReader) error {
	log := &eventLog{}
	var opts []tui.Option
	if desk, err := hostDesk(ctx, w, boards, log); err != nil {
		boardCaution(ctx, os.Stderr, "the board cannot run the desk", err)
	} else {
		defer desk.Stop()
		opts = append(opts, tui.WithWatch(desk))
	}
	if store, err := newHotkeyStore(); err != nil {
		boardCaution(ctx, os.Stderr, "the board cannot bind a desk key", err)
	} else {
		opts = append(opts, tui.WithHotkeyBinder(boardHotkeyBinder{store: store}))
	}
	opts = append(opts, tui.WithMark(boardMark(theme.AppearanceFrom(ctx).Variant)), tui.WithVersion(version), tui.WithGlyphs(theme.GlyphsFrom(ctx)),
		tui.WithTheme("cappy", theme.AppearanceFrom(ctx)), tui.WithScopes(configScopes()))
	model, acts := liveBoard(w, boards, log, opts...)

	// The stream is what makes the log live and the board fresh: every event
	// is a line, and every one but a log line a reason to read again.
	streamCtx, stopStream := context.WithCancel(ctx)
	defer stopStream()
	go func() {
		_ = w.follow(streamCtx, 0, func(e event) { log.event(e); acts.overviews.event(e); boards.saw(e) })
	}()

	program := tea.NewProgram(model, tea.WithContext(ctx))
	final, err := program.Run()
	if err != nil {
		if errors.Is(err, ctx.Err()) && ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("launch: run the board: %w", err)
	}
	if m, ok := final.(*tui.Model); ok {
		if path := m.Chosen(); path != "" {
			cli.Writef(stdout, "%s\n", path)
		}
		if line := m.Copied(); line != "" {
			cli.Writef(stdout, "%s\n", line)
		}
		if m.Declined() {
			return cli.NewExitError(cli.ExitUserDeclined, errors.New("launch: the board's last question was declined"))
		}
	}
	return nil
}

// liveBoard is the board before the worker has said anything: it reads
// nothing, so the first frame is drawn at once and every reading arrives as
// the worker answers, unread drawn as unknown and a silent worker in words.
func liveBoard(w *worker, boards *boardReader, log *eventLog, opts ...tui.Option) (*tui.Model, workerActs) {
	remote := tui.NewRemote(boards.snapshot, 0)
	acts := workerActs{w: w, boards: boards, readings: remote, overviews: &overviewWaits{}}
	return tui.New(remote, append(append(cockpitReadings(remote, acts),
		tui.WithWorktreeRemover(acts), tui.WithBranchDeleter(acts),
		tui.WithReviewStarter(acts), tui.WithOverviewStarter(acts),
		tui.WithTaskSaver(acts), tui.WithTaskDrafter(workerDrafter{}), tui.WithTaskBatchSaver(acts),
		tui.WithQuota(remote), tui.WithTranscripts(acts),
		tui.WithWatchLog(log), tui.WithWorkerSwitch(workerSwitch{w: w, boards: boards}),
		tui.WithSessionOpener(boardSessionOpener{focus: focusAction(), w: w})), opts...)...), acts
}

// launchFrame reads the board once and writes the cockpit to stdout.
func launchFrame(ctx context.Context, stdout io.Writer, w *worker, boards *boardReader) error {
	remote, s, err := seededRemote(ctx, boards)
	if err != nil {
		return err
	}
	cli.Writef(theme.NewWriter(stdout), "%s", renderFrame(remote, s.Board, frameWidth, frameHeight,
		cockpitReadings(remote, workerActs{w: w, boards: boards, readings: remote})...))
	return nil
}

// renderFrame draws the cockpit over one board and one read of every port.
func renderFrame(source tui.Source, board domain.Board, width, height int, opts ...tui.Option) string {
	model := tui.New(source, append([]tui.Option{
		tui.WithBoard(board), tui.WithSize(width, height),
		tui.WithMark(boardMark(theme.Dark)), tui.WithVersion(version), tui.WithTheme("cappy", theme.Appearance{}),
	}, opts...)...)
	model.ReadCockpit()
	return model.Render()
}

// cockpitReadings are the ports the cockpit condenses, which the live board
// and --frame wire alike, so the two cannot draw different cockpits.
func cockpitReadings(remote *tui.Remote, acts workerActs) []tui.Option {
	return []tui.Option{
		tui.WithTaskStates(remote), tui.WithTaskSchedules(acts), tui.WithTaskDeleter(acts), tui.WithTaskStarter(acts),
		tui.WithQuestions(acts), tui.WithOpenSummary(remote), tui.WithLaunches(remote), tui.WithPace(remote), tui.WithLoop(remote),
		tui.WithBurn(remote), tui.WithPacingDoor(acts), tui.WithLoopSchedule(acts), tui.WithLoopFiles(remote),
		tui.WithDigest(remote),
	}
}

// launchReport is one line per repository, from the worker's board.
func launchReport(ctx context.Context, stdout io.Writer, boards *boardReader) error {
	s, err := reachable(ctx, boards)
	if err != nil {
		return err
	}
	out := theme.NewPlainWriter(stdout)
	lines := theme.CLI(ctx, "cappy", stdout)
	if len(s.Board.Repos) == 0 {
		cli.Writef(out, "%s\n", lines.Note("cappy", "no repositories found"))
		return nil
	}
	rows := make([][]theme.Cell, 0, len(s.Board.Repos))
	for _, repo := range s.Board.Repos {
		branch := repo.Checkout()
		switch {
		case repo.Err != nil:
			rows = append(rows, []theme.Cell{{Text: repo.Slug()}, {Text: fmt.Sprintf("unreadable: %v", repo.Err)}})
		case branch == nil:
			rows = append(rows, []theme.Cell{{Text: repo.Slug()}, {Text: "-"}, {Text: "unknown"}, {Text: "nothing checked out"}})
		default:
			rows = append(rows, []theme.Cell{{Text: repo.Slug()}, {Text: branch.Name}, {Text: dirtyLabel(branch.Worktree)}, {Text: upstreamLabel(*branch)}})
		}
	}
	for _, record := range lines.Records(rows, true) {
		cli.Writef(out, "%s\n", record)
	}
	return nil
}

// dirtyLabel reads an unmeasured tree as unknown, never as clean.
func dirtyLabel(wt *domain.Worktree) string {
	switch {
	case wt == nil || !wt.DirtyKnown:
		return "unknown"
	case wt.Dirty == 0:
		return "clean"
	default:
		return fmt.Sprintf("dirty %d", wt.Dirty)
	}
}

func upstreamLabel(branch domain.Branch) string {
	switch {
	case branch.Upstream == nil:
		return "no upstream"
	case branch.Upstream.Gone:
		return "upstream gone"
	default:
		return fmt.Sprintf("+%d -%d", branch.Upstream.Ahead, branch.Upstream.Behind)
	}
}

// configScopes are config.toml's scopes, which brand the repos tab; a file
// that will not read brands nothing.
func configScopes() []theme.Scope {
	cfg, _ := config.LoadFromDataDir()
	scopes := make([]theme.Scope, 0, len(cfg.Scopes))
	for _, s := range cfg.Scopes {
		scopes = append(scopes, theme.Scope{Owner: s.Owner, Ink: s.Ink})
	}
	return scopes
}

// boardCaution says on w a port the board could not wire, as cappy's caution.
func boardCaution(ctx context.Context, w io.Writer, what string, err error) {
	text := err.Error()
	if what != "" {
		text = what + ": " + text
	}
	cli.Writef(theme.NewWriter(w), "%s\n", theme.CLI(ctx, "cappy", w).Caution("cappy", text))
}

// workerActs is every key on the board that acts, each a row of the worker's
// API. The board asked its y before any of these runs; the worker applies
// the same rule the board used to apply here, and its refusal is the answer.
type workerActs struct {
	w      *worker
	boards *boardReader
	// readings answers what the board reads, so a seeded first frame is
	// one read whichever port asks.
	readings *tui.Remote
	// overviews is the stream's overview notices, which o waits on.
	overviews *overviewWaits
}

// said is an answer's summary, the board reading again after a write.
func (a workerActs) said(ans answer, err error) (string, error) {
	a.boards.invalidate()
	return ans.Summary, err
}

func (a workerActs) TaskSchedules(ctx context.Context) ([]tui.TaskSchedule, error) {
	return a.readings.TaskSchedules(ctx)
}

// CheckWhen is the one rule the board checks before asking: the form says a
// malformed schedule while it is open, rather than after a round trip.
func (workerActs) CheckWhen(when string) error {
	_, err := agentrundomain.ParseWhen(when)
	return err
}

func (a workerActs) ScheduleTask(ctx context.Context, task, when string) (string, error) {
	return a.said(a.w.write(ctx, "backlog-schedule", task, when))
}

func (a workerActs) UnscheduleTask(ctx context.Context, task string) (string, error) {
	return a.said(a.w.write(ctx, "backlog-unschedule", task))
}

// CheckDelete passes: whether a task may be forgotten is the worker's to
// say, from the run log only it reads, and DeleteTask carries its refusal.
func (workerActs) CheckDelete(context.Context, string) error { return nil }

func (a workerActs) DeleteTask(ctx context.Context, task string) (string, error) {
	return a.said(a.w.write(ctx, "backlog-delete", task))
}

// StartTask is the tasks tab's l: the worker's backlog-start row, the act
// chat's /tasks pick is.
func (a workerActs) StartTask(ctx context.Context, task string) (string, error) {
	return a.said(a.w.write(ctx, "backlog-start", task))
}

func (a workerActs) OpenQuestions(ctx context.Context) ([]tui.OpenQuestion, error) {
	return a.readings.OpenQuestions(ctx)
}

func (a workerActs) AnswerQuestion(ctx context.Context, id, answer string) (string, error) {
	return a.said(a.w.write(ctx, "question-answer", id, answer))
}

func (a workerActs) DismissQuestion(ctx context.Context, id string) (string, error) {
	return a.said(a.w.write(ctx, "question-dismiss", id))
}

func (a workerActs) StartBoost(ctx context.Context) (tui.LoopPacing, error) {
	return a.pacing(ctx, surfaceapi.PacingBoost)
}

func (a workerActs) StopBoost(ctx context.Context) (tui.LoopPacing, error) {
	return a.pacing(ctx, surfaceapi.PacingUnboost)
}

func (a workerActs) LiftHold(ctx context.Context) (tui.LoopPacing, error) {
	return a.pacing(ctx, surfaceapi.PacingLift)
}

// SetHold spells the hold as the pacing row reads it: `hold <minutes> <why>`.
func (a workerActs) SetHold(ctx context.Context, held time.Duration, why string) (tui.LoopPacing, error) {
	minutes := int((held + time.Minute - 1) / time.Minute)
	return a.pacing(ctx, surfaceapi.PacingChange(strings.TrimSpace(fmt.Sprintf("%s %d %s", surfaceapi.PacingHold, minutes, why))))
}

// pacing changes the loop's pacing and answers it as the board then reads it.
func (a workerActs) pacing(ctx context.Context, change surfaceapi.PacingChange) (tui.LoopPacing, error) {
	if _, err := a.said(a.w.write(ctx, "loop-set-pace", string(change))); err != nil {
		return tui.LoopPacing{}, err
	}
	s, err := a.boards.snapshot(ctx)
	return s.LoopPacing, err
}

func (a workerActs) ScheduleState(ctx context.Context) (tui.ScheduleState, error) {
	return a.readings.ScheduleState(ctx)
}

func (a workerActs) SaveTask(ctx context.Context, _, prompt string) (string, error) {
	return a.said(a.w.write(ctx, "backlog-add", prompt))
}

// SaveTasks is the scratch pad: the worker drafts the lines together as it
// saves them, and answers what became of each.
func (a workerActs) SaveTasks(ctx context.Context, lines []string) ([]tui.TaskLine, error) {
	ans, err := a.w.writeJSON(ctx, "backlog-add", map[string][]string{"tasks": lines})
	a.boards.invalidate()
	if err != nil {
		return nil, err
	}
	var data struct {
		Lines []surfaceapi.BatchLine `json:"lines"`
	}
	if err := json.Unmarshal(ans.Data, &data); err != nil {
		return nil, fmt.Errorf("cappy: the worker's answer to the scratch pad is not one: %w", err)
	}
	saved := make([]tui.TaskLine, len(data.Lines))
	for i, l := range data.Lines {
		saved[i] = tui.TaskLine{Line: l.Line, Title: l.Title, Note: l.Note, Err: l.Error}
	}
	return saved, nil
}

// slugOf is the repository the worker knows by its slug, for a path the
// board's own snapshot named.
func (a workerActs) slugOf(ctx context.Context, repoPath string) (string, error) {
	s, err := a.boards.snapshot(ctx)
	if err != nil {
		return "", err
	}
	for _, repo := range s.Board.Repos {
		if repo.Path == repoPath {
			return repo.Slug(), nil
		}
	}
	return "", fmt.Errorf("no repository on the worker's board is at %s", repoPath)
}

func (a workerActs) Remove(ctx context.Context, repoPath, worktreePath string) error {
	slug, err := a.slugOf(ctx, repoPath)
	if err != nil {
		return err
	}
	s, err := a.boards.snapshot(ctx)
	if err != nil {
		return err
	}
	for _, repo := range s.Board.Repos {
		for _, branch := range repo.Branches {
			if repo.Path == repoPath && branch.Worktree != nil && branch.Worktree.Path == worktreePath {
				_, err := a.said(a.w.write(ctx, "workspace-remove-worktree", slug, branch.Name))
				return err
			}
		}
	}
	return fmt.Errorf("no branch on the worker's board is checked out at %s", worktreePath)
}

func (a workerActs) DeleteBranch(ctx context.Context, repoPath, branch string) error {
	slug, err := a.slugOf(ctx, repoPath)
	if err != nil {
		return err
	}
	_, err = a.said(a.w.write(ctx, "workspace-delete-branch", slug, branch))
	return err
}

// Review starts the worker's reviewer and returns: the session is the
// worker's, named on the event stream.
func (a workerActs) Review(repoPath string, pr domain.PullRequest) error {
	ctx := context.Background()
	slug, err := a.slugOf(ctx, repoPath)
	if err != nil {
		return err
	}
	_, err = a.w.write(ctx, "workspace-review", slug, strconv.Itoa(pr.Number))
	return err
}

// errNoRecordedSession is a launch whose run recorded no session: the worker
// reads a transcript by its id, and infers none from a directory and window.
var errNoRecordedSession = errors.New("this run recorded no session, and the worker reads a transcript only by its id")

func (a workerActs) Transcript(ctx context.Context, launch tui.Launch) (tui.Transcript, error) {
	if launch.Session.SessionID == "" {
		return tui.Transcript{}, errNoRecordedSession
	}
	return a.transcript(ctx, launch.Session.SessionID)
}

// Session is a board session's transcript; its directory is the worker's,
// and the id alone names the file there.
func (a workerActs) Session(ctx context.Context, _, id string) (tui.Transcript, error) {
	return a.transcript(ctx, id)
}

func (a workerActs) transcript(ctx context.Context, session string) (tui.Transcript, error) {
	ans, err := a.w.readNamed(ctx, "session-show", session)
	if err != nil {
		return tui.Transcript{}, err
	}
	var t tui.Transcript
	if err := json.Unmarshal(ans.Data, &t); err != nil {
		return tui.Transcript{}, fmt.Errorf("cappy: the worker's transcript is not one: %w", err)
	}
	return t, nil
}

// workerDrafter drafts nothing: the worker drafts a title and a prompt from
// the words as it saves them, so the form shows the words as typed.
type workerDrafter struct{}

func (workerDrafter) DraftTask(_ context.Context, words string) tui.TaskDraft {
	return tui.TaskDraft{Title: words, Prompt: words, Note: "the worker drafts it as it saves"}
}

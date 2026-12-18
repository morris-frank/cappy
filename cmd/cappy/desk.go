package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/oldnames"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	"github.com/morris-frank/cappy/internal/surface/menubar/adapter/appkit"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// newWatchCmd runs the desk until it is signalled: the hotkeys and
// desktop notifications, each reading the
// worker's API and its event stream. One desk per machine: a `cappy launch`
// running the desk holds its lock, and this waits for it.
func newWatchCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "desk")
	cmd.Long = "Run the desk: the hotkeys and desktop notifications. A notice on the\n" +
		"worker's event stream is a desktop notification. With CAPPY_VAULT_URL set,\n" +
		"$CAPPY_VAULT_DIR/team is kept as a\n" +
		"checkout of the team vault: committed and pushed once edits settle (3s, or\n" +
		"$CAPPY_VAULT_QUIET such as 5m), pulled\n" +
		"every minute, and a note changed here and there at once kept twice, theirs at\n" +
		"its path and yours beside it; the files its _root/MANIFEST lists are copied into\n" +
		"$CAPPY_VAULT_DIR after each pull. Every [fetch] poll_seconds, 15 minutes at least, the meetings you\n" +
		"may read arrive in the vault as `cappy capture render` renders them, and every hour this machine's ended\n" +
		"agent sessions go to the corpus as `cappy session push` sends them. A minute after start and once a day it upgrades\n" +
		"itself as `cappy upgrade` does, a failure said in the menu bar. Nothing here holds a credential, and a worker that is\n" +
		"not answering is logged and retried, never answered from disk.\n\n" +
		"It defaults to the daemon profile unless CAPPY_PROFILE says otherwise."
	cmd.Annotations = map[string]string{cli.ProfileAnnotation: runtime.Daemon.String()}
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		// The desk moves a layout from before the rename here, and not on every
		// command: a one-off command (or a test) would move it from under a
		// desk still running the release before.
		if home, err := os.UserHomeDir(); err == nil {
			if err := oldnames.MoveDesk(home); err != nil {
				return err
			}
		}
		// Off a Mac there is no launchd label to move.
		if s, err := localDesk(); err == nil {
			if moved, err := adopt(cmd.Context(), os.Getenv, s); moved || err != nil {
				return err
			}
		}
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		lock, err := waitDeskLock(cmd.Context())
		if err != nil {
			return err
		}
		defer lock.Release()
		defer armDeskHandover(cmd.Context())()
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		vault, boards := &vaultSaid{}, newBoardReader(w)
		shortcuts := newDeskShortcuts()
		ctx, quit := context.WithCancel(cmd.Context())
		defer quit()
		menu, refresh, err := deskMenuBar(ctx, w, exe, boards, vault, shortcuts, quit)
		if err != nil {
			return err
		}
		return watchDesk(ctx, exe, appkit.Run, menu, shortcuts.entries, func(ctx context.Context) error {
			refresh(ctx)
			return serveDesk(ctx, w, boards, vault, shortcuts.entries)
		})
	}
	return cmd
}

// deskMenuBar composes the menu bar's sections, each wrapping the menu built
// so far, innermost first, and Quit last; refresh starts what keeps them
// current, each in its own goroutine.
func deskMenuBar(ctx context.Context, w *worker, exe string, boards *boardReader, vault *vaultSaid, shortcuts *deskShortcuts, quit context.CancelFunc) (menu func() menubar.Desk, refresh func(context.Context), err error) {
	opens := newDeskOpens(exe)
	settings, err := newDeskSettings(opens)
	if err != nil {
		return nil, nil, err
	}
	upgrades := &upgradeSaid{}
	if version != "dev" {
		upgrades.upgrade = func(ctx context.Context) error { return upgradeDesk(ctx, w, io.Discard) }
	}
	claude, questions, corpus := newDeskClaude(boards), newDeskQuestions(w, boards), newDeskCorpus(os.Getenv, opens.browse)
	tasks := newDeskTasks(w, boards)
	loop := &deskLoop{boards: boards, w: w, opener: boardSessionOpener{focus: focusAction(), w: w}}
	menu = deskMenu(w, vault, newVaultCopies(os.Getenv), theme.GlyphsFrom(ctx))
	for _, section := range []func(func() menubar.Desk) func() menubar.Desk{
		newDeskExplain(ctx, w).with, newDeskTyped(w, shortcuts.keys).with, deskResearch{w: w, notices: desktopNotices(ctx)}.with, opens.with, settings.with,
		newDeskContent(opens).with, upgrades.with, claude.with, loop.with, tasks.with, questions.with, corpus.with,
	} {
		menu = section(menu)
	}
	sections := menu
	menu = func() menubar.Desk {
		d := sections()
		d.Quit = deskQuit(os.Getenv, "gui/"+strconv.Itoa(os.Getuid()), launchctl, quit)
		return d
	}
	refresh = func(ctx context.Context) {
		go serveUpgrades(ctx, w, upgrades)
		go serveEvery(ctx, claudeEvery, claude.refresh, loop.refresh, tasks.refresh)
		go questions.serve(ctx)
		go serveEvery(ctx, corpusEvery, corpus.refresh)
	}
	return menu, refresh, nil
}

// serveDesk runs every desk surface until ctx ends. A surface this desk does
// not have — no hotkeys, no notification centre — is one log line, and the
// rest still run.
//
// entries is its Capture entries' keys, nil where there is no menu bar.
func serveDesk(ctx context.Context, w *worker, boards *boardReader, vault *vaultSaid, entries chan<- menubar.Key) error {
	notices := agentrun.Notifiers{desktopNotices(ctx)}
	var running sync.WaitGroup
	running.Go(func() {
		err := w.follow(ctx, 0, func(e event) {
			boards.saw(e)
			if n, ok := noticeOf(e); ok {
				_ = notices.Notify(ctx, n)
			}
			if text, ok := notifyOf(e); ok {
				_ = notices.Notify(ctx, agentrun.WaveNotice(text))
			}
		})
		if err != nil && !errors.Is(err, context.Canceled) {
			slog.ErrorContext(ctx, "desk: the worker's event stream ended", "err", err)
		}
	})
	running.Go(func() { serveHotkey(ctx, entries) })
	running.Go(func() { serveVault(ctx, os.Getenv, vault) })
	running.Go(func() { serveMeetings(ctx, os.Getenv) })
	running.Go(func() { serveSessionPush(ctx, os.Getenv) })
	running.Go(func() { serveQuotaPush(ctx, w, os.Getenv) })
	running.Wait()
	return nil
}

// noticeOf is a notice event as the Notice it was published from: what a
// toast says and the session it is about, never the worker's environment.
func noticeOf(e event) (agentrun.Notice, bool) {
	d, ok := eventOf[struct {
		Status, Title, Scope, Body, Session, Question string
	}](e, surfaceapi.EventNotice)
	if !ok {
		return agentrun.Notice{}, false
	}
	return agentrun.Notice{
		Status: agentrun.NoticeStatus(d.Status), Title: d.Title, Scope: d.Scope, Body: d.Body,
		Resume: agentrun.Resume{Session: d.Session}, Question: agentrun.Question{Text: d.Question},
	}, true
}

// notifyOf is a changed NOTIFY, the wave's own words.
func notifyOf(e event) (string, bool) {
	d, ok := eventOf[struct{ Text string }](e, surfaceapi.EventNotify)
	if !ok || strings.TrimSpace(d.Text) == "" {
		return "", false
	}
	return d.Text, true
}

// eventOf is an event of kind's data, decoded; any other kind, or data that
// does not decode, is not one.
func eventOf[T any](e event, kind string) (T, bool) {
	var d T
	if e.Kind != kind || json.Unmarshal(e.Data, &d) != nil {
		return d, false
	}
	return d, true
}

// eventLog is the log tab: the worker's log records as its stream carries
// them, and this desk's own where launch runs it, one JSON line each as the
// tab parses a log file's. It keeps the last logKeep lines; an offset is a
// line count, and one from before what is kept resets the tab.
type eventLog struct {
	mu    sync.Mutex
	lines []string
	first int64
}

const logKeep = 5000

func (l *eventLog) Tail(_ context.Context, offset int64) (tui.LogChunk, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	next := l.first + int64(len(l.lines))
	if offset < l.first || offset > next {
		return tui.LogChunk{Lines: append([]string(nil), l.lines...), Next: next, Reset: true}, nil
	}
	return tui.LogChunk{Lines: append([]string(nil), l.lines[offset-l.first:]...), Next: next}, nil
}

func (l *eventLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	if over := len(l.lines) - logKeep; over > 0 {
		l.lines = append([]string(nil), l.lines[over:]...)
		l.first += int64(over)
	}
}

// event keeps a log event as the line slog's JSON handler would have written.
func (l *eventLog) event(e event) {
	d, ok := eventOf[struct {
		Time    time.Time         `json:"time"`
		Level   string            `json:"level"`
		Message string            `json:"message"`
		Attrs   map[string]string `json:"attrs"`
	}](e, surfaceapi.EventLog)
	if !ok {
		return
	}
	record := map[string]any{"time": d.Time, "level": d.Level, "msg": d.Message}
	for k, v := range d.Attrs {
		record[k] = v
	}
	if line, err := json.Marshal(record); err == nil {
		l.add(string(line))
	}
}

// Write is the desk's own slog output, while launch runs it.
func (l *eventLog) Write(p []byte) (int, error) {
	for _, line := range strings.Split(strings.TrimRight(string(p), "\n"), "\n") {
		if line != "" {
			l.add(line)
		}
	}
	return len(p), nil
}

// deskWatch is the desk a launch runs beside the board, or the one `cappy
// watch` runs elsewhere. Chat's poll is the worker's, so there is no poller
// here to stop.
type deskWatch struct {
	hosting bool
	vault   *vaultCopies

	mu  sync.Mutex
	err error

	cancel  context.CancelFunc
	done    chan struct{}
	restore func()
}

// hostDesk runs the desk beside the board unless a `cappy watch` holds the
// lock, its log in the log tab rather than on the screen the board draws.
func hostDesk(ctx context.Context, w *worker, boards *boardReader, log *eventLog) (*deskWatch, error) {
	d := &deskWatch{vault: newVaultCopies(os.Getenv)}
	lock, err := tryDeskLock()
	if errors.Is(err, errDeskHeld) {
		return d, nil
	}
	if err != nil {
		return nil, err
	}
	previous := slog.Default()
	slog.SetDefault(runtime.NewLogger(log, runtime.Daemon))
	d.restore = func() { slog.SetDefault(previous) }
	d.hosting = true
	ctx, d.cancel = context.WithCancel(ctx)
	d.done = make(chan struct{})
	go func() {
		defer close(d.done)
		defer lock.Release()
		err := serveDesk(ctx, w, boards, nil, nil)
		if ctx.Err() != nil {
			return
		}
		if err == nil {
			err = errors.New("the desk stopped")
		}
		d.mu.Lock()
		d.err = err
		d.mu.Unlock()
	}()
	return d, nil
}

func (d *deskWatch) Stop() {
	if !d.hosting {
		return
	}
	d.cancel()
	<-d.done
	d.restore()
}

func (d *deskWatch) WatchState() tui.WatchState {
	d.mu.Lock()
	state := tui.WatchState{Err: d.err}
	d.mu.Unlock()
	state.VaultCopies = d.vault.list(time.Now())
	return state
}

func (*deskWatch) StopPoller(int) error {
	return errors.New("chat's poll is the worker's, and cappy stops nothing there")
}

// The desk lock: one desk drives the keys.
// It is a lock and not state — the file holds the holder's pid for the log.
const deskLockFile = "desk.lock"

var errDeskHeld = errors.New("another desk holds the lock")

type deskLock struct{ f *os.File }

func tryDeskLock() (*deskLock, error) {
	path, err := datadir.Path(deskLockFile)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600) //nolint:gosec // a name under the data root
	if err != nil {
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil { //nolint:gosec // a descriptor fits an int
		_ = f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errDeskHeld
		}
		return nil, err
	}
	_ = f.Truncate(0)
	_, _ = f.WriteAt([]byte(strconv.Itoa(os.Getpid())+"\n"), 0)
	return &deskLock{f: f}, nil
}

func (l *deskLock) Release() {
	if l != nil {
		_ = l.f.Close()
	}
}

var deskLockPoll = 2 * time.Second

func waitDeskLock(ctx context.Context) (*deskLock, error) {
	said := false
	for {
		lock, err := tryDeskLock()
		switch {
		case err == nil:
			return lock, nil
		case !errors.Is(err, errDeskHeld):
			return nil, fmt.Errorf("desk: take the lock: %w", err)
		}
		if !said {
			slog.InfoContext(ctx, "desk: another desk holds the lock; waiting for it")
			said = true
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(deskLockPoll):
		}
	}
}

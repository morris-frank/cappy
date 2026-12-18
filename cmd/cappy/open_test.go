package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os/exec"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// recordingFocus stands in for the focus port where the desktop is not the
// question: it records the session it was handed, and answers with err.
type recordingFocus struct {
	got []launchpadapp.Session
	err error
}

func (f *recordingFocus) Focus(_ context.Context, s launchpadapp.Session) error {
	f.got = append(f.got, s)
	return f.err
}

func boardReading(sessions ...workspacedomain.AgentSession) func(context.Context) ([]workspacedomain.AgentSession, error) {
	return func(context.Context) ([]workspacedomain.AgentSession, error) { return sessions, nil }
}

var endedClaude = workspacedomain.AgentSession{
	Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "abc"}, Path: "/w/repo", Dir: "/w/repo/sub",
	Live: workspacedomain.LivenessDead,
}

// `cappy-worker open` resolves the session from the board's reading and hands it
// to the focus port as a pad would: its own directory, its harness, and
// whether it was measured ended.
func TestOpenHandsTheBoardsSessionToTheFocusPort(t *testing.T) {
	port := &recordingFocus{}
	other := workspacedomain.AgentSession{Identity: agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "t1"}, Path: "/w/b"}
	if err := openSession(t.Context(), boardReading(other, endedClaude), port, "abc"); err != nil {
		t.Fatal(err)
	}
	want := launchpadapp.Session{Tool: "claude", ID: "abc", Dir: "/w/repo/sub", Ended: true}
	if len(port.got) != 1 || port.got[0] != want {
		t.Errorf("the port was handed %+v, want %+v", port.got, want)
	}
}

// The harness's strategy is config.toml's [focus]: a Claude session configured
// for the desktop application is handed to it by its id.
func TestOpenUsesTheHarnesssConfiguredStrategy(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the desktop strategies are macOS's")
	}
	var ran []string
	routes := focusRoutes(config.Focus{Claude: focus.ClaudeDesktop}, func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil, nil
	})
	if err := openSession(t.Context(), boardReading(endedClaude), routes, "abc"); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 1 || ran[0] != "open claude://resume?session=abc" {
		t.Errorf("open ran %q, want the Claude application's resume link", ran)
	}
}

// A session the strategy cannot reach is said, as a dependency this desktop
// lacks; one the board does not hold is said by its id; and a reading that
// failed is not reported as a session that is not there.
func TestOpenSaysWhatItCouldNotDo(t *testing.T) {
	unreachable := &recordingFocus{err: fmt.Errorf("%w: no iTerm2 pane is in /w/repo/sub", focus.ErrUnreachable)}
	err := openSession(t.Context(), boardReading(endedClaude), unreachable, "abc")
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), "no iTerm2 pane") {
		t.Errorf("an unreachable session = %v, want exit 4 naming why", err)
	}

	port := &recordingFocus{}
	err = openSession(t.Context(), boardReading(endedClaude), port, "missing")
	if err == nil || !strings.Contains(err.Error(), "missing") || len(port.got) != 0 {
		t.Errorf("an unknown id = %v with %d opens, want an error naming it and none", err, len(port.got))
	}

	failed := func(context.Context) ([]workspacedomain.AgentSession, error) {
		return nil, errors.New("read ~/.claude/sessions: permission denied")
	}
	if err := openSession(t.Context(), failed, port, "abc"); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("a failed reading = %v, want its reason", err)
	}
}

// The launch's badge and key reach the same port through the same conversion.
func TestTheBoardsOpenerIsTheFocusPort(t *testing.T) {
	port := &recordingFocus{}
	if err := (boardSessionOpener{focus: port}).OpenSession(t.Context(), endedClaude); err != nil {
		t.Fatal(err)
	}
	if len(port.got) != 1 || port.got[0] != focusTarget(endedClaude) {
		t.Errorf("the board's opener handed %+v, want the pad's conversion", port.got)
	}
}

// Every opener — cappy session focus, e, enter and the overview's session — reaches the
// desktop through one port, with [focus]'s one open, and none searches for or
// types into the terminal it was asked from.
func TestEveryOpenerUsesTheConfiguredOpen(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the desktop strategies are macOS's")
	}
	var ran [][]string
	routes := focusRoutes(config.Focus{Open: focus.OpenPane}, func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, append([]string{name}, args...))
		return []byte("opened"), nil
	})
	opener := boardSessionOpener{focus: routes}
	if err := openSession(t.Context(), boardReading(endedClaude), routes, "abc"); err != nil {
		t.Fatal(err)
	}
	if err := opener.OpenSession(t.Context(), endedClaude); err != nil {
		t.Fatal(err)
	}
	if err := opener.OpenDir(t.Context(), "/w/repo"); err != nil {
		t.Fatal(err)
	}
	if len(ran) != 3 {
		t.Fatalf("ran %d commands, want 3", len(ran))
	}
	for _, r := range ran {
		if r[0] != "osascript" || r[4] != "" || r[6] != focus.OpenPane {
			t.Errorf("ran %q, want osascript searching for nothing and opening a pane", r)
		}
	}
}

// A template reaches a session, and has no spelling for a directory: enter
// under one says so rather than running it with holes in it.
func TestEnterUnderAFocusTemplateIsUnreachable(t *testing.T) {
	err := boardSessionOpener{focus: focusCommand{template: "echo %i"}}.OpenDir(t.Context(), "/w")
	if !errors.Is(err, focus.ErrUnreachable) {
		t.Errorf("got %v, want ErrUnreachable", err)
	}
}

// The overview's session opens once the worker says its first turn ended, by
// what the worker named it with; another session's ending is not it, and a
// failed turn is said.
func TestTheOverviewsSessionIsTheOneTheWorkerStartedOnceItEnds(t *testing.T) {
	notice := func(status, session string) event {
		data := fmt.Sprintf(`{"status":%q,"title":"overview","session":%q,"dir":"/w","tool":"claude","config_dir":"/p/max"}`, status, session)
		return event{Kind: "notice", Data: []byte(data)}
	}
	waits := &overviewWaits{}
	notices, stop := waits.listen()
	for _, e := range []event{
		{Kind: "log", Data: []byte(`{}`)},
		notice("running", "s1"), notice("concluded", "s0"), notice("concluded", "s1"),
	} {
		waits.event(e)
	}
	stop()
	got, err := overviewSession(notices)
	want := workspacedomain.AgentSession{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "s1"}, Path: "/w", Dir: "/w", ConfigDir: "/p/max", Live: workspacedomain.LivenessDead}
	if err != nil || got == nil || *got != want {
		t.Errorf("got %+v, %v; want %+v", got, err, want)
	}

	waits = &overviewWaits{}
	notices, stop = waits.listen()
	waits.event(notice("running", "s2"))
	waits.event(notice("failed", "s2"))
	stop()
	if got, err := overviewSession(notices); err == nil || got != nil {
		t.Errorf("a failed turn = %+v, %v; want an error", got, err)
	}
}

// lineFocus is the desktop's pane as a remote open sees it: the line it was
// handed to type.
type lineFocus struct {
	recordingFocus
	lines []string
}

func (f *lineFocus) OpenLine(_ context.Context, line string) error {
	f.lines = append(f.lines, line)
	return f.err
}

func found(string) (string, error) { return "/usr/bin/tool", nil }

// A session on a worker behind IAP opens in a new pane over gcloud's IAP
// tunnel, in the directory the worker named, running the command it named:
// cappy makes no path, and records nothing.
func TestARemoteSessionOpensInAPaneOverTheIAPTunnel(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("session-locate/abc", map[string]string{
		"host": "mario-worker", "zone": "europe-west3-a", "project": "example-project",
		"dir": "/w/repo", "command": "claude --resume 'abc'",
	})
	pane := &lineFocus{}
	if err := openRemote(t.Context(), f.worker, pane, "abc", found); err != nil {
		t.Fatal(err)
	}
	want := `gcloud compute ssh 'mario-worker' --project 'example-project' --zone 'europe-west3-a' --tunnel-through-iap -- -t ` +
		`'cd '\''/w/repo'\'' && claude --resume '\''abc'\'''`
	if len(pane.lines) != 1 || !strings.HasPrefix(pane.lines[0], want+"; [ $? -ne 255 ] || echo ") {
		t.Errorf("the pane typed %q, want %q and the unreachable host said", pane.lines, want)
	}
	if len(pane.got) != 0 {
		t.Errorf("a remote session reached the local focus port: %+v", pane.got)
	}
}

// A session the worker no longer knows is said in the worker's words, and a
// desk with no gcloud is exit 4 in words; neither opens a pane.
func TestARemoteOpenSaysWhyItCannot(t *testing.T) {
	f := newFakeWorker(t)
	f.refuse("session-locate/gone", http.StatusNotFound, `the worker knows no session "gone"`)
	pane := &lineFocus{}
	if err := openRemote(t.Context(), f.worker, pane, "gone", found); err == nil || !strings.Contains(err.Error(), "knows no session") {
		t.Errorf("an unknown session = %v, want the worker's words", err)
	}

	f.answer("session-locate/abc", map[string]string{
		"host": "h", "zone": "z", "project": "p", "dir": "/d", "command": "codex resume 'abc'",
	})
	missing := func(string) (string, error) { return "", exec.ErrNotFound }
	err := openRemote(t.Context(), f.worker, pane, "abc", missing)
	if cli.ExitCode(t.Context(), err) != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), "gcloud") {
		t.Errorf("no gcloud = %v (exit %d), want exit 4 naming it", err, cli.ExitCode(t.Context(), err))
	}
	if len(pane.lines) != 0 {
		t.Errorf("a refused open typed %q", pane.lines)
	}
}

// A worker not behind IAP is reached by plain ssh.
func TestARemoteWorkerNotBehindIAPIsPlainSSH(t *testing.T) {
	base, _ := url.Parse("http://box.lan:17082")
	line, err := sshLine(workerTarget{name: "box", base: base}, located{Host: "box", Dir: "/d", Command: "codex resume 't'"}, found)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(line, `ssh -t 'box' 'cd '\''/d'\'' && codex resume '\''t'\'''`) {
		t.Errorf("line = %q", line)
	}
}

package focus_test

import (
	"context"
	"errors"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
	"github.com/morris-frank/cappy/internal/launchpad/app"
)

type call struct {
	name string
	args []string
}

func recorder(out string, err error) (*[]call, focus.Runner) {
	var calls []call
	return &calls, func(_ context.Context, name string, args ...string) ([]byte, error) {
		calls = append(calls, call{name: name, args: args})
		return []byte(out), err
	}
}

// The two tools are reached two different ways, and picking the wrong one is
// silent: opening a deep link for a terminal session succeeds and lands you
// nowhere.
func TestEachToolIsReachedItsOwnWay(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("ok", nil)
	d := focus.New(run, nil, "")

	if err := d.Focus(context.Background(), app.Session{Tool: "codex", ID: "01a0-thread", Dir: "/w/repo"}); err != nil {
		t.Fatalf("codex: %v", err)
	}
	if err := d.Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true}); err != nil {
		t.Fatalf("claude: %v", err)
	}

	if len(*calls) != 2 {
		t.Fatalf("ran %d commands, want 2", len(*calls))
	}
	codex, claude := (*calls)[0], (*calls)[1]

	if codex.name != "open" || len(codex.args) != 1 || codex.args[0] != "codex://threads/01a0-thread" {
		t.Errorf("codex ran %s %v, want the thread deep link", codex.name, codex.args)
	}
	if claude.name != "osascript" {
		t.Errorf("claude ran %s, want osascript", claude.name)
	}
	// The directory, the tool, the resume line and where it opens are passed
	// as arguments, never interpolated into the script: a path is not
	// something to splice into source. An ended session is searched for by no
	// tool, because nothing is running it.
	if got := claude.args[2:]; len(got) != 4 || got[0] != "/w/repo" || got[1] != "" || got[2] != "cd '/w/repo' && claude -r 'abc'" || got[3] != focus.OpenWindow {
		t.Errorf("osascript got trailing args %q, want the directory, no tool, the resume line and a window", got)
	}
	if strings.Contains(claude.args[1], "/w/repo") {
		t.Error("the session directory was interpolated into the AppleScript source")
	}
}

// "miss" is the script saying it searched and found nothing it could open,
// which is a different thing from the script failing — and the difference is
// what tells you whether to go and look for the pane or fix the automation.
// With no id there is nothing to resume, so nothing is opened.
func TestAPaneThatIsNotThereIsReportedAsUnreachable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	_, run := recorder("miss", nil)
	err := focus.New(run, nil, "").Focus(context.Background(), app.Session{Tool: "claude", Dir: "/w/gone"})
	if !errors.Is(err, focus.ErrUnreachable) {
		t.Fatalf("got %v, want ErrUnreachable", err)
	}
	if !strings.Contains(err.Error(), "/w/gone") {
		t.Errorf("the error does not name the directory searched: %v", err)
	}
}

// A tool with no strategy is unreachable rather than quietly successful. The
// board turns this into a note, so the press still answers.
func TestAnUnknownToolIsUnreachableRatherThanSilent(t *testing.T) {
	calls, run := recorder("ok", nil)
	err := focus.New(run, nil, "").Focus(context.Background(), app.Session{Tool: "aider", Dir: "/w/repo"})
	if !errors.Is(err, focus.ErrUnreachable) {
		t.Fatalf("got %v, want ErrUnreachable", err)
	}
	if len(*calls) != 0 {
		t.Errorf("an unknown tool ran %v", *calls)
	}
}

// A Codex session with no thread id cannot be addressed, and saying so beats
// opening the application at whatever it was last showing.
func TestACodexSessionWithNoThreadIdIsRefused(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("ok", nil)
	err := focus.New(run, nil, "").Focus(context.Background(), app.Session{Tool: "codex", Dir: "/w/repo"})
	if !errors.Is(err, focus.ErrUnreachable) {
		t.Fatalf("got %v, want ErrUnreachable", err)
	}
	if len(*calls) != 0 {
		t.Errorf("a session with no id still opened something: %v", *calls)
	}
}

// A session nobody has a pane open for is opened resuming it: "opened" is the
// script having done that, and it is a success.
func TestAMissedPaneIsOpenedResumingTheSession(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("opened", nil)
	err := focus.New(run, map[string]string{"codex": focus.ITerm2}, "").
		Focus(context.Background(), app.Session{Tool: "codex", ID: "01a0", Dir: "/w/it's", Ended: true})
	if err != nil {
		t.Fatalf("got %v, want a resumed session", err)
	}
	if got := (*calls)[0].args[4]; got != `cd '/w/it'\''s' && codex resume '01a0'` {
		t.Errorf("resume line %q, want the directory quoted for a shell", got)
	}
}

// A failed automation — a refused Apple Event, say — is the runner's error and
// never ErrUnreachable, because it is fixed in System Settings and not by
// opening a pane.
func TestAFailedAutomationIsNotUnreachable(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	refused := errors.New("osascript: Not authorized to send Apple events to iTerm2. (-1743)")
	_, run := recorder("", refused)
	err := focus.New(run, nil, "").Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo"})
	if !errors.Is(err, refused) || errors.Is(err, focus.ErrUnreachable) {
		t.Fatalf("got %v, want the automation's own error", err)
	}
}

// Terminal.app is the second terminal: it publishes no pane's directory, so it
// opens a window resuming the session, the line an argument like iTerm2's.
func TestTerminalOpensAWindowResumingTheSession(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("", nil)
	err := focus.New(run, map[string]string{"claude": focus.Terminal}, "").
		Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true})
	if err != nil {
		t.Fatalf("terminal: %v", err)
	}
	c := (*calls)[0]
	if c.name != "osascript" || !strings.Contains(c.args[1], `"Terminal"`) || c.args[len(c.args)-1] != "cd '/w/repo' && claude -r 'abc'" {
		t.Errorf("ran %s %q, want Terminal.app handed the resume line", c.name, c.args)
	}
}

// The desktop application holds Codex threads and nothing else, so a Claude
// session sent there is unreachable rather than a deep link to nowhere.
func TestTheCodexDesktopCannotOpenAClaudeSession(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("ok", nil)
	err := focus.New(run, map[string]string{"claude": focus.CodexDesktop}, "").
		Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo"})
	if !errors.Is(err, focus.ErrUnreachable) || len(*calls) != 0 {
		t.Fatalf("got %v after %v, want ErrUnreachable and nothing run", err, *calls)
	}
}

// A Claude session handed to the desktop application is imported by its CLI id
// through claude://resume; claude://code/continue would refuse that id.
func TestTheClaudeDesktopImportsTheCLISession(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("", nil)
	d := focus.New(run, map[string]string{"claude": focus.ClaudeDesktop}, "")
	id := "6e2e25c8-3401-4c08-af04-18d6062837e3"
	if err := d.Focus(context.Background(), app.Session{Tool: "claude", ID: id, Dir: "/w/repo"}); err != nil {
		t.Fatalf("claude: %v", err)
	}
	if len(*calls) != 1 || (*calls)[0].name != "open" || len((*calls)[0].args) != 1 || (*calls)[0].args[0] != "claude://resume?session="+id {
		t.Errorf("ran %v, want open claude://resume?session=%s", *calls, id)
	}

	for _, s := range []app.Session{{Tool: "claude", Dir: "/w/repo"}, {Tool: "codex", ID: id}} {
		calls, run := recorder("", nil)
		err := focus.New(run, map[string]string{"claude": focus.ClaudeDesktop, "codex": focus.ClaudeDesktop}, "").
			Focus(context.Background(), s)
		if !errors.Is(err, focus.ErrUnreachable) || len(*calls) != 0 {
			t.Errorf("%+v: got %v after %v, want ErrUnreachable and nothing run", s, err, *calls)
		}
	}
}

// A session running or unmeasured is never reopened: a hidden hotkey window can
// hold its pane where no scan sees it, and a second agent in one session is a
// second writer. It is searched for and nothing more.
func TestASessionNotMeasuredEndedIsNeverReopened(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("miss", nil)
	d := focus.New(run, nil, "")
	err := d.Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo"})
	if !errors.Is(err, focus.ErrUnreachable) {
		t.Fatalf("got %v, want ErrUnreachable", err)
	}
	if got := (*calls)[0].args[4]; got != "" {
		t.Errorf("a running session was handed resume line %q", got)
	}

	*calls = nil
	err = focus.New(run, map[string]string{"claude": focus.Terminal}, "").
		Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo"})
	if !errors.Is(err, focus.ErrUnreachable) || len(*calls) != 0 {
		t.Errorf("Terminal.app got %v after %v, want ErrUnreachable and nothing run", err, *calls)
	}
}

// Where a resumed session opens is one choice, [focus]'s open, and the default
// is a fresh normal window: never the terminal the board is drawn in.
func TestTheOpenModeDecidesWhereAResumedSessionGoes(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	for mode, want := range map[string]string{"": focus.OpenWindow, focus.OpenWindow: focus.OpenWindow, focus.OpenPane: focus.OpenPane} {
		calls, run := recorder("opened", nil)
		err := focus.New(run, nil, mode).Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true})
		if err != nil {
			t.Fatalf("open = %q: %v", mode, err)
		}
		if got := (*calls)[0].args[5]; got != want {
			t.Errorf("open = %q handed the script %q, want %q", mode, got, want)
		}
	}

	calls, run := recorder("opened", nil)
	err := focus.New(run, nil, "split").Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true})
	if err == nil || !strings.Contains(err.Error(), "split") || len(*calls) != 0 {
		t.Errorf("an unknown open = %v after %v, want it refused by name and nothing run", err, *calls)
	}
}

// The script types only into a session it has just made: a pane split off, or
// a new window's. Typing into the current window's session is typing into the
// board.
func TestTheScriptNeverTypesIntoTheCurrentTerminal(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("opened", nil)
	if err := focus.New(run, nil, focus.OpenPane).Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true}); err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split((*calls)[0].args[1], "\n") {
		if strings.Contains(line, "write text") && (strings.Contains(line, "current window") || strings.Contains(line, "current session of t")) {
			t.Errorf("the script types into the current terminal: %q", strings.TrimSpace(line))
		}
	}
}

// A session found under a profile's config directory resumes under it, or
// claude finds no such session.
func TestAResumeNamesTheSessionsProfile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("opened", nil)
	err := focus.New(run, nil, "").Focus(context.Background(), app.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", ConfigDir: "/p/max 1", Ended: true})
	if err != nil {
		t.Fatal(err)
	}
	if got := (*calls)[0].args[4]; got != "cd '/w/repo' && CLAUDE_CONFIG_DIR='/p/max 1' claude -r 'abc'" {
		t.Errorf("resume line %q, want the profile named", got)
	}
}

// OpenDir is a shell in a directory, opened where a resumed session would be.
func TestOpenDirOpensAShellWhereASessionWouldOpen(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("both strategies are macOS applications")
	}

	calls, run := recorder("opened", nil)
	if err := focus.New(run, nil, focus.OpenPane).OpenDir(context.Background(), "/w/it's"); err != nil {
		t.Fatal(err)
	}
	if got := (*calls)[0].args[2:]; len(got) != 4 || got[1] != "" || got[2] != `cd '/w/it'\''s'` || got[3] != focus.OpenPane {
		t.Errorf("OpenDir handed the script %q, want no search, a cd line and a pane", got)
	}

	calls, run = recorder("", nil)
	if err := focus.New(run, map[string]string{"claude": focus.Terminal}, "").OpenDir(context.Background(), "/w/repo"); err != nil {
		t.Fatal(err)
	}
	if c := (*calls)[0]; !strings.Contains(c.args[1], `"Terminal"`) || c.args[len(c.args)-1] != "cd '/w/repo'" {
		t.Errorf("Terminal.app ran %q, want the cd line", c.args)
	}

	_, run = recorder("opened", nil)
	if err := focus.New(run, nil, "").OpenDir(context.Background(), ""); !errors.Is(err, focus.ErrUnreachable) {
		t.Errorf("an empty directory = %v, want ErrUnreachable", err)
	}
}

// A new window opened from the board would land under its floating hotkey
// window and never be seen, so the script hides that window first.
func TestANewWindowHidesTheHotkeyWindowFirst(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("iTerm2 is a macOS application")
	}
	calls, run := recorder("opened", nil)
	if err := focus.New(run, nil, focus.OpenWindow).OpenDir(context.Background(), "/w/repo"); err != nil {
		t.Fatal(err)
	}
	script := (*calls)[0].args[1]
	hide := strings.Index(script, "hide hotkey window")
	if hide < 0 || hide > strings.Index(script, "create window with default profile") {
		t.Fatal("the iTerm2 script creates a window without first hiding a hotkey window in front")
	}
}

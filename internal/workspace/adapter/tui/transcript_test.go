package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// said is a turn of role's words and the tools it called, as the transcript
// reader hands the pane one.
func said(role agentlog.TurnRole, text string, calls ...string) agentlog.Turn {
	turn := agentlog.Turn{Role: role}
	if text != "" {
		turn.Text = &text
	}
	for _, name := range calls {
		turn.ToolCalls = append(turn.ToolCalls, agentlog.ToolCall{Name: name})
	}
	return turn
}

// failed is a tool result the harness marked an error.
func failed(name string) agentlog.Turn {
	return agentlog.Turn{Role: agentlog.TurnRoleTool, ToolName: &name, Failed: true}
}

func stamped(turn agentlog.Turn, at time.Time) agentlog.Turn {
	turn.Timestamp = at
	return turn
}

// chatTranscript is a stamped user turn, an assistant turn that talks and then
// calls tools, more calls in turns of their own with one failing, a vendor's
// own role, a turn in markdown, and a turn long enough to fold.
func chatTranscript() *stubTranscripts {
	return &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: []agentlog.Turn{
			stamped(said("user", "fix the flaky sweep test"), now.Add(-3*time.Minute)),
			said("assistant", "Reading the sweep first.", "Read", "Bash"),
			said("assistant", "", "Bash"),
			failed("Bash"),
			said("assistant", "", "Read"),
			said("system", "context compacted"),
			said("assistant", "The sweep **waits** on `clock.Fake` now."),
			said("assistant", strings.Repeat("the sweep raced its own clock and now waits on it ", 3)),
		}},
	}}
}

// The transcript pane draws each turn as theme's chat: the user's words in a
// bubble on the right under its speaker and time, an assistant's on the left
// with no time where none is known and its markdown drawn, and a run of tool
// calls one step counting them, a failed call still a step of its own. Pinned in both variants at every width the
// theme measures, with every line fitting.
func TestTheTranscriptPaneIsThemesChatInBothVariants(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("COLORTERM", "truecolor")
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude chat", "")}
	for name, v := range variants {
		m := runsBoard(t, launches, WithTranscripts(chatTranscript()), WithGlyphs(theme.NerdFont()),
			WithTheme("cappy-worker", theme.Appearance{Variant: v, Source: theme.Pinned}))
		var golden strings.Builder
		for _, width := range []int{50, 60, 80} {
			lines := m.runsPaneContent(width)
			fmt.Fprintf(&golden, "── %d ──\n%s\n", width, strings.Join(lines, "\n"))
			plain := make([]string, len(lines))
			for i, line := range lines {
				plain[i] = ansi.Strip(line)
				if w := theme.Cells(line); w > width {
					t.Errorf("%s at %d: line %d is %d cells wide: %q", name, width, i, w, plain[i])
				}
			}
			text := strings.Join(plain, "\n")
			if !strings.Contains(text, "⏺ Read ×2, Bash ×2") || !strings.Contains(text, "✕ Bash failed") || strings.Contains(text, "›") {
				t.Errorf("%s at %d: the tool calls are not one summarised step over a failed one:\n%s", name, width, text)
			}
			if strings.Count(text, "⏺") != 1 {
				t.Errorf("%s at %d: consecutive tool calls drew more than one step:\n%s", name, width, text)
			}
			if !strings.Contains(text, theme.DayTime(now.Add(-3*time.Minute), now)+" user") {
				t.Errorf("%s at %d: the user's header does not name its speaker and time:\n%s", name, width, text)
			}
			for _, p := range plain {
				if strings.HasPrefix(p, "assistant") && p != "assistant" {
					t.Errorf("%s at %d: an unstamped turn drew a time: %q", name, width, p)
				}
			}
			if strings.Contains(text, "**") || strings.Contains(text, "`") || !strings.Contains(text, "waits on clock.Fake") {
				t.Errorf("%s at %d: the markdown was not drawn:\n%s", name, width, text)
			}
			for _, p := range plain {
				if strings.Contains(p, "fix the flaky") && theme.Cells(p) != width {
					t.Errorf("%s at %d: the user's bubble is not on the right: %q", name, width, p)
				}
			}
		}
		assertGolden(t, "transcript-cappy-worker-"+name+".golden", golden.String())
	}
}

// longTranscript is the tail the composition root reads, forty turns as long
// as an agent's ordinary prose and tool calls make them, under two launches.
func longTranscript() *stubTranscripts {
	turns := make([]agentlog.Turn, 0, 40)
	for i := range 40 {
		turn := said("assistant", strings.Repeat("The sweep raced its own clock, so it now waits on the fake one instead.\n", 20), "Read", "Bash", "Edit")
		if i%4 == 0 {
			turn = said("user", strings.Repeat("please make the flaky sweep test wait on its clock ", 6))
		}
		turns = append(turns, turn)
	}
	return &stubTranscripts{byRepo: map[string]Transcript{
		"/code/a": {Path: "/t/a.jsonl", Turns: turns},
		"/code/b": {Path: "/t/b.jsonl", Turns: turns},
	}}
}

func longTranscriptBoard(t testing.TB, stub *stubTranscripts) *Model {
	t.Helper()
	launches := []Launch{recordedLaunch("/code/a", "mario agent claude chat", ""), recordedLaunch("/code/b", "mario agent claude chat", "")}
	return runsBoard(t, launches, WithTranscripts(stub))
}

// cachedFirst names the slice the pane's cache holds, so a test can tell a
// frame that drew the transcript again from one that windowed what it had.
func cachedFirst(m *Model) *string {
	if len(m.paneCache.lines) == 0 {
		return nil
	}
	return &m.paneCache.lines[0]
}

// Selecting a session reads and draws nothing on the event loop: Update hands
// back a command, the pane says in words that it is reading, and the answer
// arrives drawn, so the frame after it draws nothing again.
func TestUpdateAsksForTheTranscriptWithoutReadingOrDrawingIt(t *testing.T) {
	t.Parallel()
	stub := longTranscript()
	m := longTranscriptBoard(t, stub)
	stub.asked = nil

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	if cmd == nil || len(stub.asked) != 0 {
		t.Fatalf("Update read the transcript itself: asked %v", stub.asked)
	}
	if text := ansi.Strip(m.Render()); !strings.Contains(text, "reading the transcript…") {
		t.Fatalf("a loading pane does not say so:\n%s", text)
	}
	_, cmd = m.Update(waited(t, cmd))
	if cmd == nil || len(stub.asked) != 0 {
		t.Fatalf("the settled selection read the transcript itself: asked %v", stub.asked)
	}
	msg, ok := cmd().(transcriptMsg)
	if !ok || len(msg.lines) == 0 {
		t.Fatalf("the command's answer is not a drawn transcript: %#v", msg)
	}
	m.Update(msg)
	m.Render()
	if cachedFirst(m) != &msg.lines[0] {
		t.Error("the frame drew the transcript again rather than windowing the drawn one")
	}
}

// An answer for a session the cursor has left is dropped, drawn lines and all.
func TestAStaleTranscriptIsDiscarded(t *testing.T) {
	t.Parallel()
	m := longTranscriptBoard(t, longTranscript())
	shown := m.transcriptFor

	_, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	_, read := m.Update(waited(t, cmd))
	m.Update(tea.KeyPressMsg{Code: tea.KeyUp})
	m.Update(read())
	if m.transcriptFor != shown {
		t.Errorf("a stale answer replaced the pane: showing %q, want %q", m.transcriptFor, shown)
	}
	if m.paneCache.forEntry != "" && m.paneCache.forEntry != shown {
		t.Errorf("a stale answer's lines were cached for %q", m.paneCache.forEntry)
	}
}

// A resize draws the transcript once at the new width, and the frames after
// it window that drawing.
func TestAResizeRedrawsTheTranscriptOnce(t *testing.T) {
	t.Parallel()
	m := longTranscriptBoard(t, longTranscript())
	m.Render()
	before := cachedFirst(m)

	m.Update(tea.WindowSizeMsg{Width: 140, Height: 32})
	m.Render()
	after := cachedFirst(m)
	if after == before || m.paneCache.width != m.transcriptWidth() {
		t.Fatalf("a resize did not redraw at the new width: cached at %d, pane %d", m.paneCache.width, m.transcriptWidth())
	}
	m.Render()
	key(m, "right")
	key(m, "down")
	if cachedFirst(m) != after {
		t.Error("a frame after the resize drew the transcript again")
	}
}

// A key on a focused pane windows the drawn transcript and draws none of it
// again, markdown and all: what made #757's keys fast survives the drawing
// getting dearer.
func TestAScrollKeyWindowsTheDrawnTranscript(t *testing.T) {
	t.Parallel()
	m := longTranscriptBoard(t, longTranscript())
	m.Render()
	drawn := cachedFirst(m)
	if drawn == nil {
		t.Fatal("the pane has no drawn transcript to window")
	}
	key(m, "right")
	for range 5 {
		key(m, "down")
		m.Render()
	}
	if cachedFirst(m) != drawn {
		t.Error("a scroll key drew the transcript again")
	}
	if lines := m.runsPaneLines(m.paneWidth(), 10); len(lines) != 10 {
		t.Errorf("the pane drew %d lines into a window of 10", len(lines))
	}
}

// BenchmarkTranscriptScrollKey is one down key on a focused transcript pane.
func BenchmarkTranscriptScrollKey(b *testing.B) {
	m := longTranscriptBoard(b, longTranscript())
	key(m, "right")
	for b.Loop() {
		m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	}
}

// BenchmarkTranscriptFrame is one frame of the sessions tab with the pane open.
func BenchmarkTranscriptFrame(b *testing.B) {
	m := longTranscriptBoard(b, longTranscript())
	for b.Loop() {
		_ = m.Render()
	}
}

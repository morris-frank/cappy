package app_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

// The card is the same Notice Telegram draws: the icon and title, the scope,
// the words, and the one line to resume by.
func TestACardIsTheNoticeTelegramDraws(t *testing.T) {
	card := app.Render(agentrun.Notice{
		Status: agentrun.NoticeConcluded,
		Title:  "mario · claude · done",
		Scope:  "morris-frank/cappy",
		Body:   "all green",
		Resume: agentrun.Resume{Dir: "/w/mario", Session: "0199", Argv: []string{"claude", "-r", "0199"}},
	})
	want := app.Card{Title: "🎉 mario · claude · done", Subtitle: "morris-frank/cappy", Body: "all green\ncd /w/mario && claude -r 0199"}
	if card != want {
		t.Errorf("card = %+v, want %+v", card, want)
	}
}

func TestANoticeWithNoBodyIsItsResumeLineAlone(t *testing.T) {
	card := app.Render(agentrun.Notice{Status: agentrun.NoticeRunning, Title: "claude is on it", Resume: agentrun.Resume{Dir: "/w"}})
	if card.Body != "cd /w" {
		t.Errorf("body = %q, want the resume line alone", card.Body)
	}
}

// A long agent output is cut and says so, and the resume line survives it.
func TestALongBodyIsCutAndTheResumeLineSurvives(t *testing.T) {
	card := app.Render(agentrun.Notice{Status: agentrun.NoticeFailed, Title: "x", Body: strings.Repeat("é", 5000), Resume: agentrun.Resume{Dir: "/w"}})
	words, line, _ := strings.Cut(card.Body, "\n")
	if !strings.HasSuffix(words, "…") || utf8.RuneCountInString(words) > 280 {
		t.Errorf("body is %d runes and ends %q, want it cut to 280 and marked", utf8.RuneCountInString(words), words[len(words)-4:])
	}
	if line != "cd /w" {
		t.Errorf("resume line = %q, want it under the cut body", line)
	}
}

// A wave's card is NOTIFY's own lines under the wave's title, cut like a body.
func TestAWaveCardIsNotifysLines(t *testing.T) {
	card := app.RenderWave("\nDz8 fetch configuration - done\nmenu bar icon (Cw-M3) - blocked\n")
	want := app.Card{Title: "🌊 Wave", Body: "fetch configuration - done\nmenu bar icon - blocked"}
	if card != want {
		t.Errorf("card = %+v, want %+v", card, want)
	}
	if long := app.RenderWave(strings.Repeat("x", 5000)); utf8.RuneCountInString(long.Body) > 280 {
		t.Errorf("a long NOTIFY is %d runes, want it cut to 280", utf8.RuneCountInString(long.Body))
	}
}

package app

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
)

// Each fixture is a NOTIFY the integrator wrote, or the operator's own mock-up
// of one, and the message Slack is sent for it. example is the layout the
// operator picked, current is the shape NOTIFY had on the day the first
// renderer was written, and unparsed holds a line that is no lane at all.
func TestAWaveIsRenderedFromNOTIFYsPlainLines(t *testing.T) {
	for _, name := range []string{"example", "current", "unparsed"} {
		t.Run(name, func(t *testing.T) {
			notify, err := os.ReadFile(filepath.Join("testdata", "wave", name+".notify"))
			if err != nil {
				t.Fatal(err)
			}
			golden, err := os.ReadFile(filepath.Join("testdata", "wave", name+".golden"))
			if err != nil {
				t.Fatal(err)
			}
			if got, want := RenderWave(string(notify))+"\n", string(golden); got != want {
				t.Errorf("RenderWave(%s) =\n%s\nwant\n%s", name, got, want)
			}
		})
	}
}

func TestAWaveWithNothingDoneHasNoMergedBlock(t *testing.T) {
	got := RenderWave("the thing - blocked; this or that?\n")
	want := "🌊 *Wave* · 1 lane · 1 🔴\n\n❓ *this or that?*\n🔴 the thing · blocked"
	if got != want {
		t.Errorf("RenderWave = %q, want %q", got, want)
	}
}

func TestAWaveNamesNoLaneOrItemLabel(t *testing.T) {
	got := RenderWave("Lane Fb (fetch configuration) - done\nHt-5 measure a setup token - blocked; wait for Cl1?\n")
	for _, label := range []string{"Lane Fb", "Ht-5", "Cl1"} {
		if strings.Contains(got, label) {
			t.Errorf("RenderWave names %q:\n%s", label, got)
		}
	}
	if !strings.Contains(got, "fetch configuration") || !strings.Contains(got, "measure a setup token") {
		t.Errorf("RenderWave lost the plain words:\n%s", got)
	}
}

// The integrator's words are text, never markup: a <!channel> in NOTIFY
// pings nobody.
func TestAWaveEscapesSlacksMarkup(t *testing.T) {
	got := RenderWave("ping <!channel> & co - blocked; a <b>?\n")
	if strings.Contains(got, "<!channel>") || strings.Contains(got, "<b>") || !strings.Contains(got, "&lt;!channel&gt; &amp; co") {
		t.Errorf("RenderWave did not escape:\n%s", got)
	}
}

func TestALongWaveIsCutAtALineAndSaysSo(t *testing.T) {
	var notify strings.Builder
	for range 400 {
		notify.WriteString("a lane with a long enough name to fill the message - done\n")
	}
	got := RenderWave(notify.String())
	if n := len([]rune(got)); n > maxTextRunes {
		t.Errorf("a cut wave is %d runes, over %d", n, maxTextRunes)
	}
	if !strings.HasSuffix(got, "more characters not shown_") || !strings.HasPrefix(got, "🌊 *Wave* · 400 lanes") {
		t.Errorf("a cut wave lost its title or its last line:\n%s", got)
	}
}

type recordingPoster struct{ channel, text string }

func (p *recordingPoster) Post(_ context.Context, channel, text string) error {
	p.channel, p.text = channel, text
	return nil
}

// A wave is posted to the channel once; any other Notice is not Slack's.
func TestTheWaveNotifierPostsOnlyAWave(t *testing.T) {
	poster := &recordingPoster{}
	notifier := WaveNotifier{Slack: poster, Channel: "C9"}
	if err := notifier.Notify(t.Context(), agentrun.Notice{Status: agentrun.NoticeConcluded, Body: "x"}); err != nil || poster.text != "" {
		t.Fatalf("a run's notice reached Slack: %q, %v", poster.text, err)
	}
	if err := notifier.Notify(t.Context(), agentrun.WaveNotice("the thing - done\n")); err != nil {
		t.Fatal(err)
	}
	if poster.channel != "C9" || !strings.HasPrefix(poster.text, "🌊 *Wave* · 1 lane") {
		t.Errorf("posted %q to %q", poster.text, poster.channel)
	}
}

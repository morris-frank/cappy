package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
)

func burnOf(lastHour, lastFive, median int64, ratio float64) burnReading {
	return burnReading{Burn: agentrundomain.Burn{
		Samples: 3, LastHour: lastHour, LastFiveHours: lastFive,
		MedianFiveHours: median, Ratio: ratio,
	}}
}

// The single hardcoded ~/.claude glob the shell used reported one profile's
// burn on a machine running the rotation, which reads exactly like a quiet
// afternoon. The configured directories are the whole answer where there are
// any, and the vendor default is read only where there are none — reading both
// would double-count a machine whose default directory is also a member.
func TestTheBurnIsReadFromEveryConfiguredProfileAndNotTheDefaultOne(t *testing.T) {
	env := func(key string) string {
		if key == agentrun.EnvClaudeCredentials {
			return strings.Join([]string{"/tmp/one", "/tmp/two"}, string(os.PathListSeparator))
		}
		return ""
	}
	if got := burnRoots(env); len(got) != 2 || got[0] != "/tmp/one" || got[1] != "/tmp/two" {
		t.Errorf("roots = %v, want both configured profiles and nothing else", got)
	}

	home, err := os.UserHomeDir()
	if err != nil {
		t.Skipf("no home directory: %v", err)
	}
	if got := burnRoots(func(string) string { return "" }); len(got) != 1 || got[0] != filepath.Join(home, ".claude") {
		t.Errorf("roots = %v, want the vendor default where nothing is configured", got)
	}
}

// An unconfigured profile directory and a genuinely idle week produce the same
// count, and only one of them means there is room.
func TestABurnThatCouldNotBeReadSaysSoRatherThanDrawingZero(t *testing.T) {
	var out bytes.Buffer
	renderBurn(&out, workerLines(), burnReading{Err: errors.New("nothing to read")})

	// The words, not the escapes: a true-colour ink carries digits of its own.
	drawn := ansi.Strip(out.String())
	if !strings.Contains(drawn, "no transcripts read") {
		t.Errorf("drew %q, want it to say nothing was read", drawn)
	}
	if strings.Contains(drawn, "0") {
		t.Errorf("drew %q; a zero here reads as an idle desk", drawn)
	}
	if burnPayload(burnReading{Err: errors.New("no")}) != nil {
		t.Error("the payload carries a burn object for a reading that failed")
	}
}

// The ratio is the load-bearing line because nobody knows this account's real
// ceiling in units — so the block carries no bar, and the ratio is the same
// number in the envelope as on the screen.
func TestTheBurnBlockIsFiguresAndARatioAndNoMeter(t *testing.T) {
	var out bytes.Buffer
	renderBurn(&out, workerLines(), burnOf(1200, 48000, 24000, 2.0))

	drawn := out.String()
	for _, want := range []string{"burn", "1,200", "48,000", "24,000", "2.00×"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("drew %q, want %q in it", drawn, want)
		}
	}
	if strings.ContainsAny(drawn, "█░·") {
		t.Errorf("drew %q; a meter needs a ceiling and there is none", drawn)
	}
}

// A week with nothing to compare against is not a ratio of zero meaning idle.
func TestNoComparableStretchIsSaidAndNotDrawnAsZero(t *testing.T) {
	var out bytes.Buffer
	renderBurn(&out, workerLines(), burnOf(500, 500, 0, 0))
	if !strings.Contains(out.String(), "no comparable stretch") {
		t.Errorf("drew %q, want the missing comparison named", out.String())
	}
}

func TestTheEnvelopeCarriesTheFourFactsThePacingReads(t *testing.T) {
	result := quotaResultOf(nil, nil, burnOf(1200, 48000, 24000, 1.9999)).result()

	var out bytes.Buffer
	if err := result.WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var envelope struct {
		Data struct {
			Burn *struct {
				LastHour int64   `json:"lastHourUnits"`
				LastFive int64   `json:"lastFiveHoursUnits"`
				Median   int64   `json:"medianFiveHourUnits"`
				VsMedian float64 `json:"fiveHourVsMedian"`
			} `json:"burn"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("the envelope is not readable: %v\n%s", err, out.String())
	}
	burn := envelope.Data.Burn
	if burn == nil {
		t.Fatalf("no burn in %s", out.String())
	}
	if burn.LastHour != 1200 || burn.LastFive != 48000 || burn.Median != 24000 {
		t.Errorf("burn = %+v, want the three counts", burn)
	}
	if burn.VsMedian != 2 {
		t.Errorf("ratio = %v, want the two decimals the board draws", burn.VsMedian)
	}
}

// The absence is what the work loop's pacing reads as `budget=unavailable`; an
// object of zeros would pace as though the machine were free.
func TestAnUnreadBurnIsAbsentFromTheEnvelopeRatherThanZeroed(t *testing.T) {
	var out bytes.Buffer
	if err := quotaResultOf(nil, nil, burnReading{}).result().WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	if strings.Contains(out.String(), "\"burn\"") {
		t.Errorf("the envelope carries a burn nothing read:\n%s", out.String())
	}
}

// The board is drawn and every other row is true, so a burn nobody could count
// is not the partial a stored subscription cappy could not read is: cappy holds
// no credential for a transcript, and a machine that has never run an agent
// would otherwise report partial forever.
func TestAnUnreadBurnDoesNotMakeTheBoardPartial(t *testing.T) {
	if got := quotaResultOf(nil, nil, burnReading{}).result(); got.Status != "ok" {
		t.Errorf("status = %q, want ok", got.Status)
	}
}

// Codex's tokens are its own line, never added into Claude's units: the Claude
// figures stay what they were, and a codex home read as nothing says so.
func TestTheCodexBurnIsALineOfItsOwn(t *testing.T) {
	reading := burnOf(1200, 48000, 24000, 2.0)
	codex := burnOf(10, 30792, 15000, 2.05)
	reading.Codex = &codex
	var out bytes.Buffer
	renderBurn(&out, workerLines(), reading)
	drawn := ansi.Strip(out.String())
	for _, want := range []string{"48,000", "codex five hours  30,792", "2.05× its median"} {
		if !strings.Contains(drawn, want) {
			t.Errorf("drew %q, want %q in it", drawn, want)
		}
	}

	var payload bytes.Buffer
	if err := quotaResultOf(nil, nil, reading).result().WriteJSON(&payload); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var envelope struct {
		Data struct {
			Burn, CodexBurn struct {
				LastFive int64 `json:"lastFiveHoursUnits"`
			}
		} `json:"data"`
	}
	if err := json.Unmarshal(payload.Bytes(), &envelope); err != nil ||
		envelope.Data.Burn.LastFive != 48000 || envelope.Data.CodexBurn.LastFive != 30792 {
		t.Errorf("the envelope does not keep the two apart (%v):\n%s", err, payload.String())
	}

	reading.Codex = &burnReading{Err: errors.New("no rollouts")}
	out.Reset()
	renderBurn(&out, workerLines(), reading)
	if drawn := ansi.Strip(out.String()); !strings.Contains(drawn, "codex five hours  no rollouts read") {
		t.Errorf("drew %q, want the unread codex burn named", drawn)
	}
}

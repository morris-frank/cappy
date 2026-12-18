package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

type pacingEnvelope struct {
	Data pacingResult `json:"data"`
}

func pacingJSON(t *testing.T, args ...string) pacingEnvelope {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"loop", "start", "batch", "--json"}, args...), &stdout, &stderr); code != exitOK {
		t.Fatalf("wave %v = %d; stderr = %s", args, code, stderr.String())
	}
	var env pacingEnvelope
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal %s: %v", stdout.String(), err)
	}
	return env
}

// The shell reads and writes the pacing state through the verb, and the files
// it used to cat are still there to be read by hand, in the shell's format.
func TestExecute_Wave_ThePacingStateIsKeptInTheShellsFiles(t *testing.T) {
	dataRoot(t, "")
	dir := loopLogDir()

	pacingJSON(t, "--record", "started")
	pacingJSON(t, "--record", "empty")
	env := pacingJSON(t, "--record", "empty")
	if env.Data.WavesToday != 1 || env.Data.EmptyWaves != 2 {
		t.Fatalf("pacing = %+v, want one wave and two empty passes", env.Data)
	}
	data, err := os.ReadFile(filepath.Join(dir, "waves"))
	if err != nil || string(data) != time.Now().Format(time.DateOnly)+" 1\n" {
		t.Errorf("waves = %q, %v; want the shell's date-and-count line", data, err)
	}

	env = pacingJSON(t, "--decide=hold 45 the operator is here")
	if env.Data.Action != "hold" || env.Data.HoldMinutes != 45 || env.Data.HeldMinutes != 45 {
		t.Fatalf("decide = %+v, want a 45-minute hold the gate now reports", env.Data)
	}
	data, err = os.ReadFile(filepath.Join(dir, "hold-until"))
	if err != nil {
		t.Fatalf("no hold-until: %v", err)
	}
	until, err := strconv.ParseInt(strings.TrimSpace(string(data)), 10, 64)
	if err != nil || time.Until(time.Unix(until, 0)) > 45*time.Minute || time.Until(time.Unix(until, 0)) < 44*time.Minute {
		t.Errorf("hold-until = %q, want the epoch second the hold ends", data)
	}
	if env := pacingJSON(t, "--pacing"); env.Data.HeldMinutes != 45 {
		t.Errorf("the gate forgot the hold: %+v", env.Data)
	}
}

// The verb is where the precedence is read from, so the shell's gate is one
// number: a boost opens a held gate, and a stop writes nothing that holds it.
func TestExecute_Wave_ABoostOpensTheGateAndAStopHoldsNothing(t *testing.T) {
	dataRoot(t, "")
	pacingJSON(t, "--decide", "hold 30")

	env := pacingJSON(t, "--boost", "4", "--cap", "5")
	if env.Data.HeldMinutes != 0 || env.Data.BoostMinutesRemaining != 240 || env.Data.Ceiling != 5 {
		t.Fatalf("boost = %+v, want an open gate, four hours and a ceiling of 5", env.Data)
	}
	if env := pacingJSON(t, "--decide", "hold 30"); env.Data.Action != "continue" || !env.Data.Boosted {
		t.Fatalf("a boosted hold = %+v, want a continue that says why", env.Data)
	}
	if env := pacingJSON(t, "--decide", "stop"); env.Data.Action != "stop" {
		t.Fatalf("a boosted stop = %+v, want stop", env.Data)
	}
	if env := pacingJSON(t, "--boost", "off"); env.Data.Ceiling != 0 || env.Data.HeldMinutes != 0 {
		t.Fatalf("after boost off = %+v, want no ceiling and no hold", env.Data)
	}
}

// A live boost is a ceiling the shell no longer passes: the wave reads it.
func TestExecute_Wave_ALiveBoostIsTheCeilingNobodyPassed(t *testing.T) {
	dataRoot(t, "")
	project := waveProject(t, "feat/one\tA\tdo it\nfeat/two\tB\tdo the other\n")
	pacingJSON(t, "--boost", "2", "--cap", "1")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--project", project, "--from", "HEAD", "--dry-run", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}
	var env struct {
		Data struct {
			Agents int `json:"agents"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &env); err != nil || env.Data.Agents != 1 {
		t.Fatalf("agents = %d, %v; want the boost's ceiling of 1", env.Data.Agents, err)
	}
}

// Reading the gate writes nothing, not even the directory the state lives in.
func TestExecute_Wave_ReadingThePacingWritesNothing(t *testing.T) {
	dataRoot(t, "")
	if env := pacingJSON(t, "--pacing"); env.Data.WavesToday != 0 || env.Data.HeldMinutes != 0 {
		t.Fatalf("an unrun loop = %+v, want the zero state", env.Data)
	}
	if _, err := os.Stat(loopLogDir()); !os.IsNotExist(err) {
		t.Fatalf("--pacing created %s: %v", loopLogDir(), err)
	}
}

func TestExecute_Wave_PacingModesAreOneAtATime(t *testing.T) {
	dataRoot(t, "")
	for _, args := range [][]string{
		{"tasks", "wave", "--pacing", "--record", "empty"},
		{"tasks", "wave", "--record", "sometimes"},
		{"tasks", "wave", "--boost", "soon"},
		{"tasks", "wave", "--dry-run", "--decide", "stop"},
	} {
		var stdout, stderr bytes.Buffer
		if code := execute(args, &stdout, &stderr); code != exitInvalidInvocation {
			t.Errorf("%v = %d, want %d", args, code, exitInvalidInvocation)
		}
	}
}

// launch's pacing button writes the files `wave`'s flags write, and `wave
// --pacing` reads back each change it made.
func TestLaunchPacing_WritesTheFilesWavePacingWrites(t *testing.T) {
	dataRoot(t, "")
	ctx := t.Context()

	if _, err := (launchPacing{}).StartBoost(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(loopLogDir(), "boost-until")); err != nil {
		t.Errorf("the button's boost is not in wave's boost-until: %v", err)
	}
	if env := pacingJSON(t, "--pacing"); env.Data.BoostMinutesRemaining != 60 || env.Data.Ceiling != workloopdomain.DefaultBoostCap {
		t.Errorf("after starting, wave reads %+v, want an hour's boost at the default cap", env.Data)
	}

	if _, err := (launchPacing{}).StopBoost(ctx); err != nil {
		t.Fatal(err)
	}
	if env := pacingJSON(t, "--pacing"); env.Data.BoostMinutesRemaining != 0 {
		t.Errorf("after stopping, wave reads a %dm boost", env.Data.BoostMinutesRemaining)
	}
}

// The operator's hold is typed as the boost is, bounded as the integrator's
// is, says why in the gate, and is lifted with off — by the terminal, the
// header's button and the api alike, through the one writer.
func TestExecute_Wave_TheOperatorHoldsAndLifts(t *testing.T) {
	dataRoot(t, "")
	env := pacingJSON(t, "--hold", "90", "--reason", "at lunch")
	if env.Data.HeldMinutes != 90 || env.Data.Gate != "at lunch" || env.Data.HoldReason != "at lunch" {
		t.Fatalf("hold = %+v, want 90m held for lunch", env.Data)
	}
	if env := pacingJSON(t, "--hold", "100000"); env.Data.HeldMinutes != 480 {
		t.Errorf("an unbounded hold = %dm, want MaxHold", env.Data.HeldMinutes)
	}
	if env := pacingJSON(t, "--hold", "off"); env.Data.HeldMinutes != 0 || env.Data.HoldReason != "" {
		t.Errorf("after --hold off = %+v", env.Data)
	}
	if _, err := os.Stat(filepath.Join(loopLogDir(), "hold-reason")); !os.IsNotExist(err) {
		t.Errorf("a lifted hold left its reason: %v", err)
	}

	answer, err := (apiWorker{}).Pacing(t.Context(), "", "hold", "20 standup")
	if err != nil || !strings.Contains(answer.Summary, "20m") || !strings.Contains(answer.Summary, "standup") {
		t.Fatalf("the api's hold = %+v, %v", answer, err)
	}
	if _, err := (apiWorker{}).Pacing(t.Context(), "", "lift", ""); err != nil {
		t.Fatalf("lifting the operator's hold: %v", err)
	}
	if env := pacingJSON(t, "--pacing"); env.Data.HeldMinutes != 0 || env.Data.HoldReason != "" {
		t.Errorf("after the api's lift = %+v", env.Data)
	}
}

func TestExecute_Wave_AReasonIsAHolds(t *testing.T) {
	dataRoot(t, "")
	for _, args := range [][]string{
		{"tasks", "wave", "--reason", "lunch"},
		{"tasks", "wave", "--boost", "1", "--reason", "lunch"},
		{"tasks", "wave", "--hold", "soon"},
		{"tasks", "wave", "--hold", "30", "--boost", "1"},
	} {
		var stdout, stderr bytes.Buffer
		if code := execute(args, &stdout, &stderr); code != exitInvalidInvocation {
			t.Errorf("%v = %d, want %d", args, code, exitInvalidInvocation)
		}
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// The acceptance test for the huddle half of `cappy-corpus capture pull slack`: a
// whole capture against the fixture workspace, with no credential of
// consequence and no network. The verb carries both halves, so an operator who
// schedules it gets the notes without scheduling a second invocation.
//
// The fixture channel holds two huddles on purpose — one that ended with AI
// notes and one that never had any — because the gap between "a huddle happened"
// and "there were notes to take" is the fact this operation most has to be able
// to state. A run that reported one number could not tell a quiet week from a
// workspace where nobody turns notes on.
func TestHuddlesEndToEndAgainstAFixtureWorkspace(t *testing.T) {
	env := newFixtureWorkspace(t)

	run := env.capture(t, exitOK, "--json")
	if run.Huddles == nil {
		t.Fatal("the slack result carries no huddle half, so the capture did not run")
	}
	result := *run.Huddles

	if result.Channels != 2 {
		t.Errorf("Channels = %d, want 2", result.Channels)
	}
	if result.Huddles != 2 {
		t.Errorf("Huddles = %d, want 2", result.Huddles)
	}
	if result.Notes != 1 {
		t.Errorf("Notes = %d, want 1", result.Notes)
	}
	// The older huddle states no file at all, which is what every huddle held
	// before the feature existed looks like. Counted, never an error.
	if result.WithoutNotes != 1 {
		t.Errorf("WithoutNotes = %d, want 1", result.WithoutNotes)
	}
	if created := result.created(); created != 1 {
		t.Errorf("created = %d, want 1; outcomes = %v", created, result.Outcomes)
	}

	// The newest timestamp seen across both channels, which is the channel_topic
	// notice this operation captures nothing from — the same rule the message
	// sweep keeps, so a channel of pure furniture still advances.
	if result.Watermark != "2025-09-01T12:33:19Z" {
		t.Errorf("Watermark = %q, want the newest timestamp seen", result.Watermark)
	}

	// Five messages and the one notes canvas, in one run.
	if stored := env.stored(t); len(stored) != 6 {
		t.Errorf("stored %d artifacts, want the 5 messages and the notes canvas: %v", len(stored), stored)
	}
}

// What custody means here is the canvas as Slack rendered it. Slack answers a
// canvas download with HTML, and cappy stores that rather than a tidier
// projection of it — turning a summary into something else is another unit's
// problem, and a projection made at capture is a projection nothing can redo.
func TestTheCapturedHuddleBytesAreSlacksOwnCanvas(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	stored, err := os.ReadFile(env.huddleArtifact(t))
	if err != nil {
		t.Fatalf("read stored artifact: %v", err)
	}

	want, err := os.ReadFile(filepath.Join(env.fixtures, "download.F0NOTES.html"))
	if err != nil {
		t.Fatalf("read the fixture canvas: %v", err)
	}
	if !bytes.Equal(stored, want) {
		t.Errorf("stored bytes = %q, want the canvas Slack answered with", stored)
	}
}

// The two facts the custody path adds, plus the one a huddle has and a message
// does not: who was in it.
func TestTheHuddleSidecarRecordsTheChannelAndTheRoster(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	sidecar := env.readHuddleSidecar(t)

	if sidecar.Source.Kind != "slack" {
		t.Errorf("source.kind = %q, want slack", sidecar.Source.Kind)
	}
	if want := "slack/channels/C0TRIALS/huddles/1756729500.000650/notes"; sidecar.Source.Locator != want {
		t.Errorf("source.locator = %q, want %q", sidecar.Source.Locator, want)
	}
	if sidecar.Association.SeriesKey != "C0TRIALS" {
		t.Errorf("seriesKey = %q, want the channel id", sidecar.Association.SeriesKey)
	}
	if !strings.Contains(sidecar.Association.Title, "Huddle notes") {
		t.Errorf("title = %q, want the title Slack gave the canvas", sidecar.Association.Title)
	}
	if len(sidecar.Association.Participants) != 2 {
		t.Fatalf("participants = %d, want the two people who were in the huddle", len(sidecar.Association.Participants))
	}
	for _, p := range sidecar.Association.Participants {
		if p.Role != "attendee" {
			t.Errorf("participant %q role = %q, want attendee", p.Handle, p.Role)
		}
	}
}

// The deliberate absence, asserted end to end. A bot token cannot download a raw
// huddle transcript — Slack answers 302 to a browser login — so this capture
// must never ask for one. The fixture would refuse it, but the assertion is that
// nothing asked, not that the refusal was handled.
func TestAHuddleCaptureNeverDownloadsTheRawTranscript(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	for _, id := range env.downloadsAsked() {
		if id == "F0TRANSCRIPT" {
			t.Error("the capture downloaded the raw huddle transcript, which a bot token cannot read")
		}
	}
	if got := env.downloadsAsked(); len(got) != 1 || got[0] != "F0NOTES" {
		t.Errorf("downloads = %v, want only the notes canvas", got)
	}
}

// The huddle watermark is this capture's own, and it stayed its own when `slack`
// took the capture on. Enabling huddle capture on a workspace cappy has been
// sweeping for months must be able to reach back past where the message capture
// has already read to — one shared position would make every huddle before
// today permanently unreachable.
//
// The message watermark is written directly, past every message, so the slack
// run's message half finds nothing and only a separate huddle position can
// still reach the notes.
func TestTheHuddleWatermarkIsNotTheMessageWatermark(t *testing.T) {
	env := newFixtureWorkspace(t)

	store, err := dataStore()
	if err != nil {
		t.Fatalf("open the data store: %v", err)
	}
	// Past every huddle in the fixture, so a shared position would find none.
	past := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := writeWatermark(t.Context(), store, messagesWatermarkKey, past); err != nil {
		t.Fatalf("write the message watermark: %v", err)
	}

	result := env.capture(t, exitOK, "--json")
	if result.Huddles == nil || result.Huddles.Notes != 1 {
		t.Fatalf("huddles = %+v, want 1 note — the message watermark is not one this capture reads", result.Huddles)
	}
}

// Two captures, two run records, and the huddle half keeps its own tool string
// whichever verb ran it — or "when were huddle notes last captured" becomes a
// question about `mario messages`, which also answers for five other things.
func TestASlackRunRecordsBothCapturesSeparately(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	tools := make(map[string]string)
	for _, run := range clitest.ReadRuns(t, env.data) {
		tools[run.Tool] = run.Invocation.Summary
	}
	if len(tools) != 2 {
		t.Fatalf("run records = %v, want one per capture", tools)
	}
	for _, tool := range []string{"mario messages", "mario huddles"} {
		if _, ok := tools[tool]; !ok {
			t.Errorf("no %q run record; got %v", tool, tools)
		}
	}
	// The verb somebody typed, which is the only field that can say which entry
	// point ran the huddle capture — the two now differ, and the run log is
	// where that has to survive.
	if got := tools["mario huddles"]; got != "cappy-corpus capture pull slack" {
		t.Errorf("the huddle run's invocation = %q, want the verb that was typed", got)
	}
}

// The bare sweep reaches the huddle notes, because its `slack` source is the
// verb above. The source's own run function is driven rather than a bare
// `cappy-corpus`, because the other two rows would spend a Teams and a HubSpot
// tenant this fixture has no credential for — and what is being asserted is
// what the `slack` row captures, which is the half a list check cannot see: a
// row named `slack` that took custody of messages alone would pass one and fail
// an operator.
func TestABareSweepReachesTheHuddleNotes(t *testing.T) {
	env := newFixtureWorkspace(t)

	var slack *source
	for _, src := range sweepSources() {
		if src.verb == "slack" {
			slack = &src
		}
	}
	if slack == nil {
		t.Fatal("the bare sweep has no slack source")
	}

	var stdout, stderr bytes.Buffer
	cmd := newRootCmd()
	if _, err := slack.run(t.Context(), cmd, &stdout, &stderr); err != nil {
		t.Fatalf("the sweep's slack source failed: %v; stderr = %s", err, stderr.String())
	}

	if len(env.storedNotes(t)) == 0 {
		t.Errorf("the sweep's slack source stored %v, none of them huddle notes", env.stored(t))
	}
}

// A second run stores nothing twice: the bytes are the identity, and the store
// recognises a canvas it already holds.
func TestASecondHuddleCaptureStoresNothingTwice(t *testing.T) {
	env := newFixtureWorkspace(t)
	env.capture(t, exitOK, "--json")

	// --full, or the watermark would make the second run find nothing at all and
	// the test would pass without the store ever being asked.
	second := env.capture(t, exitOK, "--json", "--full")
	if second.Huddles == nil {
		t.Fatal("the second slack result carries no huddle half")
	}
	if created := second.Huddles.created(); created != 0 {
		t.Errorf("huddle created = %d on the second run, want 0; outcomes = %v", created, second.Huddles.Outcomes)
	}
	if notes := env.storedNotes(t); len(notes) != 1 {
		t.Errorf("stored %d notes canvases after two runs, want 1: %v", len(notes), notes)
	}
}

// storedHuddleSidecar is the sidecar as this operation writes it — the message
// capture's fields plus the roster, which is the association a huddle has and a
// channel message does not.
type storedHuddleSidecar struct {
	Source struct {
		Kind    string `json:"kind"`
		Locator string `json:"locator"`
	} `json:"source"`
	Association struct {
		SeriesKey    string `json:"seriesKey"`
		Title        string `json:"title"`
		Participants []struct {
			Handle string `json:"handle"`
			Role   string `json:"role"`
		} `json:"participants"`
	} `json:"association"`
}

// storedNotes is every stored notes canvas: a huddle's locator ends in
// `notes`, so its stored name begins there, and no message's does.
func (w *fixtureWorkspace) storedNotes(t *testing.T) []string {
	t.Helper()

	var notes []string
	for _, name := range w.stored(t) {
		if strings.HasPrefix(name, "notes-") {
			notes = append(notes, name)
		}
	}
	return notes
}

// huddleArtifact is the path of the one notes canvas these tests store.
//
// Looked up among what the store holds rather than rebuilt from the locator,
// for the reason fixtureWorkspace.find gives: the stored name is a projection
// of the locator and not an identity, so a test that rebuilt it would agree
// with the store's naming by construction instead of checking it.
func (w *fixtureWorkspace) huddleArtifact(t *testing.T) string {
	t.Helper()

	notes := w.storedNotes(t)
	if len(notes) != 1 {
		t.Fatalf("stored %d notes canvases, want exactly 1: %v", len(notes), notes)
	}
	return filepath.Join(w.data, "intake", "slack", notes[0])
}

func (w *fixtureWorkspace) readHuddleSidecar(t *testing.T) storedHuddleSidecar {
	t.Helper()

	body, err := os.ReadFile(w.huddleArtifact(t) + ".intake.json")
	if err != nil {
		t.Fatalf("read sidecar: %v", err)
	}

	var sidecar storedHuddleSidecar
	if err := json.Unmarshal(body, &sidecar); err != nil {
		t.Fatalf("decode sidecar: %v", err)
	}
	return sidecar
}

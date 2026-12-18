package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The files are the shell's until the chain moves, so what the shell wrote is
// what this reads, and what this writes is what `cat` shows it.
func TestPacingIsReadFromAndWrittenInTheShellsOwnFormat(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "waves"), "2026-09-23 4\n")
	write(t, filepath.Join(dir, "empty-waves"), "2\n")
	write(t, filepath.Join(dir, "hold-until"), "1790000000\n")
	write(t, filepath.Join(dir, "boost-until"), "1790003600")
	write(t, filepath.Join(dir, "boost-cap"), "5\n")
	files := adapter.PacingFiles{Dir: dir}

	p, err := files.Read(context.Background())
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := domain.Pacing{
		Day: "2026-09-23", Waves: 4, EmptyWaves: 2,
		HoldUntil: time.Unix(1790000000, 0), BoostUntil: time.Unix(1790003600, 0), BoostCap: 5,
	}
	if p != want {
		t.Fatalf("Read = %+v, want %+v", p, want)
	}

	now := time.Date(2026, 9, 23, 9, 0, 0, 0, time.Local)
	if _, err := files.Update(context.Background(), func(p domain.Pacing) domain.Pacing {
		_, p = p.Unboost().Decide(now, "hold 30")
		return p.Started(now)
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	for name, want := range map[string]string{
		"waves":       "2026-09-23 5\n",
		"empty-waves": "0\n",
		"hold-until":  strconv.FormatInt(now.Add(30*time.Minute).Unix(), 10) + "\n",
	} {
		if got := read(t, filepath.Join(dir, name)); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	for _, name := range []string{"boost-until", "boost-cap"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("%s survived an unboost: %v — a cleared window is a removed file", name, err)
		}
	}
}

// The next low-demand ask survives a restart: written as epoch seconds and
// read back as the same instant.
func TestTheNextLowDemandAskRoundTrips(t *testing.T) {
	dir := t.TempDir()
	files := adapter.PacingFiles{Dir: dir}
	at := time.Date(2026, 9, 24, 15, 0, 0, 0, time.Local)
	until := at.Add(domain.AskLowEvery)
	if _, err := files.Update(context.Background(), func(p domain.Pacing) domain.Pacing {
		p, _ = p.AskLow(domain.Demand{Low: true}, at)
		return p
	}); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := read(t, filepath.Join(dir, "asked-low")); got != strconv.FormatInt(until.Unix(), 10)+"\n" {
		t.Errorf("asked-low = %q", got)
	}
	p, err := files.Read(context.Background())
	if err != nil || !p.AskedLow.Equal(until) {
		t.Fatalf("Read = %v (%v), want %v", p.AskedLow, err, until)
	}
	if _, asked := p.AskLow(domain.Demand{Low: true}, at.Add(time.Minute)); asked {
		t.Error("asked again within the hour read back")
	}
}

// A change about the wave count must not write back a hold it merely read,
// or a hold another pass wrote in between is undone by a pass that never
// decided anything about holding.
func TestAnUpdateWritesOnlyTheFilesItChanged(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, "hold-until"), "not a number\n")
	files := adapter.PacingFiles{Dir: dir}

	if _, err := files.Update(context.Background(), domain.Pacing.Empty); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got := read(t, filepath.Join(dir, "hold-until")); got != "not a number\n" {
		t.Errorf("hold-until = %q; an update that did not touch the hold rewrote it", got)
	}
	if got := read(t, filepath.Join(dir, "empty-waves")); got != "1\n" {
		t.Errorf("empty-waves = %q, want 1", got)
	}
}

// A loop that has never run has no directory at all, and that is a zero
// state, not a failure.
func TestNoPacingDirectoryIsTheZeroState(t *testing.T) {
	p, err := adapter.PacingFiles{Dir: filepath.Join(t.TempDir(), "never")}.Read(context.Background())
	if err != nil || p != (domain.Pacing{}) {
		t.Fatalf("Read = %+v, %v; want the zero state", p, err)
	}
}

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

func TestAHoldsEndTimeRoundTripsThroughTheChainStateFile(t *testing.T) {
	dir := t.TempDir()
	files := adapter.ChainStateFiles{Dir: filepath.Join(dir, "logs")}
	at, until := time.Unix(1790000000, 0), time.Unix(1790002700, 0)
	if err := files.Record(context.Background(), domain.ChainState{Phase: domain.PhaseSleeping, At: at, Until: until}); err != nil {
		t.Fatal(err)
	}
	want := "sleeping " + strconv.Itoa(os.Getpid()) + " 1790000000 1790002700\n"
	if got := read(t, filepath.Join(dir, "logs", domain.ChainStateFile)); got != want {
		t.Errorf("file = %q, want %q", got, want)
	}
	got, err := files.Read(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got.Phase != domain.PhaseSleeping || got.PID != os.Getpid() || !got.At.Equal(at) || !got.Until.Equal(until) {
		t.Errorf("Read = %+v", got)
	}
	if !files.Running(got.PID) {
		t.Error("the process that wrote it is running")
	}
}

// A supervisor started before the phase was renamed wrote "wave", and is one.
func TestAWavePhaseAnOlderSupervisorWroteReadsAsSupervising(t *testing.T) {
	dir := t.TempDir()
	write(t, filepath.Join(dir, domain.ChainStateFile), "wave 12 1790000000\n")
	got, err := adapter.ChainStateFiles{Dir: dir}.Read(context.Background())
	if err != nil || got.Phase != domain.PhaseSupervising || got.PID != 12 {
		t.Errorf("read %+v, %v; want supervising, pid 12", got, err)
	}
}

func TestAChainStateNothingWroteOrNothingCanParseIsUnknown(t *testing.T) {
	dir := t.TempDir()
	files := adapter.ChainStateFiles{Dir: dir}
	for _, text := range []string{"", "wave", "wave 12 soon", "sleeping 12 1790000000 later"} {
		if text != "" {
			write(t, filepath.Join(dir, domain.ChainStateFile), text+"\n")
		}
		got, err := files.Read(context.Background())
		if err != nil || got != (domain.ChainState{}) {
			t.Errorf("%q read as %+v, %v; want unknown", text, got, err)
		}
	}
	if err := os.MkdirAll(filepath.Join(dir, "unreadable", domain.ChainStateFile), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := (adapter.ChainStateFiles{Dir: filepath.Join(dir, "unreadable")}).Read(context.Background()); err == nil {
		t.Error("a state file that could not be read must say so, not read as nothing")
	}
}

// A hold's reason is one more file beside its end, and lifting removes both.
func TestAHoldsReasonIsWrittenBesideItAndLiftedWithIt(t *testing.T) {
	dir := t.TempDir()
	files := adapter.PacingFiles{Dir: dir}
	now := time.Now()
	if _, err := files.Update(context.Background(), func(p domain.Pacing) domain.Pacing { return p.HoldFor(now, time.Hour, "lunch") }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "hold-reason")); got != "lunch\n" {
		t.Errorf("hold-reason = %q", got)
	}
	if p, err := files.Read(context.Background()); err != nil || p.HoldReason != "lunch" {
		t.Fatalf("read back %+v, %v", p, err)
	}
	if _, err := files.Update(context.Background(), domain.Pacing.Lift); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"hold-until", "hold-reason", "hold-by"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Errorf("a lifted hold left %s: %v", name, err)
		}
	}
}

// Who wrote a hold is one more file, so a continue read by another process
// still knows the hold is the operator's.
func TestAnOperatorsHoldIsMarkedOnDisk(t *testing.T) {
	dir := t.TempDir()
	files := adapter.PacingFiles{Dir: dir}
	now := time.Now()
	if _, err := files.Update(context.Background(), func(p domain.Pacing) domain.Pacing { return p.OperatorHold(now, time.Hour, "lunch") }); err != nil {
		t.Fatal(err)
	}
	if got := read(t, filepath.Join(dir, "hold-by")); got != "operator\n" {
		t.Errorf("hold-by = %q", got)
	}
	if p, err := files.Read(context.Background()); err != nil || !p.HeldByOperator {
		t.Fatalf("read back %+v, %v", p, err)
	}
	if _, err := files.Update(context.Background(), domain.Pacing.Lift); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "hold-by")); !os.IsNotExist(err) {
		t.Errorf("a lifted hold left hold-by: %v", err)
	}
}

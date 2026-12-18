package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// seedTime is a fixed start for every seeded run, so the rendered timestamps
// are assertable text rather than whatever the clock said.
var seedTime = time.Date(2026, time.August, 25, 17, 42, 3, 0, time.UTC)

// seed writes runs into the isolated store `cappy-worker account runs` will read.
//
// The ids are hand-written UUIDv7s with ascending timestamp bits rather than
// minted ones: newest-first is a reversal of the id sort (ListRuns' documented
// ordering), and two ids minted in the same millisecond would order by their
// random tail, which would make the ordering assertions flake rather than fail.
func seed(t *testing.T, dir string, runs ...domain.Run) {
	t.Helper()

	store := runstore.New(localfs.New(dir))
	for _, run := range runs {
		if err := store.WriteRun(context.Background(), run); err != nil {
			t.Fatalf("WriteRun(%s): %v", run.ID, err)
		}
	}
}

// completed builds a successful run. nth orders it: it becomes both the id's
// timestamp bits and the offset of StartedAt, so id order and clock order agree
// the way a real store's do.
func completed(t *testing.T, nth int, tool, summary string, refs ...domain.ArtifactRef) domain.Run {
	t.Helper()
	return mustNewRun(t, domain.RunSpec{
		ID:         runID(nth),
		Tool:       tool,
		Invocation: domain.Invocation{Summary: summary},
		StartedAt:  seedTime.Add(time.Duration(nth) * time.Minute),
		FinishedAt: seedTime.Add(time.Duration(nth)*time.Minute + 1500*time.Millisecond),
		Status:     domain.RunStatusCompleted,
		Inputs:     refs,
	})
}

func failed(t *testing.T, nth int, tool, summary, code string) domain.Run {
	t.Helper()
	return mustNewRun(t, domain.RunSpec{
		ID:         runID(nth),
		Tool:       tool,
		Invocation: domain.Invocation{Summary: summary},
		StartedAt:  seedTime.Add(time.Duration(nth) * time.Minute),
		FinishedAt: seedTime.Add(time.Duration(nth) * time.Minute).Add(250 * time.Millisecond),
		Status:     domain.RunStatusFailed,
		Error:      &domain.RunError{Code: code, Message: "seeded failure"},
	})
}

func mustNewRun(t *testing.T, spec domain.RunSpec) domain.Run {
	t.Helper()
	run, err := domain.NewRun(spec)
	if err != nil {
		t.Fatalf("NewRun(%s): %v", spec.ID, err)
	}
	return run
}

func runID(nth int) domain.RunID {
	return domain.RunID(strings.Replace("01991000-0000-7000-8000-00000000000N", "N", string(rune('0'+nth)), 1))
}

func seedArtifact(nth int, hash string) domain.ArtifactRef {
	return domain.ArtifactRef{
		ID:  domain.ArtifactRefID(strings.Replace("01991000-0000-7000-8000-0000000000aN", "N", string(rune('0'+nth)), 1)),
		Ref: artifact.Ref{Kind: "recording", Location: "/tmp/seed.m4a", ContentHash: hash, MediaType: "audio/mp4"},
	}
}

// runRuns drives the command through the composition root, so what it asserts
// is what a shell would see — including which stream each part went to.
func runRuns(t *testing.T, args ...string) (stdout, stderr string, code int) {
	t.Helper()

	var out, errOut bytes.Buffer
	code = run(t.Context(), append([]string{"account", "runs"}, args...), &out, &errOut)
	return out.String(), errOut.String(), code
}

func TestRuns_ListsNewestFirstOnStdout(t *testing.T) {
	dir := clitest.IsolatedStore(t)
	seed(t, dir,
		completed(t, 1, "mario ingest", "mario ingest /tmp/first.m4a"),
		completed(t, 2, "mario transcribe", "mario transcribe /tmp/first.m4a"),
	)

	stdout, stderr, code := runRuns(t)
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}

	first, second := strings.Index(stdout, "mario transcribe"), strings.Index(stdout, "mario ingest")
	if first < 0 || second < 0 {
		t.Fatalf("stdout = %q, want both runs listed", stdout)
	}
	if first > second {
		t.Errorf("stdout = %q, want the newest run first", stdout)
	}
	// The recorded instant, not a relative age: a run log is read next to file
	// timestamps and other logs, and "2 hours ago" cannot be compared to those.
	if !strings.Contains(stdout, "2026-08-25T17:43:03Z") {
		t.Errorf("stdout = %q, want the run's start time", stdout)
	}
	if !strings.Contains(stdout, "1.5s") {
		t.Errorf("stdout = %q, want how long the run took", stdout)
	}
	clitest.AssertBanner(t, stdout, stderr, "cappy-worker")
}

func TestRuns_FailureCarriesItsCode(t *testing.T) {
	// "it failed" and "it failed because it could not read the file" are
	// different answers, and the record already holds the difference.
	dir := clitest.IsolatedStore(t)
	seed(t, dir, failed(t, 1, "mario ingest", "mario ingest /tmp/gone.m4a", "capture_failed"))

	stdout, stderr, code := runRuns(t)
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "failed") || !strings.Contains(stdout, "capture_failed") {
		t.Errorf("stdout = %q, want the failed status and its code", stdout)
	}
}

func TestRuns_LimitKeepsTheMostRecent(t *testing.T) {
	dir := clitest.IsolatedStore(t)
	seed(t, dir,
		completed(t, 1, "mario ingest", "mario ingest /tmp/oldest.m4a"),
		completed(t, 2, "mario ingest", "mario ingest /tmp/middle.m4a"),
		completed(t, 3, "mario ingest", "mario ingest /tmp/newest.m4a"),
	)

	stdout, stderr, code := runRuns(t, "--limit", "1")
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "newest.m4a") {
		t.Errorf("stdout = %q, want the most recent run kept", stdout)
	}
	if strings.Contains(stdout, "oldest.m4a") || strings.Contains(stdout, "middle.m4a") {
		t.Errorf("stdout = %q, want only one run", stdout)
	}
}

func TestRuns_ZeroLimitPrintsEverything(t *testing.T) {
	dir := clitest.IsolatedStore(t)
	for nth := 1; nth <= 3; nth++ {
		seed(t, dir, completed(t, nth, "mario ingest", "mario ingest /tmp/seed.m4a"))
	}

	stdout, stderr, code := runRuns(t, "--limit", "0")
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if got := strings.Count(stdout, "mario ingest"); got != 3 {
		t.Errorf("stdout listed %d runs, want all 3: %q", got, stdout)
	}
}

func TestRuns_NegativeLimitIsAnInvalidInvocation(t *testing.T) {
	clitest.IsolatedStore(t)

	_, stderr, code := runRuns(t, "--limit", "-1")
	if code != exitInvalidInvocation {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr)
	}
	if !strings.Contains(stderr, "Usage:") {
		t.Errorf("stderr = %q, want usage on an invalid invocation", stderr)
	}
}

func TestRuns_ToolFilterTakesTheLeafOrTheRecordedName(t *testing.T) {
	// The store records "mario transcribe" while an operator thinks
	// "transcribe", and the retired one-off importer left names with no prefix.
	dir := clitest.IsolatedStore(t)
	seed(t, dir,
		completed(t, 1, "mario ingest", "mario ingest /tmp/seed.m4a"),
		completed(t, 2, "mario transcribe", "mario transcribe /tmp/seed.m4a"),
		completed(t, 3, "import-archive", "import-archive --phase a"),
	)

	for _, tt := range []struct {
		flag  string
		want  string
		avoid string
	}{
		{flag: "transcribe", want: "mario transcribe", avoid: "mario ingest"},
		{flag: "mario transcribe", want: "mario transcribe", avoid: "mario ingest"},
		{flag: "import-archive", want: "import-archive", avoid: "mario transcribe"},
	} {
		t.Run(tt.flag, func(t *testing.T) {
			stdout, stderr, code := runRuns(t, "--tool", tt.flag)
			if code != exitOK {
				t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
			}
			if !strings.Contains(stdout, tt.want) {
				t.Errorf("stdout = %q, want it to list %q", stdout, tt.want)
			}
			if strings.Contains(stdout, tt.avoid) {
				t.Errorf("stdout = %q, want %q filtered out", stdout, tt.avoid)
			}
		})
	}
}

func TestRuns_EmptyAnswersSayWhichEmptyTheyAre(t *testing.T) {
	// A typo in --tool must not read as an empty run log, and an empty run log
	// must name the store it read — the store is a directory locally and a
	// bucket when CAPPY_GCS_BUCKET is set.
	dir := clitest.IsolatedStore(t)

	stdout, stderr, code := runRuns(t)
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "no runs recorded") || !strings.Contains(stdout, dir) {
		t.Errorf("stdout = %q, want it to say nothing is recorded and where it looked", stdout)
	}

	seed(t, dir, completed(t, 1, "mario ingest", "mario ingest /tmp/seed.m4a"))
	stdout, stderr, code = runRuns(t, "--tool", "transcribo")
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "transcribo") {
		t.Errorf("stdout = %q, want the unmatched tool named rather than a bare empty log", stdout)
	}
}

func TestRuns_HashWalksTheArtifactGraphBothWays(t *testing.T) {
	// Finder's first caller outside a test. The fixture is the shape cappy
	// actually produces: ingest takes custody of bytes it only reads, transcribe
	// reads the same bytes and writes new ones.
	const recording = "sha256:2222"
	dir := clitest.IsolatedStore(t)

	transcribed := mustNewRun(t, domain.RunSpec{
		ID:         runID(2),
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe /tmp/seed.m4a"},
		StartedAt:  seedTime.Add(2 * time.Minute),
		FinishedAt: seedTime.Add(2*time.Minute + time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs:     []domain.ArtifactRef{seedArtifact(2, recording)},
		Outputs:    []domain.ArtifactRef{seedArtifact(3, "sha256:3333")},
	})
	seed(t, dir,
		completed(t, 1, "mario ingest", "mario ingest /tmp/seed.m4a", seedArtifact(1, recording)),
		transcribed,
	)

	stdout, stderr, code := runRuns(t, "--hash", recording)
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "produced by") || !strings.Contains(stdout, "read by") {
		t.Fatalf("stdout = %q, want both directions of the graph", stdout)
	}
	// Bytes cappy only ever read have no producing run, and saying so is not the
	// same as printing an empty section.
	if !strings.Contains(stdout, "not written by mario") {
		t.Errorf("stdout = %q, want the absent producer explained", stdout)
	}
	for _, want := range []string{"mario ingest /tmp/seed.m4a", "mario transcribe /tmp/seed.m4a"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want it to list %q as a reader of the hash", stdout, want)
		}
	}

	// The other side of the same graph: the transcript's own hash was produced
	// by exactly the run that wrote it.
	stdout, _, code = runRuns(t, "--hash", "sha256:3333")
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d", code, exitOK)
	}
	if strings.Contains(stdout, "not written by mario") {
		t.Errorf("stdout = %q, want the producing run found", stdout)
	}
	if !strings.Contains(stdout, "nothing yet") {
		t.Errorf("stdout = %q, want to say nothing has read those bytes yet", stdout)
	}
}

func TestRuns_UnreferencedHashIsNotAnError(t *testing.T) {
	// Asking about bytes cappy has never seen is a legitimate question with a
	// legitimate answer, not a capability failure.
	dir := clitest.IsolatedStore(t)
	seed(t, dir, completed(t, 1, "mario ingest", "mario ingest /tmp/seed.m4a", seedArtifact(1, "sha256:1111")))

	stdout, stderr, code := runRuns(t, "--hash", "sha256:9999")
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if !strings.Contains(stdout, "no run references sha256:9999") {
		t.Errorf("stdout = %q, want the hash named as unreferenced", stdout)
	}
}

func TestRuns_RejectsArguments(t *testing.T) {
	clitest.IsolatedStore(t)

	_, stderr, code := runRuns(t, "extra")
	if code != exitInvalidInvocation {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr)
	}
	if !strings.Contains(stderr, "runs accepts no arguments") {
		t.Errorf("stderr = %q, want it to say why the invocation was rejected", stderr)
	}
}

// A pass says what started it; one recorded before the field existed says
// unknown and never manual; a run that is no pass says nothing.
func TestRuns_APassSaysWhatTriggeredIt(t *testing.T) {
	dir := clitest.IsolatedStore(t)
	triggered := completed(t, 2, "mario agent", "mario agent claude work-orchestrator")
	triggered.Trigger = domain.TriggerOnTask
	triggered.Launch = &domain.Launch{Agent: "claude", About: "work-orchestrator"}
	untriggered := completed(t, 1, "mario agent", "mario agent claude work-integrator")
	untriggered.Launch = &domain.Launch{Agent: "claude", About: "work-integrator"}
	seed(t, dir,
		untriggered,
		triggered,
		completed(t, 3, "mario transcribe", "mario transcribe /tmp/first.m4a"),
	)

	stdout, stderr, code := runRuns(t)
	if code != exitOK {
		t.Fatalf("runs exited %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	for _, want := range []string{"work-orchestrator  trigger on-task", "work-integrator  trigger unknown"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	if strings.Contains(stdout, "manual") || strings.Count(stdout, "trigger") != 2 {
		t.Errorf("stdout = %q, want only the two passes to name a trigger, neither manual", stdout)
	}
}

// The API's run history names each run as the run log does, so the page's
// rows carry the run's own identity rather than one a reader infers.
func TestTheAPIsRunsAnswerCarriesEachRunsOwnID(t *testing.T) {
	dir := clitest.IsolatedStore(t)
	seed(t, dir, completed(t, 1, "mario ingest", "mario ingest /tmp/a.m4a"), failed(t, 2, "mario ingest", "mario ingest /tmp/b.m4a", "capture_failed"))
	answer, err := apiWorker{}.Runs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	runs := answer.Data["runs"].([]runView)
	if len(runs) != 2 || runs[0].ID != string(runID(2)) || runs[1].ID != string(runID(1)) {
		t.Fatalf("runs = %+v, want each run's own id, newest first", runs)
	}
	if runs[0].Elapsed != "250ms" || runs[0].Failure != "capture_failed" {
		t.Errorf("runs[0] = %+v, want its duration and failure code as recorded", runs[0])
	}
}

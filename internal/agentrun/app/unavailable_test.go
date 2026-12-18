package app_test

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func seatMessage(t *testing.T) string { return refusal(t, "no-seat.txt") }

func refusal(t *testing.T, fixture string) string {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "agentrun-unavailable", fixture))
	if err != nil {
		t.Fatal(err)
	}
	return string(body)
}

// scriptStarter is a process per call: says[i] is what the i-th one prints
// before it exits, and took is how long it ran by the test's clock.
type scriptStarter struct {
	says   []string
	took   time.Duration
	clock  *frozen
	argvs  [][]string
	envs   [][]string
	inputs []string
}

func (f *scriptStarter) Start(_ context.Context, _ string, argv, env []string, stdin io.Reader, stdout, _ io.Writer, onDone func(error)) error {
	i := len(f.argvs)
	input, _ := io.ReadAll(stdin)
	f.argvs, f.envs, f.inputs = append(f.argvs, argv), append(f.envs, env), append(f.inputs, string(input))
	if i < len(f.says) && stdout != nil {
		_, _ = io.WriteString(stdout, f.says[i])
	}
	f.clock.at = f.clock.at.Add(f.took)
	onDone(nil)
	return nil
}

type memUnavailable struct{ marks []domain.Unavailable }

func (m *memUnavailable) Mark(_ context.Context, u domain.Unavailable) error {
	m.marks = append(m.marks, u)
	return nil
}

func (m *memUnavailable) List(context.Context) ([]domain.Unavailable, error) { return m.marks, nil }

func TestASeatlessSubscriptionIsSkippedAndTheNextLaunches(t *testing.T) {
	start := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	clock := &frozen{at: start}
	starter := &scriptStarter{says: []string{seatMessage(t)}, clock: clock, took: 2 * time.Second}
	runs, store := &fakeRuns{}, &memUnavailable{}
	svc := app.Service{
		Starter: starter, Runs: runs, Now: clock.now, Unavailable: store,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
	}
	var ended int
	err := svc.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "fix the bug", WorkDir: "/tmp/wt", OnDone: func(error) { ended++ },
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(starter.envs) != 2 || !slices.Equal(starter.envs[1], []string{"CLAUDE_CONFIG_DIR=/home/op/business"}) {
		t.Fatalf("launched under %q, want personal refused and business after it", starter.envs)
	}
	if len(runs.runs) != 1 || runs.runs[0].Credential != "business" || !strings.Contains(runs.runs[0].FellThrough, "no seat") {
		t.Fatalf("runs = %+v, want one run under business saying personal had no seat", runs.runs)
	}
	if ended != 1 {
		t.Fatalf("OnDone called %d times, want once — the refused launch was not a session", ended)
	}
	if len(store.marks) != 1 || store.marks[0].Name != "personal" || store.marks[0].Reason != domain.ReasonNoSeat ||
		!store.marks[0].Until.Equal(start.Add(2*time.Second+domain.UnavailableRest)) {
		t.Fatalf("marks = %+v, want personal with no seat for the default rest", store.marks)
	}

	// Another process reads the mark and never spends a launch on personal.
	starter2 := &scriptStarter{clock: clock}
	other := app.Service{
		Starter: starter2, Runs: &fakeRuns{}, Now: clock.now, Unavailable: store,
		Credentials: app.NewCredentials(claude("personal"), claude("business")),
	}
	if err := other.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatal(err)
	}
	if len(starter2.envs) != 1 || !slices.Equal(starter2.envs[0], []string{"CLAUDE_CONFIG_DIR=/home/op/business"}) {
		t.Fatalf("second process launched under %q, want business alone", starter2.envs)
	}
}

// A profile whose login is gone is refused before any turn, as a seatless one
// is: the launch goes to the next slot, and the profile is marked logged out.
func TestALoggedOutProfileIsSkippedAndTheNextLaunches(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 10, 16, 22, 4, 0, 0, time.UTC)}
	starter := &scriptStarter{says: []string{refusal(t, "logged-out.txt")}, clock: clock, took: 2 * time.Second}
	runs, store := &fakeRuns{}, &memUnavailable{}
	svc := app.Service{
		Starter: starter, Runs: runs, Now: clock.now, Unavailable: store,
		Credentials: app.NewCredentials(claude("mara"), claude("business")),
	}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatal(err)
	}
	if len(runs.runs) != 1 || runs.runs[0].Credential != "business" || !strings.Contains(runs.runs[0].FellThrough, "no login") {
		t.Fatalf("runs = %+v, want one run under business saying mara had no login", runs.runs)
	}
	if len(store.marks) != 1 || store.marks[0].Name != "mara" || store.marks[0].Word() != "logged out" {
		t.Fatalf("marks = %+v, want mara marked logged out", store.marks)
	}
}

// A session refused after it has been working is not re-asked: the tree has
// its edits, and a second agent over them would be two agents in one claim.
func TestASessionRefusedMidWorkIsNotHandedOn(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
	starter := &scriptStarter{says: []string{"...\n" + seatMessage(t)}, clock: clock, took: 10 * time.Minute}
	runs := &fakeRuns{}
	creds := app.NewCredentials(claude("personal"), claude("business"))
	svc := app.Service{Starter: starter, Runs: runs, Now: clock.now, Credentials: creds}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatal(err)
	}
	if len(starter.argvs) != 1 || len(runs.runs) != 1 || runs.runs[0].Credential != "personal" {
		t.Fatalf("starts = %d, runs = %+v; want one launch under personal, not re-asked", len(starter.argvs), runs.runs)
	}
	if _, out := creds.Refused(claude("personal"), clock.at); !out {
		t.Fatal("personal is not parked; the next launch would spend it again")
	}
}

func TestASeatlessResumeBecomesAFreshSessionOnTheNextSlot(t *testing.T) {
	for _, tc := range []struct {
		name  string
		known bool // the refusal was already marked before the resume
	}{{"marked before", true}, {"refused at the door", false}} {
		t.Run(tc.name, func(t *testing.T) {
			clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
			starter := &scriptStarter{clock: clock, took: time.Second}
			creds := app.NewCredentials(claude("personal"), claude("business"))
			if tc.known {
				creds.Refuse(claude("personal"), domain.Unavailable{Reason: domain.ReasonNoSeat, Until: clock.at.Add(time.Hour)})
			} else {
				starter.says = []string{seatMessage(t)}
			}
			runs := &fakeRuns{}
			svc := app.Service{Starter: starter, Runs: runs, Now: clock.now, Credentials: creds}
			var resumes []app.Resume
			err := svc.Launch(context.Background(), app.SessionRequest{
				Agent: "claude", Prompt: "the answer", FreshPrompt: "the question, and the answer", WorkDir: "/tmp/wt",
				ResumeSession: "0199-session", ResumeCredential: "personal",
				OnResume: func(r app.Resume) { resumes = append(resumes, r) },
			})
			if err != nil {
				t.Fatal(err)
			}
			last := starter.argvs[len(starter.argvs)-1]
			if slices.Contains(last, "0199-session") || starter.inputs[len(starter.inputs)-1] != "the question, and the answer" {
				t.Fatalf("argv = %q, want a fresh session handed FreshPrompt", last)
			}
			if !slices.Equal(starter.envs[len(starter.envs)-1], []string{"CLAUDE_CONFIG_DIR=/home/op/business"}) {
				t.Fatalf("env = %q, want business", starter.envs)
			}
			r := resumes[len(resumes)-1]
			if r.Resumed || r.Credential != "business" || !strings.Contains(r.FellThrough, "0199-session not resumed") {
				t.Fatalf("resume = %+v, want a fresh session under business saying why", r)
			}
			if len(runs.runs) != 1 || !strings.Contains(runs.runs[0].FellThrough, "no seat") {
				t.Fatalf("runs = %+v, want one run saying personal had no seat", runs.runs)
			}
		})
	}
}

// Every slot refused ends in one failed run, not a loop.
func TestEverySlotSeatlessEndsInOneRun(t *testing.T) {
	clock := &frozen{at: time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)}
	msg := seatMessage(t)
	starter := &scriptStarter{says: []string{msg, msg, msg}, clock: clock, took: time.Second}
	runs := &fakeRuns{}
	creds := app.NewCredentials(claude("personal"), claude("business"))
	svc := app.Service{Starter: starter, Runs: runs, Now: clock.now, Credentials: creds}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatal(err)
	}
	if len(starter.argvs) != 2 || len(runs.runs) != 1 || runs.runs[0].Credential != "business" {
		t.Fatalf("starts = %d, runs = %+v; want each slot tried once and one run", len(starter.argvs), runs.runs)
	}
	if got := creds.Available("claude", clock.at); len(got) != 0 {
		t.Fatalf("available = %v, want every slot parked", got)
	}
}

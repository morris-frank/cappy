package app_test

import (
	"bufio"
	"context"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/tail"
)

// streamStarter is a steered claude: it reads stream-json user lines from
// stdin and answers each first turn with a result line once told to, the way
// the measured CLI does, then exits when stdin closes.
type streamStarter struct {
	argv   []string
	turns  chan string
	finish chan string
	exited chan struct{}
}

func newStreamStarter() *streamStarter {
	return &streamStarter{turns: make(chan string, 8), finish: make(chan string), exited: make(chan struct{})}
}

func (s *streamStarter) Start(_ context.Context, _ string, argv, _ []string, stdin io.Reader, stdout, _ io.Writer, onDone func(error)) error {
	s.argv = argv
	go func() {
		lines := bufio.NewScanner(stdin)
		go func() {
			for lines.Scan() {
				s.turns <- lines.Text()
			}
			close(s.turns)
		}()
		result := <-s.finish
		_, _ = io.WriteString(stdout, `{"type":"assistant","message":{"content":[]}}`+"\n")
		_, _ = io.WriteString(stdout, `{"type":"result","subtype":"success","result":`+quote(result)+"}\n")
		for range s.turns {
		}
		onDone(nil)
		close(s.exited)
	}()
	return nil
}

func quote(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

func TestASteeredLaunchWritesItsPromptAndEveryLaterTurnToStdin(t *testing.T) {
	starter := newStreamStarter()
	var mu sync.Mutex
	var steer *app.Steer
	out := tail.New(4 << 10)
	err := app.Service{Starter: starter, Runs: &fakeRuns{}}.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "fix the bug", WorkDir: "/tmp/wt", Stdout: out,
		OnSteer: func(s *app.Steer) { mu.Lock(); steer = s; mu.Unlock() },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if slices.Contains(starter.argv, "fix the bug") {
		t.Errorf("argv %q carries the prompt; a steered session reads it from stdin", starter.argv)
	}
	if !slices.Contains(starter.argv, "stream-json") {
		t.Errorf("argv %q asks for no stream-json input", starter.argv)
	}
	if got, want := <-starter.turns, strings.TrimSuffix(string(domain.StreamUserMessage("fix the bug")), "\n"); got != want {
		t.Fatalf("first stdin line = %s, want %s", got, want)
	}
	mu.Lock()
	s := steer
	mu.Unlock()
	if s == nil {
		t.Fatal("OnSteer was never called for a binding that steers")
	}
	if err := s.Send("also update the docs"); err != nil {
		t.Fatalf("Send while running: %v", err)
	}
	if got := <-starter.turns; !strings.Contains(got, "also update the docs") {
		t.Fatalf("second stdin line = %s, want the steered turn", got)
	}
	starter.finish <- "done, docs too"
	<-starter.exited
	if got := out.Text(); strings.TrimSpace(got) != "done, docs too" {
		t.Errorf("output = %q, want the result's text alone, as the text output format printed", got)
	}
	if err := s.Send("late"); !errors.Is(err, app.ErrSessionOver) {
		t.Errorf("Send after the session ended = %v, want ErrSessionOver so the caller resumes instead", err)
	}
}

func TestTheResultClosesStdinSoTheSessionEnds(t *testing.T) {
	starter := newStreamStarter()
	var steer *app.Steer
	done := make(chan struct{})
	err := app.Service{Starter: starter, Runs: &fakeRuns{}}.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt",
		OnSteer: func(s *app.Steer) { steer = s },
		OnDone:  func(error) { close(done) },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	<-starter.turns
	starter.finish <- "ok"
	<-done // the fake exits only once stdin reaches EOF
	if err := steer.Send("after"); !errors.Is(err, app.ErrSessionOver) {
		t.Errorf("Send after the result = %v, want ErrSessionOver", err)
	}
}

func TestALaunchNobodySteersKeepsItsPromptAnArgument(t *testing.T) {
	starter := &fakeStarter{}
	err := app.Service{Starter: starter, Runs: &fakeRuns{}}.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "fix the bug", WorkDir: "/tmp/wt",
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if got := starter.prompt; got != "fix the bug" || slices.Contains(starter.argv, "stream-json") {
		t.Errorf("argv = %q, want the text-format launch it always was", starter.argv)
	}
}

func TestABindingThatCannotSteerIsNeverOfferedAHandle(t *testing.T) {
	called := false
	err := app.Service{Starter: &fakeStarter{}, Runs: &fakeRuns{}}.Launch(context.Background(), app.SessionRequest{
		Agent: "codex", Prompt: "x", WorkDir: "/tmp/wt",
		OnSteer: func(*app.Steer) { called = true },
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if called {
		t.Error("OnSteer was called for codex, whose binding has no stdin turns")
	}
}

package main

import (
	"bytes"
	"context"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

func TestServeTakesNoSurfaceArgument(t *testing.T) {
	// It took one until 2026-09-15, and the templates that invoke it are on
	// disk in this repository — so an argument that used to be required and is
	// now refused is exactly the kind of change that leaves a daemon crash-
	// looping under a supervisor nobody is watching. Exit 2 and the arity
	// helper's own wording, which names the command rather than a surface
	// nothing picks between any more.
	var stdout, stderr bytes.Buffer
	code := execute([]string{"watch", "telegram"}, &stdout, &stderr)

	if code != exitInvalidInvocation {
		t.Errorf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), "watch accepts no arguments") {
		t.Errorf("stderr = %q, want the arity refusal", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want a refusal on stderr only", stdout.String())
	}
}

func TestServeWithoutSlackKeysStillServesTheWorkersAPI(t *testing.T) {
	// Slack is optional: missing keys are one log line and the API still
	// answers — not the exit 4 that once left a hosted worker with no API at
	// all, restarting under a supervisor nobody was watching.
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	t.Setenv("CAPPY_SLACK_BOT_TOKEN", "")
	t.Setenv("CAPPY_SLACK_APP_TOKEN", "")
	t.Setenv("CAPPY_IAP_WORKFORCE_POOL", "")
	t.Setenv("CAPPY_IAP_AUDIENCE", "")
	t.Setenv("CAPPY_API_ADDR", "")
	t.Setenv("CAPPY_ENTRA_TENANT", "")
	t.Setenv("CAPPY_ENTRA_AUDIENCE", "")
	t.Setenv("CAPPY_API_OPERATOR", "operator@example.com")
	port := freePort(t)
	t.Setenv("CAPPY_API_PORT", port)
	// Last, because secrets.Resolve reads a .env from the working directory and
	// from $HOME, and a developer's own must not be able to answer this test.
	t.Setenv("HOME", t.TempDir())
	t.Chdir(t.TempDir())

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stdout, stderr syncBuffer
	code := make(chan int, 1)
	go func() { code <- run(ctx, []string{"watch"}, &stdout, &stderr) }()

	answered := false
	client := &http.Client{Timeout: time.Second}
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1:"+port+"/v1/events", nil)
		if err != nil {
			t.Fatal(err)
		}
		resp, err := client.Do(req)
		if err == nil {
			_ = resp.Body.Close()
			answered = true
			break
		}
		select {
		case c := <-code:
			t.Fatalf("watch returned %d before its API answered; stderr = %s", c, stderr.String())
		default:
		}
	}
	cancel()
	got := <-code

	if !answered {
		t.Fatalf("the worker's API never answered without Slack's keys; stderr = %s", stderr.String())
	}
	if got == exitDependencyUnavailable {
		t.Errorf("run(watch) = %d, want the daemon to serve on without Slack; stderr = %s", got, stderr.String())
	}
	if !strings.Contains(stderr.String(), "slack: off") {
		t.Errorf("stderr = %q, want it to say Slack is off for want of its keys", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want serve to write nothing there", stdout.String())
	}
}

// freePort is a loopback port nothing listens on, as a string.
func freePort(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	l, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return strconv.Itoa(l.Addr().(*net.TCPAddr).Port)
}

// syncBuffer is a bytes.Buffer the daemon's goroutines and the test may
// share.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func (s *syncBuffer) Len() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Len()
}

func TestServeDeclaresTheDaemonProfile(t *testing.T) {
	// runtime.Daemon has no filesystem or bucket signal to detect it by, so
	// this declaration is its only producer. Without it a deployed daemon logs
	// at Warn in a format meant for a human, into a journal no human reads.
	serve, _, err := newRootCmd().Find([]string{"watch"})
	if err != nil {
		t.Fatalf("Find(serve): %v", err)
	}
	if got := serve.Annotations[cli.ProfileAnnotation]; got != runtime.Daemon.String() {
		t.Errorf("serve declares profile %q, want %q", got, runtime.Daemon.String())
	}
}

package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// A located session is the worker's host, its directory and the resume
// command its harness takes, under the subscription its directory names.
func TestLocateAnswersTheHostTheDirectoryAndTheHarnesssResumeCommand(t *testing.T) {
	sessions := []workspacedomain.AgentSession{
		{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "abc"}, Path: "/w/r", Dir: "/w/r/sub", ConfigDir: "/w/.claude-b", Live: workspacedomain.LivenessDead},
		{Identity: agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "t1"}, Path: "/w/c"},
	}
	host := workerHost{Host: "mario-worker", Zone: "europe-west3-a", Project: "p"}
	for _, tt := range []struct{ id, dir, command string }{
		{"abc", "/w/r/sub", "CLAUDE_CONFIG_DIR='/w/.claude-b' claude --resume 'abc'"},
		{"t1", "/w/c", "codex resume 't1'"},
	} {
		a, err := locate(sessions, tt.id, host)
		if err != nil {
			t.Fatal(err)
		}
		if a.Data["dir"] != tt.dir || a.Data["command"] != tt.command || a.Data["host"] != "mario-worker" || a.Data["zone"] != "europe-west3-a" {
			t.Errorf("%s located as %v", tt.id, a.Data)
		}
	}
}

// A session the worker no longer knows is a not-found in words, and one still
// running is refused: resuming it would be a second agent.
func TestLocateRefusesAnUnknownOrRunningSession(t *testing.T) {
	running := []workspacedomain.AgentSession{{Identity: agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "abc"}, Live: workspacedomain.LivenessRunning}}
	if _, err := locate(running, "gone", workerHost{}); !errors.Is(err, surfaceapi.ErrNotFound) {
		t.Errorf("an unknown session = %v, want not found", err)
	}
	if _, err := locate(running, "abc", workerHost{}); !errors.Is(err, surfaceapi.ErrRefused) {
		t.Errorf("a running session = %v, want refused", err)
	}
}

// On GCE the host is the instance as `gcloud compute ssh` names it.
func TestHostOfReadsTheInstanceFromTheMetadataServer(t *testing.T) {
	values := map[string]string{
		"/computeMetadata/v1/":                   "",
		"/computeMetadata/v1/instance/name":      "mario-worker",
		"/computeMetadata/v1/instance/zone":      "projects/123456789012/zones/europe-west3-a",
		"/computeMetadata/v1/project/project-id": "example-project",
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		v, ok := values[r.URL.Path]
		if !ok || r.Header.Get("Metadata-Flavor") != "Google" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Metadata-Flavor", "Google")
		_, _ = w.Write([]byte(v))
	}))
	defer server.Close()
	h, err := hostOf(t.Context(), server.URL)
	if err != nil {
		t.Fatal(err)
	}
	if want := (workerHost{Host: "mario-worker", Zone: "europe-west3-a", Project: "example-project"}); h != want {
		t.Errorf("host = %+v, want %+v", h, want)
	}
}

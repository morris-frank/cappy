package domain_test

import (
	"bytes"
	"io"
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The home a launch runs in is named from the roster email: its local part,
// lowercased, every other character a hyphen, as the per-member containers were.
func TestAgentHomeIsTheOwnersFolder(t *testing.T) {
	for owner, want := range map[string]string{
		"Ada.Lovelace@Example.org": "mario-ada-lovelace",
		"bo_2@example.org":         "mario-bo-2",
		"":                         "mario-shared",
	} {
		if got := domain.AgentHome(owner); got != want {
			t.Errorf("AgentHome(%q) = %q, want %q", owner, got, want)
		}
	}
}

// The handoff is one line, and the agent's own stdin after it is left unread.
func TestAHandoffLeavesTheAgentsStdinAfterIt(t *testing.T) {
	sent := domain.Handoff{Origin: "https://github.com/o/r.git", GitHubToken: "t", Env: []string{"A=b"}}
	line, err := sent.Line()
	if err != nil {
		t.Fatal(err)
	}
	r := io.MultiReader(bytes.NewReader(line), bytes.NewReader([]byte("steer\n")))
	got, err := domain.ReadHandoff(r)
	if err != nil || !reflect.DeepEqual(got, sent) {
		t.Fatalf("ReadHandoff = %+v, %v, want %+v", got, err, sent)
	}
	if rest, _ := io.ReadAll(r); string(rest) != "steer\n" {
		t.Errorf("left %q, want the agent's own input", rest)
	}
	if _, err := domain.ReadHandoff(bytes.NewReader([]byte(`{"origin":"x"}`))); err == nil {
		t.Error("an unterminated handoff was believed")
	}
}

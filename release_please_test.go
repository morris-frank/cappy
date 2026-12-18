package cappy_test

import (
	"encoding/json"
	"os"
	"testing"
)

// TestEveryReleaseIsAMinor holds AGENTS.md's Releases rule where JSON cannot
// carry a comment: without always-bump-minor, the next `!` commit cuts a v4.0.0
// that Go cannot resolve on a module path with no /v4.
func TestEveryReleaseIsAMinor(t *testing.T) {
	b, err := os.ReadFile("release-please-config.json")
	if err != nil {
		t.Fatal(err)
	}
	var config struct {
		Packages map[string]struct {
			Versioning string `json:"versioning"`
		} `json:"packages"`
	}
	if err := json.Unmarshal(b, &config); err != nil {
		t.Fatal(err)
	}
	root, ok := config.Packages["."]
	if !ok {
		t.Fatal(`release-please-config.json has no "." package`)
	}
	if root.Versioning != "always-bump-minor" {
		t.Fatalf(`release-please-config.json's "." versioning is %q, want "always-bump-minor"`, root.Versioning)
	}
}

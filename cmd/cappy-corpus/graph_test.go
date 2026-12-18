package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

// payload reads stdout back as the console envelope plus this operation's own
// data object, which is the contract a consumer of this command has.
func payload(t *testing.T, stdout string) (map[string]any, map[string]any) {
	t.Helper()

	var envelope map[string]any
	if err := json.Unmarshal([]byte(stdout), &envelope); err != nil {
		t.Fatalf("stdout is not one JSON object: %v\n%s", err, stdout)
	}
	data, ok := envelope["data"].(map[string]any)
	if !ok {
		t.Fatalf("the envelope carries no data object: %s", stdout)
	}
	return envelope, data
}

// TestTheGroupsAreNotOperations: `cappy-corpus corpus` is not a thing cappy
// does, so it prints help and exits 0. The catalogue carries `corpus search`
// and no row called the group.
func TestTheGroupsAreNotOperations(t *testing.T) {
	for _, group := range []struct{ name, lists string }{
		{"corpus", "search"},
	} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), strings.Fields(group.name), &stdout, &stderr); code != exitOK {
			t.Fatalf("run(%s) = %d, want %d; stderr = %s", group.name, code, exitOK, stderr.String())
		}
		if !strings.Contains(stdout.String(), group.lists) {
			t.Errorf("stdout = %q, want the group's help listing %s", stdout.String(), group.lists)
		}
	}
}

// TestTheBannerNamesTheWholeCommandPath: the first nested command in this
// binary is the first chance for the banner to name a leaf and drop its parent,
// which is the failure internal/platform/cli's own test predicted before any
// command here nested.
func TestTheBannerNamesTheWholeCommandPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"capture", "pull", "teams", "--help"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("run(capture pull teams --help) = %d, want %d; stderr = %s", code, exitOK, stderr.String())
	}
	if !strings.Contains(stderr.String(), "cappy-corpus · capture pull teams") {
		t.Errorf("stderr = %q, want the full command path in the banner", stderr.String())
	}
}

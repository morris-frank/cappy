package main

import (
	"bytes"
	"strings"
	"testing"
)

// --budget prints every fact on a machine where nothing could be read, each
// unreadable one said rather than zeroed.
func TestExecute_Wave_BudgetPrintsEveryFactWhereNothingIsReadable(t *testing.T) {
	dataRoot(t, "")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"loop", "start", "batch", "--budget", "--project", t.TempDir()}, &stdout, &stderr); code != exitOK {
		t.Fatalf("--budget = %d; stderr = %s", code, stderr.String())
	}
	for _, fact := range []string{"budget=unavailable\n", "live_agents=0\n", "waves_today=0\n", "hour_local=", "launch_cap=", "open_prs=unknown\n"} {
		if !strings.Contains(stdout.String(), fact) {
			t.Errorf("--budget printed no %q:\n%s", fact, stdout.String())
		}
	}
}

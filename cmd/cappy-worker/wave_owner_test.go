package main

import (
	"context"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
)

// A lane is billed to its library task's owner, and the run it records says
// so: the launch's owner, which is not its member — nobody caused a lane from
// the API, so a tally by member alone would count it as no one's. A pass has
// no task and carries no owner, on the request or the record.
func TestALanesRunRecordCarriesItsTaskOwnerAndAPassCarriesNone(t *testing.T) {
	for name, owner := range map[string]string{"lane": "ada@example.com", "pass": ""} {
		t.Run(name, func(t *testing.T) {
			store := dataRoot(t, "")
			starter := &fakeStarter{}
			withFakeAgent(t, starter)
			agents, err := waveAgents()
			if err != nil {
				t.Fatal(err)
			}

			// The result is not the point: an owner no slot on this worker
			// pays for is refused (OwnerWaiting), and that refusal is a run
			// recorded for the owner like any other.
			_ = agents.Run(context.Background(), workloop.Launch{
				About: "implementer", Prompt: "do the thing", WorkDir: t.TempDir(), Owner: owner,
			})

			env := clitest.ReadOnlyRun(t, store)
			if env.Launch == nil {
				t.Fatal("the run recorded no launch facts")
			}
			switch got := env.Launch.Owner; {
			case owner == "" && got != nil:
				t.Errorf("a pass recorded owner %q, want none", *got)
			case owner != "" && (got == nil || *got != owner):
				t.Errorf("launch owner = %v, want %q", got, owner)
			}
			if env.Member != nil {
				t.Errorf("member = %q, want none: a lane's owner is not who caused it", *env.Member)
			}
		})
	}
}

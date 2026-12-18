package main

import (
	"fmt"
	"testing"
)

func TestScriptTurnsReadsATwoSpeakerBriefAsTurnsAndAnythingElseAsOneVoice(t *testing.T) {
	for name, tc := range map[string]struct{ script, want string }{
		"two speakers": {"Architect: Two things matter.\n\nBuilder: Which first?\n\nArchitect: The trial.\n", "[{Architect Two things matter.} {Builder Which first?} {Architect The trial.}]"},
		"one voice":    {"Two things matter.\n\nThe trial came back flat.\n", "[]"},
		"one label":    {"Note: the trial came back flat.\n", "[]"},
		"label inside": {"The trial came back flat.\n\nNext step: rerun it.\n", "[]"},
	} {
		t.Run(name, func(t *testing.T) {
			if got := fmt.Sprint(scriptTurns(tc.script)); got != tc.want {
				t.Errorf("scriptTurns() = %s, want %s", got, tc.want)
			}
		})
	}
}

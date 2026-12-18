package claudeproj_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/claudeproj"
)

func TestDirReplacesEverythingOutsideTheAllowedSet(t *testing.T) {
	got := claudeproj.Dir("/Users/operator/code/soil_ytix/mario.git")
	want := "-Users-operator-code-soil-ytix-mario-git"
	if got != want {
		t.Errorf("Dir = %q, want %q", got, want)
	}
}

func TestARootDoesNotClaimAPathThatMerelyStartsWithIt(t *testing.T) {
	if claudeproj.UnderEncoded(claudeproj.Dir("/code/mariox"), claudeproj.Dir("/code/mario")) {
		t.Error("/code/mariox was attributed to /code/mario")
	}
}

// The encoding maps a separator and a dash to the same byte, so a sibling
// whose name extends another's is genuinely indistinguishable from a
// subdirectory. Pinned rather than wished away: a caller that cannot afford
// the ambiguity has to narrow by something the path does not carry, and a test
// asserting the opposite would be asserting against the vendor's own format.
func TestASiblingWhoseNameExtendsAnothersIsNotDistinguishable(t *testing.T) {
	sibling := claudeproj.Dir("/code/mario-plugin")
	if !claudeproj.UnderEncoded(sibling, claudeproj.Dir("/code/mario-plugin")) {
		t.Error("a root did not claim its own directory")
	}
	if !claudeproj.UnderEncoded(sibling, claudeproj.Dir("/code/mario")) {
		t.Error("the ambiguity this test pins has gone; the comment at UnderEncoded needs updating")
	}
}

func TestADirectoryBeneathARootIsUnderIt(t *testing.T) {
	nested := claudeproj.Dir("/code/mario/.claude/worktrees/x")
	if !claudeproj.UnderEncoded(nested, claudeproj.Dir("/code/mario")) {
		t.Errorf("%q was not attributed to /code/mario", nested)
	}
}

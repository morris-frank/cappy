package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestNewSavedTaskKeepsThePromptVerbatimAndLabelsIt(t *testing.T) {
	prompt := "Fix the flaky launch test\n\nIt fails on CI about one run in five."
	task, err := domain.NewSavedTask("", prompt, domain.OriginUnknown, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("NewSavedTask: %v", err)
	}
	if task.Prompt != prompt {
		t.Fatalf("prompt = %q, want it stored verbatim", task.Prompt)
	}
	if task.Title != "Fix the flaky launch test" {
		t.Fatalf("title = %q, want the prompt's first line", task.Title)
	}
	if task.ID != "fix-the-flaky-launch-test" {
		t.Fatalf("id = %q, want a slug of the title", task.ID)
	}
}

func TestASavedTaskWithoutAPromptIsRefused(t *testing.T) {
	if _, err := domain.NewSavedTask("a title", "   ", domain.OriginUnknown, time.Unix(0, 0)); err == nil {
		t.Fatal("expected an error: a saved task with no prompt would list as runnable work that has nothing to run")
	}
}

// A member rides on the origin's surface, and an origin recorded before
// members were still reads as that surface with nobody named.
func TestAnOriginRecordsWhichMemberWroteItDown(t *testing.T) {
	by := domain.OriginTelegram.By("42")
	if by != "telegram:42" || by.Surface() != domain.OriginTelegram || by.Member() != "42" {
		t.Errorf("By(42) = %q, surface %q, member %q", by, by.Surface(), by.Member())
	}
	if again := by.By("7"); again != "telegram:7" {
		t.Errorf("re-recording a member = %q, want telegram:7", again)
	}
	if old := domain.OriginTelegram; old.Surface() != old || old.Member() != "" || old.By("") != old {
		t.Errorf("a memberless origin reads as %q, member %q", old.Surface(), old.Member())
	}
}

package savedtask_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

func TestASavedTaskIsDoneOnceAndByOnePullRequest(t *testing.T) {
	created := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	task, err := savedtask.New("", "# Rerun the CI matrix\nall of it", savedtask.OriginTelegram.By("42"), created)
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != "rerun-the-ci-matrix" || task.Title != "Rerun the CI matrix" || task.IsDone() {
		t.Fatalf("task = %+v, want an undone task labelled from its first line", task)
	}
	if task.Origin.Surface() != savedtask.OriginTelegram || task.Origin.Member() != "42" {
		t.Fatalf("origin = %q, want telegram's member 42", task.Origin)
	}

	if _, _, err := task.MarkDone("42", created); !errors.Is(err, savedtask.ErrNotAPullRequestURL) {
		t.Fatalf("err = %v, want ErrNotAPullRequestURL", err)
	}
	pr := "https://github.com/morris-frank/cappy/pull/1"
	done, changed, err := task.MarkDone(pr, created.Add(time.Hour))
	if err != nil || !changed || !done.IsDone() || !done.Done.Equal(created.Add(time.Hour)) {
		t.Fatalf("MarkDone = %+v, %v, %v; want done at the hour by %s", done, changed, err, pr)
	}
	if again, changed, err := done.MarkDone(pr, created.Add(2*time.Hour)); err != nil || changed || !again.Done.Equal(done.Done) {
		t.Fatalf("re-mark = %+v, %v, %v; want a no-op keeping the first time", again, changed, err)
	}
	if _, _, err := done.MarkDone(pr+"0", created); !errors.Is(err, savedtask.ErrDoneByAnotherPullRequest) {
		t.Fatalf("err = %v, want ErrDoneByAnotherPullRequest", err)
	}
}

func TestASavedTaskIsItsMembersUnlessShared(t *testing.T) {
	for _, c := range []struct {
		task savedtask.Task
		want string
	}{
		{savedtask.Task{Origin: savedtask.OriginAPI.By("a@example.com")}, "a@example.com"},
		{savedtask.Task{Origin: savedtask.OriginAPI.By("a@example.com"), Shared: true}, ""},
		{savedtask.Task{Origin: savedtask.OriginTelegram.By("42")}, "42"},
		{savedtask.Task{Origin: savedtask.OriginTerminal}, ""},
	} {
		if got := c.task.Owner(); got != c.want {
			t.Errorf("Owner of %q shared %v = %q, want %q", c.task.Origin, c.task.Shared, got, c.want)
		}
	}
}

// An idle task is wanted only once nobody wants anything else, so it never
// counts as demand; a done one counts as nothing either way.
func TestAnIdleOrDoneTaskIsNotDemand(t *testing.T) {
	for _, c := range []struct {
		task savedtask.Task
		want bool
	}{
		{savedtask.Task{}, true},
		{savedtask.Task{Review: true}, true},
		{savedtask.Task{Idle: true}, false},
		{savedtask.Task{PullRequest: "https://github.com/morris-frank/cappy/pull/1"}, false},
	} {
		if got := c.task.Demands(); got != c.want {
			t.Errorf("Demands of idle %v, review %v, done %v = %v, want %v",
				c.task.Idle, c.task.Review, c.task.IsDone(), got, c.want)
		}
	}
}

func TestSlugIDStaysSafeAsAFilenameAndACallbackPayload(t *testing.T) {
	id := savedtask.SlugID("  Fix /etc/passwd & the ../ path handling!!  ")
	if strings.ContainsAny(id, "/. &!") {
		t.Fatalf("id = %q, want no path or punctuation characters", id)
	}
	if strings.HasPrefix(id, "-") || strings.HasSuffix(id, "-") {
		t.Fatalf("id = %q, want no leading or trailing hyphen", id)
	}
	long := savedtask.SlugID(strings.Repeat("word ", 40))
	if len(long) > savedtask.IDMaxLen {
		t.Fatalf("id length = %d, want at most %d so it fits a callback payload", len(long), savedtask.IDMaxLen)
	}
}

package app_test

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/teamvault/app"
)

var at = time.Date(2026, 10, 4, 15, 4, 0, 0, time.UTC)

func TestMergeTakesEachSideWhereOnlyItChanged(t *testing.T) {
	base := app.Tree{"a.md": "1", "b.md": "1", "c.md": "1", "gone.md": "1"}
	local := app.Tree{"a.md": "2", "b.md": "1", "c.md": "1", "new.md": "1"}
	remote := app.Tree{"a.md": "1", "b.md": "3", "c.md": "1", "gone.md": "1", "theirs.md": "9"}
	m := app.Merge(base, local, remote, at)
	want := app.Tree{"a.md": "2", "b.md": "3", "c.md": "1", "new.md": "1", "theirs.md": "9"}
	if !maps(m.Files, want) || len(m.Copies) != 0 {
		t.Fatalf("merged %v copies %v, want %v and none", m.Files, m.Copies, want)
	}
}

func TestAConflictKeepsTheRemoteAtThePathAndTheLocalBesideIt(t *testing.T) {
	base := app.Tree{"notes/plan.md": "1", "x.md": "1"}
	local := app.Tree{"notes/plan.md": "2"}
	remote := app.Tree{"notes/plan.md": "3", "x.md": "4"}
	m := app.Merge(base, local, remote, at)
	want := app.Tree{
		"notes/plan.md":                       "3",
		"notes/plan (conflict 2026-10-04).md": "2",
		// Deleted here, edited there: the remote's version stands and
		// there is no local one to keep.
		"x.md": "4",
	}
	if !maps(m.Files, want) {
		t.Fatalf("merged %v, want %v", m.Files, want)
	}
	if !slices.Equal(m.Copies, []string{"notes/plan (conflict 2026-10-04).md"}) {
		t.Fatalf("copies %v", m.Copies)
	}
}

func TestADeletionThereOfAnEditHereKeepsTheEditAsACopy(t *testing.T) {
	m := app.Merge(app.Tree{"a.md": "1"}, app.Tree{"a.md": "2"}, app.Tree{}, at)
	if !maps(m.Files, app.Tree{"a (conflict 2026-10-04).md": "2"}) {
		t.Fatalf("merged %v", m.Files)
	}
}

func TestASecondConflictTheSameDayIsNumbered(t *testing.T) {
	base := app.Tree{"a.md": "1", "a (conflict 2026-10-04).md": "0"}
	m := app.Merge(base, app.Tree{"a.md": "2", "a (conflict 2026-10-04).md": "0"}, app.Tree{"a.md": "3", "a (conflict 2026-10-04).md": "0"}, at)
	if m.Files["a (conflict 2026-10-04 2).md"] != "2" {
		t.Fatalf("merged %v", m.Files)
	}
}

func TestConflictCopiesAreFoundByName(t *testing.T) {
	got := app.ConflictCopies([]string{"a.md", "b (conflict 2026-10-04).md", "c/d (conflict 2026-01-02 3).md", "e (conflict).md"})
	if !slices.Equal(got, []string{"b (conflict 2026-10-04).md", "c/d (conflict 2026-01-02 3).md"}) {
		t.Fatalf("copies %v", got)
	}
}

func TestADeskIsReadBackFromItsMessage(t *testing.T) {
	desk, ok := app.DeskOf(app.Message("studio"))
	if !ok || desk != "studio" {
		t.Fatalf("desk %q %v", desk, ok)
	}
	if _, ok := app.DeskOf("a hand-written commit"); ok {
		t.Fatal("a message cappy did not write names a desk")
	}
}

func TestSyncCommitsPullsAndPushes(t *testing.T) {
	c := &fakeCheckout{committed: true, pulled: app.Pulled{Arrived: []app.Arrival{
		{Author: "ada@acme.example", Message: app.Message("laptop")},
		{Author: "ada@acme.example", Message: app.Message("studio")},
		{Author: "bob@acme.example", Message: app.Message("bobs")},
	}}}
	out, err := app.Sync(context.Background(), c, app.Identity{Email: "Ada@acme.example", Desk: "studio"}, at)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.calls, []string{"commit", "pull", "push"}) {
		t.Fatalf("calls %v", c.calls)
	}
	if !out.Committed || !out.Pushed || !slices.Equal(out.OtherDesks, []string{"laptop"}) {
		t.Fatalf("outcome %+v", out)
	}
}

func TestSyncPullsAgainWhenThePushWasBehind(t *testing.T) {
	c := &fakeCheckout{pushErrs: []error{app.ErrBehind}}
	if _, err := app.Sync(context.Background(), c, app.Identity{}, at); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.calls, []string{"commit", "pull", "push", "pull", "push"}) {
		t.Fatalf("calls %v", c.calls)
	}
}

func TestSettleIsDueOnlyOnceTheTreeHoldsStill(t *testing.T) {
	s := app.Settle{Quiet: 3 * time.Second}
	t0 := at
	if s.Due("a", t0) {
		t.Fatal("the first look is the baseline")
	}
	if s.Due("b", t0.Add(time.Second)) || s.Due("c", t0.Add(2*time.Second)) || s.Due("c", t0.Add(4*time.Second)) {
		t.Fatal("due while still changing")
	}
	if !s.Due("c", t0.Add(5*time.Second)) {
		t.Fatal("not due once quiet")
	}
	if s.Due("c", t0.Add(9*time.Second)) {
		t.Fatal("due twice for one change")
	}
	s.Seen("pulled")
	if s.Due("pulled", t0.Add(20*time.Second)) {
		t.Fatal("a tree the sync wrote is due")
	}
}

type fakeCheckout struct {
	committed bool
	pulled    app.Pulled
	pushErrs  []error
	calls     []string
}

func (f *fakeCheckout) Commit(context.Context, string, time.Time) (bool, error) {
	f.calls = append(f.calls, "commit")
	return f.committed, nil
}

func (f *fakeCheckout) Pull(context.Context, time.Time) (app.Pulled, error) {
	f.calls = append(f.calls, "pull")
	return f.pulled, nil
}

func (f *fakeCheckout) Push(context.Context) (bool, error) {
	f.calls = append(f.calls, "push")
	if len(f.pushErrs) > 0 {
		err := f.pushErrs[0]
		f.pushErrs = f.pushErrs[1:]
		return false, err
	}
	return true, nil
}

func maps(a, b app.Tree) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

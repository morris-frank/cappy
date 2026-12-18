package app_test

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// fakeProjection is an in-memory ProjectionStore whose one transaction notes
// every call in order and can fail the nth.
type fakeProjection struct {
	app.ProjectionStore
	documents map[string]domain.StoredMeeting
	states    map[string]app.ProjectedState
	reasons   map[string]string
	held      []domain.Override

	writes    int
	calls     []string
	marked    []string
	enqueued  []app.SearchChange
	written   map[string]string
	removed   []string
	overrides map[string]string
	closed    []int64
	failAt    int // the 1-based call that fails; 0 fails none
}

var errTx = errors.New("tx failed")

func newProjection(documents ...domain.StoredMeeting) *fakeProjection {
	f := &fakeProjection{documents: map[string]domain.StoredMeeting{}, states: map[string]app.ProjectedState{}, reasons: map[string]string{}}
	for _, document := range documents {
		f.documents[document.Hash] = document
	}
	return f
}

func (f *fakeProjection) Write(ctx context.Context, fn func(context.Context, app.ProjectionTx) error) error {
	f.writes++
	return fn(ctx, projectionTx{f})
}

type projectionTx struct{ f *fakeProjection }

func (t projectionTx) call(name string) error {
	t.f.calls = append(t.f.calls, name)
	if len(t.f.calls) == t.f.failAt {
		return fmt.Errorf("%s: %w", name, errTx)
	}
	return nil
}

func (t projectionTx) Overrides(context.Context) ([]domain.Override, error) {
	return slices.Clone(t.f.held), t.call("Overrides")
}

func (t projectionTx) SetOverrides(_ context.Context, held []domain.Override) error {
	t.f.held = slices.Clone(held)
	return t.call("SetOverrides")
}

func (t projectionTx) Sharing(_ context.Context, captures []string) ([]string, error) {
	var out []string
	for hash, document := range t.f.documents {
		if slices.ContainsFunc(document.Meeting.Parts, func(p domain.Part) bool { return slices.Contains(captures, p.ContentHash) }) {
			out = append(out, hash)
		}
	}
	slices.Sort(out)
	return out, t.call("Sharing")
}

func (t projectionTx) Naming(_ context.Context, overrides []string) ([]string, error) {
	var out []string
	for hash, document := range t.f.documents {
		if slices.ContainsFunc(document.Meeting.Overrides, func(o domain.AppliedOverride) bool { return slices.Contains(overrides, o.Hash) }) {
			out = append(out, hash)
		}
	}
	slices.Sort(out)
	return out, t.call("Naming")
}

func (t projectionTx) Documents(_ context.Context, hashes []string) ([]domain.StoredMeeting, error) {
	var out []domain.StoredMeeting
	for _, hash := range hashes {
		if document, ok := t.f.documents[hash]; ok {
			out = append(out, document)
		}
	}
	return out, t.call("Documents")
}

func (t projectionTx) Put(_ context.Context, documents []domain.StoredMeeting) error {
	for _, document := range documents {
		t.f.documents[document.Hash] = document
	}
	return t.call("Put")
}

func (t projectionTx) Remove(_ context.Context, hashes []string) error {
	for _, hash := range hashes {
		delete(t.f.documents, hash)
		delete(t.f.states, hash)
	}
	return t.call("Remove")
}

func (t projectionTx) Mark(_ context.Context, states []app.DocumentState) error {
	for _, state := range states {
		t.f.states[state.Hash], t.f.reasons[state.Hash] = state.State, state.Reason
		t.f.marked = append(t.f.marked, state.Hash)
	}
	return t.call("Mark")
}

func (t projectionTx) Close(_ context.Context, pending []int64) error {
	t.f.closed = append(t.f.closed, pending...)
	return t.call("Close")
}

func (t projectionTx) States(_ context.Context, hashes []string) (map[string]app.ProjectedState, error) {
	out := map[string]app.ProjectedState{}
	for _, hash := range hashes {
		if state, ok := t.f.states[hash]; ok {
			out[hash] = state
		}
	}
	return out, t.call("States")
}

func (t projectionTx) Enqueue(_ context.Context, changes []app.SearchChange) error {
	t.f.enqueued = append(t.f.enqueued, changes...)
	return t.call("Enqueue")
}

func (t projectionTx) Record(_ context.Context, written map[string]string, removed []string, overrides map[string]string) error {
	t.f.written, t.f.removed, t.f.overrides = written, removed, overrides
	return t.call("Record")
}

func (t projectionTx) Reset(context.Context) error         { return t.call("Reset") }
func (t projectionTx) Replayed(context.Context, int) error { return t.call("Replayed") }

func stored(hash string, captures ...string) domain.StoredMeeting {
	document := domain.StoredMeeting{Hash: hash, Version: 1, Meeting: domain.Meeting{Date: "2026-11-01"}}
	for _, capture := range captures {
		document.Meeting.Parts = append(document.Meeting.Parts, domain.Part{IntakeID: "intake-" + capture, ContentHash: capture})
	}
	return document
}

// writeChange is a write superseding a, removing r and leaving u alone: b
// covers a's capture and one more, and d shares r's capture.
func writeChange() (*fakeProjection, app.ProjectionChange) {
	f := newProjection(stored("a", "c1"), stored("r", "c3"), stored("d", "c3", "c4"), stored("u", "c9"))
	for _, hash := range []string{"a", "r", "d", "u"} {
		f.states[hash] = app.StateCurrent
	}
	return f, app.ProjectionChange{
		Written: []domain.StoredMeeting{stored("b", "c1", "c2")},
		Removed: []string{"r"},
		Pending: []int64{7},
		Digests: map[string]string{"b": "digest-b"},
	}
}

func TestApplyRestatesWhatAWriteCanHaveChanged(t *testing.T) {
	f, change := writeChange()
	if err := app.NewProjected(f).Apply(context.Background(), change); err != nil {
		t.Fatal(err)
	}
	if f.writes != 1 {
		t.Fatalf("writes = %d, want one transaction", f.writes)
	}
	wantCalls := []string{
		"Overrides", "Documents", "Naming", "States", "Remove", "Put", "SetOverrides", "Sharing",
		"Documents", "Sharing", "States", "Documents", "Sharing", "Documents", "Mark", "States",
		"Enqueue", "Record", "Close",
	}
	if !slices.Equal(f.calls, wantCalls) {
		t.Fatalf("calls = %v, want %v", f.calls, wantCalls)
	}
	if marked := slices.Sorted(slices.Values(f.marked)); !slices.Equal(marked, []string{"a", "b", "d"}) {
		t.Fatalf("marked = %v, want the written b, a sharing its capture and d sharing the removed r's; never r or u", marked)
	}
	want := map[string]app.ProjectedState{"a": app.StateDisplaced, "b": app.StateCurrent, "d": app.StateCurrent, "u": app.StateCurrent}
	if !maps.Equal(f.states, want) {
		t.Fatalf("states = %v, want %v", f.states, want)
	}
	wantChanges := []app.SearchChange{
		{Locator: "r", Class: app.ClassMeeting, Op: app.OpDelete},
		{Locator: "a", Class: app.ClassMeeting, Op: app.OpDelete},
		{Locator: "b", Class: app.ClassMeeting, Op: app.OpUpsert},
	}
	if !slices.Equal(f.enqueued, wantChanges) {
		t.Fatalf("enqueued = %v, want %v", f.enqueued, wantChanges)
	}
	if !maps.Equal(f.written, map[string]string{"b": "digest-b"}) || !slices.Equal(f.removed, []string{"r"}) || len(f.overrides) != 0 {
		t.Fatalf("recorded written %v, removed %v, overrides %v", f.written, f.removed, f.overrides)
	}
	if !slices.Equal(f.closed, []int64{7}) {
		t.Fatalf("closed = %v, want [7]", f.closed)
	}
}

func TestApplyRestatesWhatAnOverrideChangeNamesOrExcludes(t *testing.T) {
	prefer := domain.Override{Hash: "o-prefer", Kind: domain.OverridePrefer, Anchors: []string{"c8"}}
	withdraw := domain.Override{Hash: "o-withdraw", Kind: domain.OverrideWithdraw, Revokes: "o-prefer"}
	exclude := domain.Override{Hash: "o-exclude", Kind: domain.OverrideExclude, Anchors: []string{"c5"}, Reason: "not a meeting"}
	named := stored("n", "c8")
	named.Meeting.Overrides = []domain.AppliedOverride{prefer.Applied()}
	f := newProjection(stored("e", "c5"), named, stored("u", "c9"))
	f.held = []domain.Override{prefer}
	for _, hash := range []string{"e", "n", "u"} {
		f.states[hash] = app.StateCurrent
	}
	change := app.ProjectionChange{
		Overrides: []domain.Override{prefer, withdraw, exclude},
		Digests:   map[string]string{"o-prefer": "digest-prefer"},
	}
	if err := app.NewProjected(f).Apply(context.Background(), change); err != nil {
		t.Fatal(err)
	}
	if marked := slices.Sorted(slices.Values(f.marked)); !slices.Equal(marked, []string{"e", "n"}) {
		t.Fatalf("marked = %v, want e (the exclude's anchor) and n (naming the withdrawn prefer)", marked)
	}
	if f.states["e"] != app.StateExcluded || f.reasons["e"] != "not a meeting" || f.states["n"] != app.StateCurrent {
		t.Fatalf("states = %v, reasons = %v", f.states, f.reasons)
	}
	if want := []app.SearchChange{{Locator: "e", Class: app.ClassMeeting, Op: app.OpDelete}}; !slices.Equal(f.enqueued, want) {
		t.Fatalf("enqueued = %v, want %v", f.enqueued, want)
	}
	wantOverrides := map[string]string{"o-prefer": "digest-prefer", "o-withdraw": "", "o-exclude": ""}
	if !maps.Equal(f.overrides, wantOverrides) || len(f.written) != 0 || len(f.removed) != 0 {
		t.Fatalf("recorded written %v, removed %v, overrides %v", f.written, f.removed, f.overrides)
	}
	if !slices.Equal(overrideHashesOf(f.held), overrideHashesOf(change.Overrides)) {
		t.Fatalf("held = %v, want %v", f.held, change.Overrides)
	}
}

func TestApplyReturnsEveryTxError(t *testing.T) {
	probe, change := writeChange()
	if err := app.NewProjected(probe).Apply(context.Background(), change); err != nil {
		t.Fatal(err)
	}
	for n := 1; n <= len(probe.calls); n++ {
		f, change := writeChange()
		f.failAt = n
		err := app.NewProjected(f).Apply(context.Background(), change)
		if !errors.Is(err, errTx) {
			t.Fatalf("call %d (%s) failing: err = %v, want it returned", n, probe.calls[n-1], err)
		}
		if len(f.calls) != n {
			t.Fatalf("call %d (%s) failing: went on to %v", n, probe.calls[n-1], f.calls[n:])
		}
	}
}

func overrideHashesOf(overrides []domain.Override) []string {
	out := make([]string, 0, len(overrides))
	for _, override := range overrides {
		out = append(out, override.Hash)
	}
	return out
}

package pgprojection_test

import (
	"context"
	"maps"
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// A rebuild replays beside the active projection, which keeps taking writes
// meanwhile, catches the shadow up on them, and cuts over: the active ends
// as a replay of the whole bucket would, a stale row repaired, and the
// index is owed the repair.
func TestARebuildReplaysBesideTheActiveProjectionAndCatchesUp(t *testing.T) {
	stored, held := fixtures(t)
	ctx := context.Background()
	_, pool := fresh(t)
	active := pgprojection.New(pool)
	projected := meetingapp.NewProjected(active)
	for _, document := range stored[1:] {
		if err := projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{document}, Overrides: held}); err != nil {
			t.Fatal(err)
		}
	}
	sink := &index{held: map[string]bool{}}
	drainAll(t, projected, sink)
	// What a replay corrects: a row the active projection holds wrong.
	stale := slices.Sorted(maps.Keys(current(t, pool)))[0]
	if _, err := pool.Exec(ctx, "UPDATE meeting_document SET state = 'excluded' WHERE hash = $1", stale); err != nil {
		t.Fatal(err)
	}

	bucket := map[string]domain.StoredMeeting{}
	listed := meetingapp.Objects{Documents: map[string]string{}, Overrides: map[string]string{}}
	for _, document := range stored {
		bucket[document.Hash], listed.Documents[document.Hash] = document, "d-"+document.Hash
	}
	for _, o := range held {
		listed.Overrides[o.Hash] = "d-" + o.Hash
	}
	late := stored[0]
	err := active.Rebuild(ctx, func(ctx context.Context, shadow *pgprojection.Store) error {
		inShadow := meetingapp.NewProjected(shadow)
		if err := inShadow.Replay(ctx, stored[1:], held, nil); err != nil {
			return err
		}
		// An arrival lands on the active projection mid-rebuild, inside a
		// shadow write: the two never share a write lock.
		if err := shadow.Write(ctx, func(context.Context, meetingapp.ProjectionTx) error {
			return projected.Apply(ctx, meetingapp.ProjectionChange{Written: []domain.StoredMeeting{late}, Overrides: held})
		}); err != nil {
			return err
		}
		_, err := inShadow.Reconcile(ctx, listed, func(context.Context) ([]domain.Override, error) { return held, nil },
			func(_ context.Context, hash string) (domain.StoredMeeting, bool, error) {
				document, ok := bucket[hash]
				return document, ok, nil
			})
		return err
	})
	if err != nil {
		t.Fatal(err)
	}

	_, replayedPool := fresh(t)
	if err := meetingapp.NewProjected(pgprojection.New(replayedPool)).Replay(ctx, stored, held, nil); err != nil {
		t.Fatal(err)
	}
	if got, want := states(t, pool), states(t, replayedPool); !maps.Equal(got, want) {
		t.Errorf("after the rebuild the states are\n%v\na replay of the bucket's are\n%v", got, want)
	}
	before := len(sink.calls)
	drainAll(t, projected, sink)
	if want := current(t, pool); !maps.Equal(sink.held, want) {
		t.Errorf("the index holds %v, the projection's current documents are %v", slices.Sorted(maps.Keys(sink.held)), slices.Sorted(maps.Keys(want)))
	}
	if calls := sink.calls[before:]; !slices.Contains(calls, "upsert meeting "+stale) {
		t.Errorf("after the rebuild the index was sent %v; want the repaired %s", calls, stale)
	}
	var shadows int
	if err := pool.QueryRow(ctx, "SELECT count(*) FROM information_schema.schemata WHERE schema_name = $1", pgprojection.ShadowSchema).Scan(&shadows); err != nil || shadows != 0 {
		t.Errorf("the shadow schema is left (%d, %v)", shadows, err)
	}
}

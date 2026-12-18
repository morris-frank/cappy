package adapter_test

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestAMarkReadsBackAndALaterOneReplacesIt(t *testing.T) {
	ctx := context.Background()
	store := adapter.Unavailable{Dir: t.TempDir() + "/unavailable"}
	if got, err := store.List(ctx); err != nil || got != nil {
		t.Fatalf("List on nothing = %v, %v; want no marks", got, err)
	}
	at := time.Date(2026, 9, 26, 9, 30, 0, 0, time.UTC)
	first := domain.Unavailable{Name: "personal", Reason: domain.ReasonNoSeat, Until: at}
	later := domain.Unavailable{Name: "personal", Reason: domain.ReasonSpendLimit, Until: at.Add(time.Hour)}
	for _, u := range []domain.Unavailable{first, later} {
		if err := store.Mark(ctx, u); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.List(ctx)
	if err != nil || !reflect.DeepEqual(got, []domain.Unavailable{later}) {
		t.Fatalf("List = %+v, %v; want the later mark alone", got, err)
	}
	if err := store.Mark(ctx, domain.Unavailable{Name: "../x", Until: at}); err == nil {
		t.Fatal("a name with a path in it was accepted")
	}
}

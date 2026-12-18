package adapter_test

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The ledger keeps who started and when, and reads whether each still runs
// from the kernel, never from the file.
func TestTheLedgerRoundTripsAndReadsLivenessFromTheKernel(t *testing.T) {
	ctx := context.Background()
	ledger := adapter.FlightFile{Dir: t.TempDir()}
	if flights, err := ledger.Flights(ctx); err != nil || len(flights) != 0 {
		t.Fatalf("no ledger: %v, %v", flights, err)
	}
	at := time.Unix(1790000000, 0)
	written := []domain.Flight{
		{Branch: "feat/a", Lane: "J", PID: os.Getpid(), At: at},
		{Branch: "feat/b", Lane: "J", PID: 1 << 30, At: at, Live: true},
	}
	if err := ledger.Replace(ctx, written); err != nil {
		t.Fatal(err)
	}
	flights, err := ledger.Flights(ctx)
	if err != nil || len(flights) != 2 {
		t.Fatalf("flights = %v, %v", flights, err)
	}
	if !flights[0].Live || flights[1].Live {
		t.Errorf("live = %v, %v; want this process running and the unused pid not", flights[0].Live, flights[1].Live)
	}
	if flights[0].Branch != "feat/a" || flights[0].Lane != "J" || !flights[0].At.Equal(at) {
		t.Errorf("flight = %+v", flights[0])
	}
}

func TestALedgerLineItCannotReadIsAnErrorAndNotADroppedFlight(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "running"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "running", "flights"), []byte("12 feat/a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := (adapter.FlightFile{Dir: dir}).Flights(context.Background()); err == nil {
		t.Fatal("a torn line read as no flight")
	}
}

// Both of the board's slot readings round-trip, and absent is the zero one.
func TestTheSlotReadingsRoundTrip(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	slots, ledger := adapter.SlotFile{Dir: dir}, adapter.FlightFile{Dir: dir}
	if s, err := slots.Slots(ctx); err != nil || s.Idle != domain.IdleUnknown {
		t.Fatalf("absent slots = %+v, %v; want unknown", s, err)
	}
	at := time.Unix(1790000000, 0)
	if err := slots.RecordSlots(ctx, domain.Slots{Idle: domain.IdleHeld, Running: 1, Until: at, Detail: "away", At: at}); err != nil {
		t.Fatal(err)
	}
	if s, err := slots.Slots(ctx); err != nil || s.Idle != domain.IdleHeld || s.Detail != "away" || !s.Until.Equal(at) {
		t.Errorf("slots = %+v, %v", s, err)
	}
	if err := ledger.Refilled(ctx, domain.Refilled{At: at, Cap: 8, Started: 1, Left: map[domain.Left]int{domain.LeftHeld: 3}}); err != nil {
		t.Fatal(err)
	}
	if r, err := ledger.LastRefill(ctx); err != nil || r.Cap != 8 || r.Left[domain.LeftHeld] != 3 {
		t.Errorf("refill = %+v, %v", r, err)
	}
}

// A refill names each lane an exit waits in, and an integrator started runs
// to its end without the supervisor waiting on it.
func TestARefillNamesTheWaitingLanesAndAStartedPassEndsOnItsChannel(t *testing.T) {
	var out bytes.Buffer
	steps := adapter.LoopSteps{Binary: "/bin/echo", Project: t.TempDir(), RefillArgs: []string{"start", "batch", "--refill"}, Stdout: &out}
	if err := steps.Refill(context.Background(), []string{"A", "B"}); err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(out.String()); got != "loop start batch --refill --waiting A --waiting B" {
		t.Errorf("refill ran %q", got)
	}
	if err := <-steps.Start(context.Background(), domain.PassIntegrator); err != nil {
		t.Errorf("the started pass ended with %v", err)
	}
}

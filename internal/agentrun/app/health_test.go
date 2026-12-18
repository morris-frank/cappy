package app_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

type stubQueue struct {
	err   error
	calls int
}

func (s *stubQueue) Init() error {
	s.calls++
	return s.err
}

func TestReachabilityNamesBothPathsAfterProvingTheQueueCanBeWritten(t *testing.T) {
	queue := &stubQueue{}

	got, err := app.CheckReachability("/srv/agent/data", "/srv/agent/data/queue", queue)
	if err != nil {
		t.Fatalf("CheckReachability() = %v", err)
	}
	if got.DataDir != "/srv/agent/data" || got.QueueDir != "/srv/agent/data/queue" {
		t.Errorf("Reachability = %+v, want both paths an operator can look at", got)
	}
	if queue.calls != 1 {
		t.Errorf("the queue was initialised %d times, want the check to actually probe it", queue.calls)
	}
}

func TestAnUnwritableQueueIsReportedRatherThanCalledHealthy(t *testing.T) {
	// The failure this exists for: a data root that resolved somewhere the
	// process cannot write, which every later launch would otherwise have
	// discovered one task at a time.
	denied := errors.New("permission denied")

	_, err := app.CheckReachability("/srv/agent/data", "/srv/agent/data/queue", &stubQueue{err: denied})
	if err == nil {
		t.Fatal("CheckReachability() succeeded with a queue that cannot be created")
	}
	if !errors.Is(err, denied) {
		t.Errorf("error %q does not wrap the queue's own failure", err)
	}
	if !strings.Contains(err.Error(), "queue unavailable") {
		t.Errorf("error = %q, want it to name which of the two paths failed", err)
	}
}

func TestAnUnresolvedDataDirIsRefusedBeforeAnythingIsCreated(t *testing.T) {
	queue := &stubQueue{}

	if _, err := app.CheckReachability("", "/queue", queue); err == nil {
		t.Fatal("CheckReachability() succeeded with no data directory")
	}
	if queue.calls != 0 {
		t.Error("the queue was initialised for an unresolved data root")
	}
}

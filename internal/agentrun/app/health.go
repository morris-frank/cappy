package app

import "fmt"

// Reachability is what a `doctor` answer carries: the on-disk state an agent
// launch needs before anything can be queued, named so an operator can look
// at it. Two paths, because those are the two things that were ever wrong —
// a data root that resolved somewhere unexpected, and a queue that could not
// be created inside it.
type Reachability struct {
	// DataDir is the resolved data root.
	DataDir string
	// QueueDir is the queue inside it, the directory every launch writes a
	// task file into before it starts anything.
	QueueDir string
}

// QueueInitializer is the port CheckReachability proves: a queue whose
// directories can be created is a queue a launch can write to. It is the
// on-disk queue's own idempotent Init, declared here beside its consumer.
type QueueInitializer interface {
	Init() error
}

// CheckReachability reports whether this host is ready to run a task.
//
// It answers by creating the queue rather than by looking at it: writability
// is the only property a launch actually depends on, and `os.Stat` says
// nothing about it. That is why this is a write — an absent queue is created,
// an unwritable one is reported — and why the port it proves is the queue's
// own idempotent Init, so a second run against a healthy host changes nothing.
//
// It lives here rather than in a composition root so that no surface can mean
// something of its own by "ready": binding `doctor` a second time is another
// call to this function, never a second definition of the check.
func CheckReachability(dataDir, queueDir string, queue QueueInitializer) (Reachability, error) {
	if dataDir == "" {
		return Reachability{}, fmt.Errorf("agentrun: no data directory resolved")
	}
	if queue == nil {
		return Reachability{}, fmt.Errorf("agentrun: no queue to check")
	}
	if err := queue.Init(); err != nil {
		return Reachability{}, fmt.Errorf("agentrun: queue unavailable: %w", err)
	}
	return Reachability{DataDir: dataDir, QueueDir: queueDir}, nil
}

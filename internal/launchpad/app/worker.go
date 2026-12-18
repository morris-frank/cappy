package app

// WorkerReach is whether the worker a desk sends to answered the last time it was
// asked. The zero value is unknown: nothing was asked yet, which is never
// drawn as either answer.
type WorkerReach int

const (
	ReachUnknown WorkerReach = iota
	ReachAnswering
	ReachSilent
)

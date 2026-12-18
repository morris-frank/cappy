// Package progress carries what a long-running operation says about itself
// while it runs, in a vocabulary that belongs neither to the operation nor to
// whatever renders it.
//
// It exists because three ports of exactly this shape had grown independently —
// a transcription's lifecycle, the Teams sweep, the OneDrive sweep — and the
// last two were identical in everything but the package their parameter types
// came from. That difference alone cost the composition root a wrapper type,
// because one method name cannot carry two signatures, and it meant a second
// sweep over the same accounts could not report to the same reporter without
// one. Saying "this is how far along I am" is a technical capability rather
// than a capability of any one context, so it lives here and every context
// reports in these terms.
//
// Nothing here renders anything, and nothing here knows a terminal exists. An
// implementation is supplied by the composition root, which is the only place
// that does.
package progress

// Stage names a step in one item's coarse lifecycle.
//
// The set is deliberately provider-shaped-but-not-provider-specific: any
// backend that uploads, waits, and returns can report these, and a backend that
// cannot distinguish queued from processing simply never reports the one it
// cannot see.
type Stage string

const (
	// StageUploading is reported once the item's bytes start going out.
	StageUploading Stage = "uploading"
	// StageQueued means the far end accepted the job and has not started it.
	StageQueued Stage = "queued"
	// StageProcessing means the far end is actively working on it.
	StageProcessing Stage = "processing"
)

// Lifecycle is every Stage in the order an item passes through them, which
// is what lets a renderer say how far along one is. A backend that never
// reports a stage skips its step.
var Lifecycle = []Stage{StageUploading, StageQueued, StageProcessing}

// Stages observes one item's coarse lifecycle — the shape of a single paid call
// that has no local work to show for itself.
//
// It is a port, not a writer: a caller must not know whether the far end is a
// terminal, a log, or nothing at all. Implementations are called from the
// goroutine driving the work — a poll loop calls Stage once per poll — so they
// must not block.
type Stages interface {
	Stage(stage Stage)
}

// Status is the outcome of reading one account in a sweep. The three values are
// the ones both tenant sweeps already reported, and they are here rather than in
// each of them because a reporter has to compare against the good case to decide
// what is worth saying.
type Status string

const (
	// StatusOK means the account was read.
	StatusOK Status = "ok"
	// StatusSkipped means the source answered that there is nothing here. It is
	// the common case on a real tenant, and it is not a failure.
	StatusSkipped Status = "skipped"
	// StatusFailed means the account could not be read.
	StatusFailed Status = "failed"
)

// Account is what a sweep learned about one account.
//
// It carries how many items were found rather than the items themselves. The
// count is all a progress report has ever needed, and each source's items are
// its own type — carrying them would make this port a data channel and put the
// per-source vocabulary straight back into it, which is the thing this package
// exists to take out.
type Account struct {
	// UPN identifies the account. It is the only handle on one that a human
	// reading a progress line can act on.
	UPN string
	// Status is how reading this account turned out.
	Status Status
	// Reason says why, for a status that is not StatusOK. Empty otherwise.
	Reason string
	// Found is how many items the account turned out to hold.
	Found int
}

// Sweep observes a read over many accounts. It exists because such a sweep
// takes minutes on a real tenant, and a command that says nothing for minutes
// is indistinguishable from one that has hung.
//
// Its methods are called from several goroutines at once — accounts are read
// concurrently — so an implementation must be safe for that.
type Sweep interface {
	// Accounts reports how many accounts this sweep will read, once known.
	Accounts(total int)
	// AccountRead reports one account finished, with what it turned out to
	// hold. Called once per account, in completion order rather than in the
	// order Accounts counted them.
	AccountRead(account Account)
}

// Nop discards every update, so no caller holds a nil port and no
// implementation needs a nil guard.
//
// One type satisfies both ports on purpose: a nil report is the same nothing
// whichever shape of operation is not being watched, and two of these would be
// the duplication this package removed.
type Nop struct{}

func (Nop) Stage(Stage)         {}
func (Nop) Accounts(int)        {}
func (Nop) AccountRead(Account) {}

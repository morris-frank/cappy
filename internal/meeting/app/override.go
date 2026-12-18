package app

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// The writer's refusals beyond domain.Override.Validate's. Each names what the
// operator has to change, so a command can say it rather than fail.
var (
	// ErrOverrideRun refuses a record no run wrote: RunID is the edge into the
	// run log, which is the override's only audit trail.
	ErrOverrideRun = errors.New("meeting: an override carries the run that wrote it")
	// ErrOverrideInForce is the ledger refusing a relation already asserted
	// by a record still in force.
	ErrOverrideInForce = errors.New("meeting: this relation is already overridden")
	// ErrOverrideRevokesUnknown names a Revokes the ledger holds no record
	// of. domain.InForce tolerates one; the writer refuses it, because at the
	// moment of writing it is a mistyped hash the operator can still fix.
	ErrOverrideRevokesUnknown = errors.New("meeting: revokes names no override the store holds")
	// ErrOverrideRevoked names a record a later one already revoked.
	ErrOverrideRevoked = errors.New("meeting: that override is already revoked")
)

// OverrideWritten is where the ledger put a record and what it is called.
type OverrideWritten struct {
	Hash     string
	Location string
}

// OverrideLedger is the override store as its one writer sees it: the
// records, revoked ones included, and an append. There is no edit and no
// delete, and none may be added: a change of mind is a record naming the one
// it revokes.
type OverrideLedger interface {
	OverrideStore
	// Put appends one record. A relation already in force is
	// ErrOverrideInForce, answered beside the record that stands.
	Put(ctx context.Context, override domain.Override) (OverrideWritten, error)
}

// Assertion is what an operator states: everything an override carries but
// its hash and the instant it was written.
type Assertion struct {
	Kind    domain.OverrideKind
	Anchors []string
	// Date is the day a date override asserts, and Time its start, if any.
	Date   string
	Time   string
	Reason string
	// Revokes is the hash of an override in force this one supersedes.
	Revokes string
	RunID   string
	// AssertedBy is who asserts it, where a surface knows (domain.Override's).
	AssertedBy string
}

// Recorded is one written override, and the record it revoked if it named one.
type Recorded struct {
	Override domain.Override
	Location string
	Revoked  *domain.Override
}

// Affected is every capture whose meeting this record reshapes: its own
// anchors, then the revoked record's, once each.
func (r Recorded) Affected() []string {
	anchors := append([]string{}, r.Override.Anchors...)
	if r.Revoked != nil {
		anchors = append(anchors, r.Revoked.Anchors...)
	}
	seen := make(map[string]bool, len(anchors))
	out := anchors[:0]
	for _, anchor := range anchors {
		if !seen[anchor] {
			seen[anchor] = true
			out = append(out, anchor)
		}
	}
	return out
}

// OverrideEntry is one override in force, and the record it revoked: nil
// where it revoked nothing, or names a hash the ledger never held.
type OverrideEntry struct {
	Override domain.Override
	Revoked  *domain.Override
}

// Overrides writes and reads back the operator's corrections to grouping.
//
// An override is an assertion, never an inference: only a verb an operator
// types constructs this, never a model's answer or a heuristic, and
// override_test.go's list of callers is what holds that.
type Overrides struct{ ledger OverrideLedger }

func NewOverrides(ledger OverrideLedger) Overrides { return Overrides{ledger: ledger} }

// Assert validates and appends one override written at at. The anchors need
// not name captures held yet: Validate argues why.
func (o Overrides) Assert(ctx context.Context, assertion Assertion, at time.Time) (Recorded, error) {
	override := domain.Override{
		Kind:       assertion.Kind,
		Anchors:    assertion.Anchors,
		Date:       assertion.Date,
		Time:       assertion.Time,
		Reason:     assertion.Reason,
		Revokes:    assertion.Revokes,
		RecordedAt: at,
		RunID:      assertion.RunID,
		AssertedBy: assertion.AssertedBy,
	}
	if err := override.Validate(); err != nil {
		return Recorded{}, err
	}
	if override.RunID == "" {
		return Recorded{}, ErrOverrideRun
	}

	held, err := o.ledger.List(ctx)
	if err != nil {
		return Recorded{}, fmt.Errorf("meeting: read overrides: %w", err)
	}
	var recorded Recorded
	if override.Revokes != "" {
		target, found := byHash(held, override.Revokes)
		if !found {
			return Recorded{}, fmt.Errorf("%w: %s", ErrOverrideRevokesUnknown, override.Revokes)
		}
		if _, inForce := byHash(domain.InForce(held), override.Revokes); !inForce {
			return Recorded{}, fmt.Errorf("%w: %s", ErrOverrideRevoked, override.Revokes)
		}
		recorded.Revoked = &target
	}

	written, err := o.ledger.Put(ctx, override)
	if err != nil {
		return Recorded{}, err
	}
	override.Hash = written.Hash
	recorded.Override, recorded.Location = override, written.Location
	return recorded, nil
}

// InForce is every override in force, sorted by hash, each beside the record
// it revoked.
func (o Overrides) InForce(ctx context.Context) ([]OverrideEntry, error) {
	held, err := o.ledger.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("meeting: read overrides: %w", err)
	}
	inForce := domain.InForce(held)
	entries := make([]OverrideEntry, 0, len(inForce))
	for _, override := range inForce {
		entry := OverrideEntry{Override: override}
		if target, found := byHash(held, override.Revokes); found && override.Revokes != "" {
			entry.Revoked = &target
		}
		entries = append(entries, entry)
	}
	return entries, nil
}

func byHash(overrides []domain.Override, hash string) (domain.Override, bool) {
	for _, override := range overrides {
		if override.Hash == hash {
			return override, true
		}
	}
	return domain.Override{}, false
}

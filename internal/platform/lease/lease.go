// Package lease lets one run exclude another, using nothing but the object
// store they already share.
//
// Two refreshes of one tenant overlapping buy nothing and cost correctness:
// they discover the same artifacts and race to store them, and identical bytes
// arriving twice can open two capture records before either has finished
// writing the first. Serializing whole runs removes the class rather than
// patching each place inside one that a race can be observed.
//
// The exclusion is the store's conditional write and nothing else. There is no
// lock service, no database row, and no coordination the operator has to run:
// a store that can create-if-absent and replace-if-generation can already say
// "exactly one of you".
//
// A held lease expires, because a terminated process releases nothing and a
// lease nobody can clear would turn one crash into every run afterwards
// failing. Expiry costs a crashed run's tenant one interval; renewal is what
// lets a legitimately long refresh outlive that interval without being stolen.
package lease

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
)

// ErrHeld reports that another run holds the lease and has not let it expire.
// It is a conflict, not a failure: the other run is doing the work.
var ErrHeld = errors.New("lease: held by another run")

// ErrLost reports that the lease is no longer this run's to hold — it expired
// and somebody took it over. A run that meets this must stop, because whoever
// took it is already writing.
var ErrLost = errors.New("lease: no longer held by this run")

// DefaultTTL is how long a lease outlives the run holding it.
//
// It bounds two opposite costs: too short and a slow artifact loses the lease
// between renewals, too long and a crashed run blocks its tenant for the rest
// of it. Half an hour is longer than any single artifact a refresh fetches and
// shorter than the gap between scheduled runs.
const DefaultTTL = 30 * time.Minute

// Lease is a held lease. It is not safe for concurrent use: one run holds one
// lease, and the point of holding it is that nothing else is running.
type Lease struct {
	store objectstore.Store
	key   string
	now   func() time.Time
	ttl   time.Duration

	record     record
	generation objectstore.Generation
}

// record is what the lease object holds. It is deliberately not a schema in
// schemas/: nothing outside this package reads it, it describes a moment rather
// than an artifact, and a versioned contract for coordination state nobody
// consumes would be a compatibility obligation bought for nothing.
type record struct {
	Holder     string    `json:"holder"`
	AcquiredAt time.Time `json:"acquiredAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
}

// Option configures a lease.
type Option func(*Lease)

// Acquire takes the lease at key for holder, which names the run in the record
// and in the error a refused contender gets.
//
// It returns ErrHeld if another run holds an unexpired lease.
func Acquire(ctx context.Context, store objectstore.Store, key, holder string, opts ...Option) (*Lease, error) {
	if holder == "" {
		// A nameless holder makes a refused run unexplainable and read-back
		// verification meaningless, since two records could not be told apart.
		return nil, errors.New("lease: no holder named")
	}

	l := &Lease{store: store, key: key, now: time.Now, ttl: DefaultTTL}
	for _, opt := range opts {
		opt(l)
	}

	now := l.now().UTC()
	l.record = record{Holder: holder, AcquiredAt: now, ExpiresAt: now.Add(l.ttl)}
	data, err := json.Marshal(l.record)
	if err != nil {
		return nil, fmt.Errorf("lease: marshal: %w", err)
	}

	err = store.Create(ctx, key, bytes.NewReader(data))
	if errors.Is(err, objectstore.ErrExists) {
		return l.takeOver(ctx, now, data)
	}
	if err != nil {
		return nil, fmt.Errorf("lease: claim %s: %w", store.Location(key), err)
	}
	if err := l.confirm(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// takeOver claims a lease somebody else wrote, which is allowed only once
// theirs has expired.
func (l *Lease) takeOver(ctx context.Context, now time.Time, data []byte) (*Lease, error) {
	current, generation, err := l.read(ctx)
	if err != nil {
		return nil, err
	}
	if current.ExpiresAt.After(now) {
		return nil, fmt.Errorf("%w: %s holds it until %s",
			ErrHeld, current.Holder, current.ExpiresAt.Format(time.RFC3339))
	}

	// Expiry is the moment more than one run believes the lease is free, so this
	// replacement is the step that has to be exclusive. The generation is what
	// makes it so: the losers' replacements are stale, not merely late.
	if err := l.store.Replace(ctx, l.key, data, generation); err != nil {
		if errors.Is(err, objectstore.ErrStale) {
			return nil, fmt.Errorf("%w: another run took over the expired lease", ErrHeld)
		}
		return nil, fmt.Errorf("lease: take over %s: %w", l.store.Location(l.key), err)
	}
	if err := l.confirm(ctx); err != nil {
		return nil, err
	}
	return l, nil
}

// Renew moves the expiry out, and reports ErrLost if the lease has meanwhile
// become somebody else's.
//
// A renewal that is not yet due writes nothing, because a caller's rhythm is
// its work's and not the store's. Callers renew before each unit of work —
// meetings renews before each artifact — and GCS rate-limits mutations of a
// *single* object to roughly one a second, so any caller whose units are
// briefer than that takes a 429 on the one object its run cannot lose. That is
// not a throttle a caller can be asked to own: it would mean every loop
// carrying a timestamp and the same arithmetic, against a TTL that lives here.
//
// Half the TTL is the threshold. Late enough that a run writes a handful of
// times rather than once per unit of work, and early enough that skipping a
// write can never hide a takeover: taking over requires the expiry to have
// passed, so while renewals land before it does, there is nothing to hide.
func (l *Lease) Renew(ctx context.Context) error {
	now := l.now().UTC()
	if now.Before(l.record.ExpiresAt.Add(-l.ttl / 2)) {
		return nil
	}

	l.record.ExpiresAt = now.Add(l.ttl)
	data, err := json.Marshal(l.record)
	if err != nil {
		return fmt.Errorf("lease: marshal: %w", err)
	}

	if err := l.store.Replace(ctx, l.key, data, l.generation); err != nil {
		if errors.Is(err, objectstore.ErrStale) || errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("%w: %s", ErrLost, l.record.Holder)
		}
		return fmt.Errorf("lease: renew %s: %w", l.store.Location(l.key), err)
	}
	return l.confirm(ctx)
}

// Release hands the lease back early, so the next run does not wait out an
// expiry for work that is already finished.
//
// Nothing in the object store deletes, so releasing is writing an expiry that
// has already passed. Finding the lease is no longer ours is not an error: a
// deferred Release must not be the last word on a refresh that succeeded, and
// there is nothing to hand back.
func (l *Lease) Release(ctx context.Context) error {
	l.record.ExpiresAt = l.now().UTC()
	data, err := json.Marshal(l.record)
	if err != nil {
		return fmt.Errorf("lease: marshal: %w", err)
	}

	if err := l.store.Replace(ctx, l.key, data, l.generation); err != nil {
		if errors.Is(err, objectstore.ErrStale) || errors.Is(err, objectstore.ErrNotFound) {
			return nil
		}
		return fmt.Errorf("lease: release %s: %w", l.store.Location(l.key), err)
	}
	return nil
}

// confirm reads back what was just written, to learn the generation the next
// renewal has to replace and to check the record is still this run's.
//
// The read is what the port costs: Create and Replace report success without
// reporting the generation they produced. Widening them to return it would
// touch every backend and every caller to save one round trip on a lease taken
// once per run — and the read is not merely a workaround, since verifying the
// holder is stronger than trusting a write.
func (l *Lease) confirm(ctx context.Context) error {
	current, generation, err := l.read(ctx)
	if err != nil {
		return err
	}
	if current.Holder != l.record.Holder || !current.AcquiredAt.Equal(l.record.AcquiredAt) {
		return fmt.Errorf("%w: %s holds it", ErrHeld, current.Holder)
	}
	l.generation = generation
	return nil
}

func (l *Lease) read(ctx context.Context) (record, objectstore.Generation, error) {
	object, err := l.store.Get(ctx, l.key)
	if err != nil {
		return record{}, "", fmt.Errorf("lease: read %s: %w", l.store.Location(l.key), err)
	}

	var current record
	if err := json.Unmarshal(object.Data, &current); err != nil {
		// An unreadable lease is not a free one. Treating it as free is how two
		// runs would both proceed, which is the one outcome this package exists
		// to prevent.
		return record{}, "", fmt.Errorf("lease: decode %s: %w", l.store.Location(l.key), err)
	}
	return current, object.Generation, nil
}

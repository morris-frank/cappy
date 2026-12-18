package app

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	"github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

// ProjectionStore is the meeting projection a database holds: derived from
// the stored documents and the override records, which stay the only truth,
// and disposable, since Replay rebuilds it from them. It holds each
// document's capture membership and raw participant handles, never a resolved
// reader, so a roster edit re-grants at the next read as MayRead does.
type ProjectionStore interface {
	// Write runs fn in one transaction under the projection's one write
	// lock, so two writers touching the same meetings are serialized, and
	// retries it where the database reports a conflict.
	Write(ctx context.Context, fn func(context.Context, ProjectionTx) error) error
	// Pending records, before a writer changes custody, the captures (by
	// content hash) whose meetings it is about to change; the write that
	// projects the change closes it (ProjectionChange.Pending). Until then a
	// read of a meeting holding one of them is uncertain, and fails closed.
	Pending(ctx context.Context, captures []string, via string) (int64, error)
	// Granting is every projected document a participant whose HandleKey is
	// among keys appears on, read in one snapshot.
	Granting(ctx context.Context, keys []string) (ProjectionRead, error)
	// Current is every current document, for comparing with Projector.
	Current(ctx context.Context) (ProjectionRead, error)
	// SharingADate is every current document dated on a day another
	// current document is: the only ones a merge review can pair.
	SharingADate(ctx context.Context) (ProjectionRead, error)
	// Objects is the bucket objects the projection was last written from.
	Objects(ctx context.Context) (Objects, error)
	// Drain hands fn the search outbox's due entries, oldest first, at most
	// limit, under a lock one drainer holds at a time; fn succeeding deletes
	// them, failing keeps them for a later attempt, backed off.
	Drain(ctx context.Context, limit int, fn func(context.Context, []OutboxEntry) error) (int, error)
}

// ProjectionTx is one write's view of the projection.
type ProjectionTx interface {
	// Overrides is the override records the projection last applied.
	Overrides(ctx context.Context) ([]domain.Override, error)
	SetOverrides(ctx context.Context, held []domain.Override) error
	// Sharing is every document holding a capture whose content hash is in
	// captures; Naming every one naming an override in overrides.
	Sharing(ctx context.Context, captures []string) ([]string, error)
	Naming(ctx context.Context, overrides []string) ([]string, error)
	// Documents reads back what Index decides on: each document's version,
	// date, moment, parts, participants and applied overrides.
	Documents(ctx context.Context, hashes []string) ([]domain.StoredMeeting, error)
	Put(ctx context.Context, documents []domain.StoredMeeting) error
	Remove(ctx context.Context, hashes []string) error
	Mark(ctx context.Context, states []DocumentState) error
	Close(ctx context.Context, pending []int64) error
	// States is each of hashes' state now; a hash not held is absent.
	States(ctx context.Context, hashes []string) (map[string]ProjectedState, error)
	// Enqueue appends changes to the search outbox, in order.
	Enqueue(ctx context.Context, changes []SearchChange) error
	// Record notes the documents written and removed and the override
	// records now held as the objects the projection was written from; a
	// digest "" keeps one already known.
	Record(ctx context.Context, written map[string]string, removed []string, overrides map[string]string) error
	// Reset empties every table, Replay's start; Replayed records that a
	// replay loaded the projection whole.
	Reset(ctx context.Context) error
	Replayed(ctx context.Context, documents int) error
}

// ProjectedState is what the index makes of one stored document.
type ProjectedState string

const (
	// StateCurrent is a row of domain.Index over the documents no exclude
	// in force hides.
	StateCurrent ProjectedState = "current"
	// StateDisplaced is a document a later assembly superseded, kept as the
	// bucket keeps it.
	StateDisplaced ProjectedState = "displaced"
	// StateExcluded is a document holding a capture an exclude in force names.
	StateExcluded ProjectedState = "excluded"
)

// DocumentState is one document's state and, for an excluded one, why.
type DocumentState struct {
	Hash   string
	State  ProjectedState
	Reason string
}

// ProjectionRead is what a read decides on. Replayed is false until a replay
// has loaded the projection whole, which leaves every answer uncertain.
type ProjectionRead struct {
	Replayed  bool
	Documents []ProjectedDocument
}

// ProjectedDocument is one document as a read sees it. Pending is a writer's
// open change to one of its captures (ProjectionStore.Pending).
type ProjectedDocument struct {
	Hash         string
	State        ProjectedState
	Parts        []domain.Part
	Participants []domain.Participant
	Pending      bool
}

// ProjectionChange is one write: the documents an assembly or an upload
// wrote, those a purge removed, every override record the store holds now,
// and the Pending marks the write closes.
//
// Digests is the bucket listing's digest of each written document and
// override record, by hash, where the writer knows it (Reconcile's
// listing, a replay's reads); one left out is recorded as unknown.
type ProjectionChange struct {
	Written   []domain.StoredMeeting
	Removed   []string
	Overrides []domain.Override
	Pending   []int64
	Digests   map[string]string
}

// ErrProjectionUnavailable is a projection that cannot answer for certain:
// the database is unreachable, no replay has loaded it, or a write to a
// meeting the answer depends on is still open. A protected read fails closed
// on it, as a dependency unavailable, and never falls back to a stale grant.
var ErrProjectionUnavailable = errors.New("meeting: the meeting projection cannot answer for certain")

// Projected is the meeting projection's use cases over a store: each write
// re-states only the documents it can have changed, and the attendee read is
// one indexed lookup. No request and no arrival runs Projector.Project to
// answer it.
type Projected struct{ store ProjectionStore }

func NewProjected(store ProjectionStore) Projected { return Projected{store: store} }

// Pending is ProjectionStore.Pending.
func (p Projected) Pending(ctx context.Context, captures []string, via string) (int64, error) {
	return p.store.Pending(ctx, captures, via)
}

// Apply writes change and re-states every document whose state it can have
// changed, in one transaction.
//
// A document's state depends on the documents sharing a capture with it (no
// other can supersede it, domain.Index's containment) and on the overrides in
// force. So the documents re-stated are those written, those sharing a
// capture with one written or removed, and those an override that changed
// names or excludes a capture of; each is decided by domain.Index over itself
// and every document sharing a capture with it, which is the whole input
// Index reads for it. Assembly is not re-run: what it wrote is ingested.
//
// Incremental assembly is deferred, not decided. A request or arrival never
// runs a full assembly; Replay and Rebuild still do. Re-assembling only the
// groups a write touches must first prove parity with the full run on:
// transitive joins (a new part linking two groups), the same-title-within-15-
// minutes rule (domain/resemblance.go), old and new groups after a
// correction, override withdrawal, and concurrent arrivals (serialization and
// conflict retry).
func (p Projected) Apply(ctx context.Context, change ProjectionChange) error {
	return p.store.Write(ctx, func(ctx context.Context, tx ProjectionTx) error {
		before, err := readBefore(ctx, tx, change)
		if err != nil {
			return err
		}
		if err := applyWrite(ctx, tx, change); err != nil {
			return err
		}
		affected, was, err := affectedAndWas(ctx, tx, change, before)
		if err != nil {
			return err
		}
		if err := restateAndEnqueue(ctx, tx, change, affected, was); err != nil {
			return err
		}
		return recordAndClose(ctx, tx, change)
	})
}

// applyBefore is what Apply reads ahead of its write: the captures and
// seeds the change reaches, the documents naming an override it changes,
// and the state of each document it writes or removes.
type applyBefore struct {
	captures, seeds map[string]bool
	naming          []string
	was             map[string]ProjectedState
}

func readBefore(ctx context.Context, tx ProjectionTx, change ProjectionChange) (applyBefore, error) {
	held, err := tx.Overrides(ctx)
	if err != nil {
		return applyBefore{}, err
	}
	removed, err := tx.Documents(ctx, change.Removed)
	if err != nil {
		return applyBefore{}, err
	}
	captures, seeds, changed := capturesAndSeeds(held, removed, change)
	naming, err := tx.Naming(ctx, keys(changed))
	if err != nil {
		return applyBefore{}, err
	}
	was, err := tx.States(ctx, union(change.Removed, writtenHashes(change.Written)))
	if err != nil {
		return applyBefore{}, err
	}
	return applyBefore{captures: captures, seeds: seeds, naming: naming, was: was}, nil
}

// capturesAndSeeds is every capture of a document removed or written and
// the first anchor of each exclude that changed between held and change;
// the documents written, the first seeds; and the overrides that changed.
func capturesAndSeeds(held []domain.Override, removed []domain.StoredMeeting, change ProjectionChange) (captures, seeds, changed map[string]bool) {
	captures, seeds = map[string]bool{}, map[string]bool{}
	for _, document := range append(removed, change.Written...) {
		for _, part := range document.Meeting.Parts {
			captures[part.ContentHash] = true
		}
	}
	for _, document := range change.Written {
		seeds[document.Hash] = true
	}
	changed = changedOverrides(held, change.Overrides)
	for _, override := range append(slices.Clone(held), change.Overrides...) {
		if changed[override.Hash] && override.Kind == domain.OverrideExclude && len(override.Anchors) > 0 {
			captures[override.Anchors[0]] = true
		}
	}
	return captures, seeds, changed
}

func applyWrite(ctx context.Context, tx ProjectionTx, change ProjectionChange) error {
	if err := tx.Remove(ctx, change.Removed); err != nil {
		return err
	}
	if err := tx.Put(ctx, change.Written); err != nil {
		return err
	}
	return tx.SetOverrides(ctx, change.Overrides)
}

// affectedAndWas is every document to re-state and each one's state before
// the write.
func affectedAndWas(ctx context.Context, tx ProjectionTx, change ProjectionChange, before applyBefore) ([]string, map[string]ProjectedState, error) {
	sharing, err := tx.Sharing(ctx, keys(before.captures))
	if err != nil {
		return nil, nil, err
	}
	seeds := before.seeds
	for _, hash := range append(before.naming, sharing...) {
		seeds[hash] = true
	}
	for _, hash := range change.Removed {
		delete(seeds, hash)
	}
	// A document an override changed, or one excluded, supersedes or
	// stops superseding the documents sharing a capture with it: those
	// are re-stated too.
	affected, err := around(ctx, tx, keys(seeds))
	if err != nil {
		return nil, nil, err
	}
	// A document not written is as it was until restate marks it; a
	// written one's state before is what States read ahead of Put.
	untouched, err := tx.States(ctx, affected)
	if err != nil {
		return nil, nil, err
	}
	was, written := before.was, writtenHashes(change.Written)
	for hash, state := range untouched {
		if !slices.Contains(written, hash) {
			was[hash] = state
		}
	}
	return affected, was, nil
}

func restateAndEnqueue(ctx context.Context, tx ProjectionTx, change ProjectionChange, affected []string, was map[string]ProjectedState) error {
	if err := restate(ctx, tx, affected, change.Overrides); err != nil {
		return err
	}
	after, err := tx.States(ctx, affected)
	if err != nil {
		return err
	}
	return tx.Enqueue(ctx, searchChanges(change.Removed, affected, was, after))
}

func recordAndClose(ctx context.Context, tx ProjectionTx, change ProjectionChange) error {
	if err := tx.Record(ctx, digestsOf(writtenHashes(change.Written), change.Digests), change.Removed, digestsOf(overrideHashes(change.Overrides), change.Digests)); err != nil {
		return err
	}
	return tx.Close(ctx, change.Pending)
}

// Replay empties the projection and loads stored under held whole, the
// recovery and verification path: never a request's or an arrival's.
// digests is the bucket listing's digest of each, by hash, where known.
// It enqueues nothing for search: a replay restates what the bucket held
// all along, and the search index is the outbox's and reconcile's.
func (p Projected) Replay(ctx context.Context, stored []domain.StoredMeeting, held []domain.Override, digests map[string]string) error {
	return p.store.Write(ctx, func(ctx context.Context, tx ProjectionTx) error {
		if err := tx.Reset(ctx); err != nil {
			return err
		}
		if err := tx.Record(ctx, digestsOf(writtenHashes(stored), digests), nil, digestsOf(overrideHashes(held), digests)); err != nil {
			return err
		}
		if err := tx.Put(ctx, stored); err != nil {
			return err
		}
		if err := tx.SetOverrides(ctx, held); err != nil {
			return err
		}
		if err := tx.Mark(ctx, States(stored, held)); err != nil {
			return err
		}
		return tx.Replayed(ctx, len(stored))
	})
}

// restate marks each of hashes as domain.Index decides it over the documents
// sharing a capture with it.
func restate(ctx context.Context, tx ProjectionTx, hashes []string, held []domain.Override) error {
	if len(hashes) == 0 {
		return nil
	}
	neighbours, err := around(ctx, tx, hashes)
	if err != nil {
		return err
	}
	scope, err := tx.Documents(ctx, neighbours)
	if err != nil {
		return err
	}
	all := States(scope, held)
	wanted := map[string]bool{}
	for _, hash := range hashes {
		wanted[hash] = true
	}
	states := slices.DeleteFunc(all, func(s DocumentState) bool { return !wanted[s.Hash] })
	return tx.Mark(ctx, states)
}

// around is hashes and every document sharing a capture with one of them.
func around(ctx context.Context, tx ProjectionTx, hashes []string) ([]string, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	documents, err := tx.Documents(ctx, hashes)
	if err != nil {
		return nil, err
	}
	captures := map[string]bool{}
	for _, document := range documents {
		for _, part := range document.Meeting.Parts {
			captures[part.ContentHash] = true
		}
	}
	sharing, err := tx.Sharing(ctx, keys(captures))
	if err != nil {
		return nil, err
	}
	return union(hashes, sharing), nil
}

// States is each of stored as Projector.Project decides it under held: an
// exclude in force hides it, else it is a row of domain.Index or displaced.
func States(stored []domain.StoredMeeting, held []domain.Override) []DocumentState {
	current := map[string]bool{}
	for _, row := range domain.Index(domain.Excluding(stored, held), withdrawn(held)) {
		current[row.MeetingHash] = true
	}
	states := make([]DocumentState, 0, len(stored))
	for _, document := range stored {
		state := DocumentState{Hash: document.Hash, State: StateDisplaced}
		switch reason := domain.ExcludedBecause(document.Meeting, held); {
		case reason != "" || excludedBy(document.Meeting, held):
			state.State, state.Reason = StateExcluded, reason
		case current[document.Hash]:
			state.State = StateCurrent
		}
		states = append(states, state)
	}
	return states
}

// excludedBy is whether domain.Excluding drops meeting, whose reason may be
// empty (a correction's reason is optional).
func excludedBy(meeting domain.Meeting, held []domain.Override) bool {
	return len(domain.Excluding([]domain.StoredMeeting{{Meeting: meeting}}, held)) == 0
}

// Attended is the capture ids of every meeting reader may read, by document
// hash: Projector.Project's current rows MayRead grants, answered from the
// projection. Handles are resolved here, through slack as it stands now.
// Anything the projection cannot answer for certain is ErrProjectionUnavailable.
func (p Projected) Attended(ctx context.Context, reader string, slack slackid.Directory) (map[string][]string, error) {
	key := HandleKey(reader)
	if key == "" {
		return nil, nil
	}
	read, err := p.store.Granting(ctx, append([]string{key}, slack.Identities(reader)...))
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProjectionUnavailable, err)
	}
	if !read.Replayed {
		return nil, fmt.Errorf("%w: no replay has loaded it", ErrProjectionUnavailable)
	}
	attended := map[string][]string{}
	for _, document := range read.Documents {
		meeting := domain.Meeting{Participants: document.Participants}
		if document.State != StateCurrent || !meeting.MayRead(reader, slack) {
			continue
		}
		if document.Pending {
			return nil, fmt.Errorf("%w: a write to meeting %s is not projected yet", ErrProjectionUnavailable, document.Hash)
		}
		for _, part := range document.Parts {
			attended[document.Hash] = append(attended[document.Hash], part.IntakeID)
		}
	}
	return attended, nil
}

// ReviewRows is the rows domain.ReviewPairs can pair, read without
// Projector: every signal it offers on needs two current meetings on one
// date, so only the documents SharingADate names are read and indexed,
// under the overrides held as Projector would. Uncertain is
// ErrProjectionUnavailable, as Attended's.
func (p Projected) ReviewRows(ctx context.Context, documents DocumentReader, overrides OverrideStore) ([]domain.IndexRow, error) {
	held, err := overrides.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("meeting: read overrides: %w", err)
	}
	read, err := p.store.SharingADate(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProjectionUnavailable, err)
	}
	if !read.Replayed {
		return nil, fmt.Errorf("%w: no replay has loaded it", ErrProjectionUnavailable)
	}
	stored := make([]domain.StoredMeeting, 0, len(read.Documents))
	for _, document := range read.Documents {
		if document.Pending {
			return nil, fmt.Errorf("%w: a write to meeting %s is not projected yet", ErrProjectionUnavailable, document.Hash)
		}
		data, err := documents.Read(ctx, document.Hash)
		if err != nil {
			return nil, err
		}
		decoded, err := contract.Decode(document.Hash, data)
		if err != nil {
			return nil, fmt.Errorf("meeting: %s: %w", document.Hash, err)
		}
		stored = append(stored, decoded)
	}
	return domain.Index(stored, withdrawn(held)), nil
}

// AttendedFrom is the same answer from Projector's rows, the shadow
// comparison's other side.
func AttendedFrom(rows []domain.IndexRow, reader string, slack slackid.Directory) map[string][]string {
	attended := map[string][]string{}
	for _, row := range rows {
		if !row.Meeting.MayRead(reader, slack) {
			continue
		}
		for _, part := range row.Meeting.Parts {
			attended[row.MeetingHash] = append(attended[row.MeetingHash], part.IntakeID)
		}
	}
	return attended
}

// Mismatch is one meeting the projection and Projector answer differently.
type Mismatch struct {
	Meeting string `json:"meeting"`
	Reason  string `json:"reason"`
}

// Compare is every current meeting the projection and rows (Projector's,
// excluded ones left out) disagree on: present on one side only, or with
// other captures or participants.
func (p Projected) Compare(ctx context.Context, rows []domain.IndexRow) ([]Mismatch, error) {
	read, err := p.store.Current(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrProjectionUnavailable, err)
	}
	projected := map[string]ProjectedDocument{}
	for _, document := range read.Documents {
		projected[document.Hash] = document
	}
	var mismatches []Mismatch
	for _, row := range rows {
		document, ok := projected[row.MeetingHash]
		delete(projected, row.MeetingHash)
		switch {
		case !ok:
			mismatches = append(mismatches, Mismatch{row.MeetingHash, "a current meeting the projection does not hold as current"})
		case !slices.Equal(intakeIDs(document.Parts), intakeIDs(row.Meeting.Parts)):
			mismatches = append(mismatches, Mismatch{row.MeetingHash, "other captures"})
		case !slices.Equal(handles(document.Participants), handles(row.Meeting.Participants)):
			mismatches = append(mismatches, Mismatch{row.MeetingHash, "other participants"})
		}
	}
	for hash := range projected {
		mismatches = append(mismatches, Mismatch{hash, "current in the projection and in no row"})
	}
	slices.SortFunc(mismatches, func(a, b Mismatch) int { return strings.Compare(a.Meeting, b.Meeting) })
	return mismatches, nil
}

// CompareAttended is every meeting two attended answers disagree on.
func CompareAttended(projected, legacy map[string][]string) []Mismatch {
	var mismatches []Mismatch
	for hash, parts := range legacy {
		if got, ok := projected[hash]; !ok {
			mismatches = append(mismatches, Mismatch{hash, "attended by Projector only"})
		} else if !slices.Equal(got, parts) {
			mismatches = append(mismatches, Mismatch{hash, "other captures"})
		}
	}
	for hash := range projected {
		if _, ok := legacy[hash]; !ok {
			mismatches = append(mismatches, Mismatch{hash, "attended by the projection only"})
		}
	}
	slices.SortFunc(mismatches, func(a, b Mismatch) int { return strings.Compare(a.Meeting, b.Meeting) })
	return mismatches
}

// HandleKey is the key a participant handle is found under: trimmed,
// lowercased and without a transcript's leading @, so one lookup finds an
// address MayRead compares and a Slack identity slackid names. A prefilter
// only; MayRead decides.
func HandleKey(handle string) string {
	return strings.ToLower(strings.TrimPrefix(strings.TrimSpace(handle), "@"))
}

// changedOverrides is every override whose place in domain.InForce or in
// withdrawn differs between before and after.
func changedOverrides(before, after []domain.Override) map[string]bool {
	changed := map[string]bool{}
	mark := func(a, b map[string]bool) {
		for hash := range a {
			if !b[hash] {
				changed[hash] = true
			}
		}
	}
	inBefore, inAfter := hashSet(domain.InForce(before)), hashSet(domain.InForce(after))
	outBefore, outAfter := withdrawn(before), withdrawn(after)
	mark(inBefore, inAfter)
	mark(inAfter, inBefore)
	mark(outBefore, outAfter)
	mark(outAfter, outBefore)
	return changed
}

func hashSet(overrides []domain.Override) map[string]bool {
	set := map[string]bool{}
	for _, override := range overrides {
		set[override.Hash] = true
	}
	return set
}

func keys(set map[string]bool) []string {
	out := make([]string, 0, len(set))
	for key := range set {
		out = append(out, key)
	}
	slices.Sort(out)
	return out
}

func union(a, b []string) []string {
	out := slices.Concat(a, b)
	slices.Sort(out)
	return slices.Compact(out)
}

func intakeIDs(parts []domain.Part) []string {
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		out = append(out, part.IntakeID)
	}
	return out
}

func handles(participants []domain.Participant) []string {
	out := make([]string, 0, len(participants))
	for _, participant := range participants {
		if handle := HandleKey(participant.Handle); handle != "" {
			out = append(out, handle)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

package app_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/app"
	"github.com/morris-frank/cappy/internal/meeting/domain"
)

// memoryLedger is the override store in memory: append-only, and refusing a
// second in-force copy of one relation as overridestore does.
type memoryLedger struct{ records []domain.Override }

func (m *memoryLedger) List(context.Context) ([]domain.Override, error) {
	return append([]domain.Override{}, m.records...), nil
}

func (m *memoryLedger) Put(_ context.Context, override domain.Override) (app.OverrideWritten, error) {
	for _, held := range domain.InForce(m.records) {
		if held.Relation() == override.Relation() {
			return app.OverrideWritten{Hash: held.Hash}, fmt.Errorf("%w: %s", app.ErrOverrideInForce, held.Hash)
		}
	}
	override.Hash = "sha256:" + strings.Repeat(strconv.Itoa(len(m.records)%10), 64)
	m.records = append(m.records, override)
	return app.OverrideWritten{Hash: override.Hash, Location: "memory/" + override.Hash}, nil
}

func anchorHash(label string) string { return "sha256:" + strings.Repeat(label, 64/len(label)) }

var recordedAt = time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)

func assertion(kind domain.OverrideKind, anchors ...string) app.Assertion {
	return app.Assertion{
		Kind:    kind,
		Anchors: anchors,
		Reason:  "the organizer reused the callId for their next standup",
		RunID:   "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
	}
}

func TestAssertWritesARecordCarryingItsRun(t *testing.T) {
	ledger := &memoryLedger{}
	recorded, err := app.NewOverrides(ledger).Assert(context.Background(),
		assertion(domain.OverrideLink, anchorHash("aa"), anchorHash("bb")), recordedAt)
	if err != nil {
		t.Fatalf("Assert() error = %v", err)
	}
	if len(ledger.records) != 1 {
		t.Fatalf("ledger holds %d records, want 1", len(ledger.records))
	}
	held := ledger.records[0]
	if held.RunID != "019fda81-83cf-72d1-bd4a-f55b6715f8ae" || !held.RecordedAt.Equal(recordedAt) {
		t.Errorf("record = %+v, want the run and the instant that wrote it", held)
	}
	if recorded.Override.Hash == "" || recorded.Location == "" {
		t.Errorf("Recorded = %+v, want the record's hash and where it went", recorded)
	}
}

func TestAssertRefusesARecordNoRunWrote(t *testing.T) {
	a := assertion(domain.OverridePrefer, anchorHash("aa"))
	a.RunID = ""
	if _, err := app.NewOverrides(&memoryLedger{}).Assert(context.Background(), a, recordedAt); !errors.Is(err, app.ErrOverrideRun) {
		t.Fatalf("Assert() error = %v, want ErrOverrideRun", err)
	}
}

func TestAssertRefusesAnUnknownKindBeforeTheLedger(t *testing.T) {
	ledger := &memoryLedger{}
	_, err := app.NewOverrides(ledger).Assert(context.Background(),
		assertion("merge", anchorHash("aa"), anchorHash("bb")), recordedAt)
	if !errors.Is(err, domain.ErrOverrideKind) {
		t.Fatalf("Assert() error = %v, want ErrOverrideKind", err)
	}
	if len(ledger.records) != 0 {
		t.Errorf("an unknown kind reached the ledger")
	}
}

func TestAssertRefusesARelationAlreadyInForce(t *testing.T) {
	overrides := app.NewOverrides(&memoryLedger{})
	ctx := context.Background()
	if _, err := overrides.Assert(ctx, assertion(domain.OverrideLink, anchorHash("aa"), anchorHash("bb")), recordedAt); err != nil {
		t.Fatalf("first Assert() error = %v", err)
	}
	_, err := overrides.Assert(ctx, assertion(domain.OverrideLink, anchorHash("bb"), anchorHash("aa")), recordedAt)
	if !errors.Is(err, app.ErrOverrideInForce) {
		t.Fatalf("second Assert() error = %v, want ErrOverrideInForce", err)
	}
}

// A revocation is a new record naming the old one, and the old one stays:
// the read-back shows the newer in force and what it revoked.
func TestRevokeAppendsAndTheReadBackNamesWhatWasRevoked(t *testing.T) {
	ledger := &memoryLedger{}
	overrides := app.NewOverrides(ledger)
	ctx := context.Background()

	link, err := overrides.Assert(ctx, assertion(domain.OverrideLink, anchorHash("aa"), anchorHash("bb")), recordedAt)
	if err != nil {
		t.Fatalf("link Assert() error = %v", err)
	}
	revoke := assertion(domain.OverrideSeparate, anchorHash("aa"), anchorHash("bb"))
	revoke.Revokes = link.Override.Hash
	revoked, err := overrides.Assert(ctx, revoke, recordedAt)
	if err != nil {
		t.Fatalf("revoking Assert() error = %v", err)
	}
	if revoked.Revoked == nil || revoked.Revoked.Hash != link.Override.Hash {
		t.Errorf("Recorded.Revoked = %+v, want the link", revoked.Revoked)
	}

	if len(ledger.records) != 2 {
		t.Fatalf("ledger holds %d records, want both: nothing is edited or deleted", len(ledger.records))
	}
	entries, err := overrides.InForce(ctx)
	if err != nil {
		t.Fatalf("InForce() error = %v", err)
	}
	if len(entries) != 1 || entries[0].Override.Kind != domain.OverrideSeparate {
		t.Fatalf("in force = %+v, want only the separate", entries)
	}
	if entries[0].Revoked == nil || entries[0].Revoked.Kind != domain.OverrideLink {
		t.Errorf("Revoked = %+v, want the link it superseded", entries[0].Revoked)
	}
}

func TestRevokeRefusesAHashTheLedgerDoesNotHold(t *testing.T) {
	ledger := &memoryLedger{}
	a := assertion(domain.OverridePrefer, anchorHash("aa"))
	a.Revokes = anchorHash("ff")
	if _, err := app.NewOverrides(ledger).Assert(context.Background(), a, recordedAt); !errors.Is(err, app.ErrOverrideRevokesUnknown) {
		t.Fatalf("Assert() error = %v, want ErrOverrideRevokesUnknown", err)
	}
	if len(ledger.records) != 0 {
		t.Errorf("a revocation of nothing was written")
	}
}

func TestRevokeRefusesARecordAlreadyRevoked(t *testing.T) {
	overrides := app.NewOverrides(&memoryLedger{})
	ctx := context.Background()
	first, err := overrides.Assert(ctx, assertion(domain.OverridePrefer, anchorHash("aa")), recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	second := assertion(domain.OverridePrefer, anchorHash("bb"))
	second.Revokes = first.Override.Hash
	if _, err := overrides.Assert(ctx, second, recordedAt); err != nil {
		t.Fatal(err)
	}
	third := assertion(domain.OverridePrefer, anchorHash("cc"))
	third.Revokes = first.Override.Hash
	if _, err := overrides.Assert(ctx, third, recordedAt); !errors.Is(err, app.ErrOverrideRevoked) {
		t.Fatalf("Assert() error = %v, want ErrOverrideRevoked", err)
	}
}

// Affected is every capture whose meeting the record reshapes: its own
// anchors, and the anchors of the record it revoked.
func TestAffectedNamesTheRevokedRecordsCapturesToo(t *testing.T) {
	overrides := app.NewOverrides(&memoryLedger{})
	ctx := context.Background()
	first, err := overrides.Assert(ctx, assertion(domain.OverridePrefer, anchorHash("aa")), recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	next := assertion(domain.OverridePrefer, anchorHash("bb"))
	next.Revokes = first.Override.Hash
	recorded, err := overrides.Assert(ctx, next, recordedAt)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(recorded.Affected(), ","); got != anchorHash("bb")+","+anchorHash("aa") {
		t.Errorf("Affected() = %s, want both preferences' captures", got)
	}
}

// overrideWriters is every file allowed to construct the writer. An override
// is an assertion, never an inference: a model or a heuristic calling
// NewOverrides would make the store a second grouping rule nobody reviews, so
// a new caller is a reviewed edit to this list.
var overrideWriters = map[string]bool{
	"cmd/cappy-corpus/override.go": true,
	// serve --operator's corpus page, its form confirmed by y: loopback's
	// operator and nobody behind IAP. Its overrideWriter is also the merge
	// review's (serve_merge_review.go): a pair's y or n, the operator's or
	// a reader's who attended both meetings.
	"cmd/cappy-corpus/serve_override.go": true,
	// fileDated: the operator's day for a standalone capture, by add
	// --meeting-date, or by serve's page with no key.
	"cmd/cappy-corpus/ingest.go": true,
	// hideWithdrawnJamie: an exclude per capture of a held meeting Jamie
	// itself withdrew — gone from its listing and 404 — the source's claim,
	// not cappy's inference, and revoked by a withdraw like any other.
	"cmd/cappy-corpus/jamie.go": true,
	// corpus transcript: the operator names a recording and the transcript
	// they had made of it, linked where the recording carries no key.
	"cmd/cappy-corpus/transcript_recording.go": true,
}

func TestOnlyAnOperatorVerbConstructsTheOverrideWriter(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			if name := entry.Name(); name == ".git" || name == "node_modules" || name == "dist" {
				return filepath.SkipDir
			}
			// Another checkout, such as an agent's worktree under .claude, is
			// another tree's files.
			if _, err := os.Lstat(filepath.Join(path, ".git")); err == nil && path != root {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if rel == "internal/meeting/app/override.go" {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}
		found := false
		ast.Inspect(file, func(node ast.Node) bool {
			if selector, ok := node.(*ast.SelectorExpr); ok && selector.Sel.Name == "NewOverrides" {
				found = true
			}
			return !found
		})
		if found && !overrideWriters[rel] {
			t.Errorf("%s constructs the override writer and is not an operator's verb; see overrideWriters", rel)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk module: %v", err)
	}
}

// A withdraw takes a record back and asserts nothing in its place: what is in
// force afterwards is the withdraw alone, naming what it withdrew, and the
// meetings it reshapes are the withdrawn record's.
func TestWithdrawTakesARecordBackWithoutAReplacement(t *testing.T) {
	ledger := &memoryLedger{}
	overrides := app.NewOverrides(ledger)
	ctx := context.Background()
	var preferred []app.Recorded
	for _, label := range []string{"aa", "bb"} {
		prefer, err := overrides.Assert(ctx, assertion(domain.OverridePrefer, anchorHash(label)), recordedAt)
		if err != nil {
			t.Fatal(err)
		}
		preferred = append(preferred, prefer)
	}

	for i, prefer := range preferred {
		withdraw := assertion(domain.OverrideWithdraw)
		withdraw.Revokes = prefer.Override.Hash
		recorded, err := overrides.Assert(ctx, withdraw, recordedAt)
		if err != nil {
			t.Fatalf("withdraw %d: Assert() error = %v", i, err)
		}
		if got := strings.Join(recorded.Affected(), ","); got != prefer.Override.Anchors[0] {
			t.Errorf("Affected() = %s, want the withdrawn prefer's capture", got)
		}
	}

	entries, err := overrides.InForce(ctx)
	if err != nil {
		t.Fatalf("InForce() error = %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("in force = %+v, want the two withdraws", entries)
	}
	for _, entry := range entries {
		if entry.Override.Kind != domain.OverrideWithdraw || entry.Revoked == nil || entry.Revoked.Kind != domain.OverridePrefer {
			t.Errorf("entry = %+v, want a withdraw naming the prefer it withdrew", entry)
		}
	}
}

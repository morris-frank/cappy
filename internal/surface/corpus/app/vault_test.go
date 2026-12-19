package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// fakeVault renders files and keeps snapshots per reader, minting cursors in
// order.
type fakeVault struct {
	files     map[string][]VaultFile
	snapshots map[string]map[string]string
	minted    int
	version   string
}

func (f *fakeVault) Version(context.Context) (string, error) { return f.version, nil }

func (f *fakeVault) Files(ctx context.Context) ([]VaultFile, error) {
	reader, _ := ReaderFrom(ctx)
	return f.files[reader], nil
}

func (f *fakeVault) Snapshot(ctx context.Context, cursor string) (map[string]string, bool, error) {
	reader, _ := ReaderFrom(ctx)
	manifest, ok := f.snapshots[reader+"/"+cursor]
	return manifest, ok, nil
}

func (f *fakeVault) Keep(ctx context.Context, manifest map[string]string) (string, error) {
	reader, _ := ReaderFrom(ctx)
	f.minted++
	cursor := fmt.Sprintf("c%d", f.minted)
	if f.snapshots == nil {
		f.snapshots = map[string]map[string]string{}
	}
	f.snapshots[reader+"/"+cursor] = manifest
	return cursor, nil
}

func vaultChanges(t *testing.T, vault Vault, reader, since string) (int, VaultChangesResult) {
	t.Helper()
	endpoint, err := New(console.Default(), NewAnswers(&fakeCorpus{}, nil).WithVault(vault), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/vault?"+url.Values{"cursor": {since}}.Encode(), nil)
	if reader != "" {
		r = r.WithContext(WithReader(r.Context(), reader))
	}
	// A render outrunning vaultRenderWait, as hashing a big file under -race
	// does, is a 503 a desk retries: retried here on the same endpoint, whose
	// render it joins.
	w := httptest.NewRecorder()
	for range 200 {
		w = httptest.NewRecorder()
		if endpoint.Handler().ServeHTTP(w, r); w.Code != http.StatusServiceUnavailable {
			break
		}
	}
	var envelope struct {
		Operation string          `json:"operation"`
		Data      json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &envelope); err != nil {
		t.Fatalf("status %d, body %s: %v", w.Code, w.Body, err)
	}
	var page VaultChangesResult
	if w.Code == http.StatusOK {
		if envelope.Operation != "vault-changes" {
			t.Fatalf("operation %q", envelope.Operation)
		}
		if err := json.Unmarshal(envelope.Data, &page); err != nil {
			t.Fatalf("the payload is not the schema's: %v\n%s", err, envelope.Data)
		}
	}
	return w.Code, page
}

func paths(page VaultChangesResult) []string {
	var out []string
	for _, f := range page.Files {
		out = append(out, f.Path)
	}
	return out
}

// A first sync is the reader's whole vault, reset; asking again from its
// cursor with nothing changed is nothing; a change and a removal are exactly
// those; and another reader's vault is theirs alone.
func TestVaultChangesAreTheReadersOwnSinceTheirCursor(t *testing.T) {
	vault := &fakeVault{files: map[string][]VaultFile{
		"ann@example.com": {
			{Path: "meetings/b.md", Data: []byte("b")},
			{Path: "library/a.md", Data: []byte("a"), Source: "zotero", Kind: "pdf", Date: "2026-11-01"},
		},
		"bob@example.com": {{Path: "meetings/bob.md", Data: []byte("x")}},
	}}

	code, first := vaultChanges(t, vault, "ann@example.com", "")
	if code != http.StatusOK || !first.Reset || first.More || first.Cursor == "" ||
		!slices.Equal(paths(first), []string{"library/a.md", "meetings/b.md"}) {
		t.Fatalf("first sync %d %+v", code, first)
	}
	if f := first.Files[0]; string(f.Data) != "a" || f.Digest != "sha256:ca978112ca1bbdcafac231b39a23dc4da786eff8147c4e72b9807785afee48bb" ||
		f.Source != "zotero" || f.Kind != "pdf" || f.Date != "2026-11-01" {
		t.Fatalf("file %+v", f)
	}

	_, again := vaultChanges(t, vault, "ann@example.com", first.Cursor)
	if again.Reset || len(again.Files)+len(again.Removed) != 0 || again.Cursor != first.Cursor {
		t.Fatalf("an unchanged vault answered %+v", again)
	}

	vault.files["ann@example.com"] = []VaultFile{{Path: "meetings/b.md", Data: []byte("b2")}}
	_, changed := vaultChanges(t, vault, "ann@example.com", first.Cursor)
	if changed.Reset || changed.Since != first.Cursor || changed.Cursor == first.Cursor ||
		!slices.Equal(paths(changed), []string{"meetings/b.md"}) || !slices.Equal(changed.Removed, []string{"library/a.md"}) {
		t.Fatalf("a change answered %+v", changed)
	}

	_, theirs := vaultChanges(t, vault, "bob@example.com", first.Cursor)
	if !theirs.Reset || !slices.Equal(paths(theirs), []string{"meetings/bob.md"}) {
		t.Fatalf("another reader's cursor answered %+v", theirs)
	}
}

// Nobody verified has no vault: refused, never an empty reset a desk would
// prune its whole vault by.
func TestVaultChangesRefuseNobody(t *testing.T) {
	if code, _ := vaultChanges(t, &fakeVault{}, "", ""); code != http.StatusNotFound {
		t.Fatalf("nobody got %d", code)
	}
	if code, _ := vaultChanges(t, nil, "ann@example.com", ""); code != http.StatusNotFound {
		t.Fatalf("a listener with no vault answered %d", code)
	}
}

// A vault over a page's bytes arrives in pages, each asked for by the last's
// next, the cursor the same on every page and every file arriving once.
func TestVaultChangesPage(t *testing.T) {
	big := []byte(strings.Repeat("x", vaultPageBytes/2+1))
	vault := &fakeVault{files: map[string][]VaultFile{"ann@example.com": {
		{Path: "a.md", Data: big}, {Path: "b.md", Data: big}, {Path: "c.md", Data: []byte("c")},
	}}}
	var got []string
	since, cursor := "", ""
	for range 5 {
		_, page := vaultChanges(t, vault, "ann@example.com", since)
		if cursor != "" && page.Cursor != cursor || !page.Reset {
			t.Fatalf("page %+v after cursor %q", page.Cursor, cursor)
		}
		cursor = page.Cursor
		got = append(got, paths(page)...)
		if !page.More {
			break
		}
		since = page.Next
	}
	if !slices.Equal(got, []string{"a.md", "b.md", "c.md"}) {
		t.Fatalf("pages gave %v", got)
	}
}

// A held answer over pages names since, removes only on its first page and
// continues by from~to~offset; a continuation whose snapshot was pruned
// starts the answer again from since.
func TestVaultChangesContinueAHeldAnswer(t *testing.T) {
	big := []byte(strings.Repeat("x", vaultPageBytes/2+1))
	vault := &fakeVault{files: map[string][]VaultFile{"ann@example.com": {
		{Path: "gone.md", Data: []byte("g")},
	}}}
	_, first := vaultChanges(t, vault, "ann@example.com", "")
	vault.files["ann@example.com"] = []VaultFile{{Path: "a.md", Data: big}, {Path: "b.md", Data: big}}

	_, one := vaultChanges(t, vault, "ann@example.com", first.Cursor)
	if one.Reset || one.Since != first.Cursor || !one.More || one.Next != first.Cursor+"~"+one.Cursor+"~1" ||
		!slices.Equal(paths(one), []string{"a.md"}) || !slices.Equal(one.Removed, []string{"gone.md"}) {
		t.Fatalf("first page %+v", one)
	}
	_, two := vaultChanges(t, vault, "ann@example.com", one.Next)
	if two.Reset || two.Since != first.Cursor || two.Cursor != one.Cursor || two.More ||
		!slices.Equal(paths(two), []string{"b.md"}) || len(two.Removed) != 0 {
		t.Fatalf("second page %+v", two)
	}

	delete(vault.snapshots, "ann@example.com/"+one.Cursor)
	_, again := vaultChanges(t, vault, "ann@example.com", one.Next)
	if again.Since != first.Cursor || again.Cursor == one.Cursor || !again.More ||
		!slices.Equal(paths(again), []string{"a.md"}) || !slices.Equal(again.Removed, []string{"gone.md"}) {
		t.Fatalf("a pruned continuation answered %+v", again)
	}
}

// countingVault counts its renders.
type countingVault struct {
	fakeVault
	renders int
}

func (c *countingVault) Files(ctx context.Context) ([]VaultFile, error) {
	c.renders++
	return c.fakeVault.Files(ctx)
}

// A paged answer renders the reader's vault once, not once a page: each
// render is the whole vault (a minute on the 2026-11 corpus).
func TestVaultChangesRenderOncePerAnswer(t *testing.T) {
	big := []byte(strings.Repeat("x", vaultPageBytes/2+1))
	vault := &countingVault{fakeVault: fakeVault{files: map[string][]VaultFile{"ann@example.com": {
		{Path: "a.md", Data: big}, {Path: "b.md", Data: big}, {Path: "c.md", Data: big},
	}}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ctx := WithReader(t.Context(), "ann@example.com")
	pages, since := 0, ""
	for range 5 {
		result, err := answers.VaultChanges(ctx, since)
		for retries := 0; errors.Is(err, ErrVaultRendering) && retries < 200; retries++ {
			result, err = answers.VaultChanges(ctx, since) // a desk retries, joining the render
		}
		if err != nil {
			t.Fatal(err)
		}
		page := result.Data.(VaultChangesResult)
		pages++
		if !page.More {
			break
		}
		since = page.Next
	}
	if pages != 3 || vault.renders != 1 {
		t.Fatalf("%d pages rendered the vault %d times, want 3 pages and 1 render", pages, vault.renders)
	}
}

// failingVault's renders fail until fixed.
type failingVault struct {
	countingVault
	failing bool
}

var errRenderBroke = errors.New("the render broke")

func (f *failingVault) Files(ctx context.Context) ([]VaultFile, error) {
	files, err := f.countingVault.Files(ctx)
	if f.failing {
		return nil, errRenderBroke
	}
	return files, err
}

// A render that fails is the answer's error, keeping no cursor, version or
// render, and the next poll renders again.
func TestVaultChangesAnswerAFailedRenderAsItsError(t *testing.T) {
	vault := &failingVault{failing: true, countingVault: countingVault{fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ann := WithReader(t.Context(), "ann@example.com")
	poll := func() (console.Result, error) {
		result, err := answers.VaultChanges(ann, "")
		for retries := 0; errors.Is(err, ErrVaultRendering) && retries < 200; retries++ {
			result, err = answers.VaultChanges(ann, "")
		}
		return result, err
	}
	if _, err := poll(); !errors.Is(err, errRenderBroke) {
		t.Fatalf("a failed render answered %v, want it", err)
	}
	if vault.minted != 0 || len(answers.versions.by) != 0 || len(answers.renders.by) != 0 {
		t.Fatalf("a failed render kept %d cursors, %d versions, %d renders", vault.minted, len(answers.versions.by), len(answers.renders.by))
	}
	vault.failing = false
	result, err := poll()
	if err != nil || !slices.Equal(paths(result.Data.(VaultChangesResult)), []string{"a.md"}) || vault.renders != 2 {
		t.Fatalf("the poll after a failed render answered %+v, %v after %d renders", result.Data, err, vault.renders)
	}
}

// A one-page answer keeps no render: every desk's routine poll is one, and
// keeping each reader's whole vault ran serve past its memory limit.
func TestVaultChangesKeepNoRenderForAOnePageAnswer(t *testing.T) {
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(&fakeVault{files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}})
	if _, err := answers.VaultChanges(WithReader(t.Context(), "ann@example.com"), ""); err != nil {
		t.Fatal(err)
	}
	if kept := len(answers.renders.by); kept != 0 {
		t.Fatalf("a one-page answer kept %d renders, want none", kept)
	}
}

// A poll under the version its cursor was answered under renders nothing and
// answers that cursor back; a new version, or an unknown one, renders.
func TestVaultChangesRenderNothingUnderAnUnchangedVersion(t *testing.T) {
	vault := &countingVault{fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ctx := WithReader(t.Context(), "ann@example.com")
	poll := func(since string) VaultChangesResult {
		t.Helper()
		result, err := answers.VaultChanges(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		return result.Data.(VaultChangesResult)
	}
	first := poll("")
	if again := poll(first.Cursor); again.Cursor != first.Cursor || len(again.Files) != 0 || vault.renders != 1 {
		t.Fatalf("an unchanged poll answered %+v after %d renders, want the cursor back and 1 render", again, vault.renders)
	}
	if poll("c0"); vault.renders != 2 {
		t.Fatalf("a cursor not the reader's newest rendered %d times in all, want 2", vault.renders)
	}
	vault.version, vault.files["ann@example.com"] = "v2", []VaultFile{{Path: "a.md", Data: []byte("b")}}
	if changed := poll(first.Cursor); len(changed.Files) != 1 || vault.renders != 3 {
		t.Fatalf("a new version answered %+v after %d renders, want a.md and 3 renders", changed, vault.renders)
	}
	vault.version = ""
	last := poll("")
	if poll(last.Cursor); vault.renders != 5 {
		t.Fatalf("an unknown version rendered %d times in all, want 5", vault.renders)
	}
}

// keepingVault keeps each reader's newest cursor and version as a store
// would, beyond any one listener.
type keepingVault struct {
	countingVault
	kept map[string][2]string
}

func (k *keepingVault) KeptVersion(ctx context.Context) (string, string, error) {
	reader, _ := ReaderFrom(ctx)
	return k.kept[reader][0], k.kept[reader][1], nil
}

func (k *keepingVault) KeepVersion(ctx context.Context, cursor, version string) error {
	reader, _ := ReaderFrom(ctx)
	if k.kept == nil {
		k.kept = map[string][2]string{}
	}
	k.kept[reader] = [2]string{cursor, version}
	return nil
}

// After a restart, a poll under the version its cursor was answered under
// renders nothing, as before it: on 2026-11-19 every deploy's first poll
// rendered for 75-100 s and the first ran past the desk's deadline (P3).
// Another reader's record is not theirs.
func TestVaultChangesRenderNothingUnchangedAfterARestart(t *testing.T) {
	vault := &keepingVault{countingVault: countingVault{fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
		"bob@example.com": {{Path: "b.md", Data: []byte("b")}},
	}}}}
	ann, bob := WithReader(t.Context(), "ann@example.com"), WithReader(t.Context(), "bob@example.com")
	result, err := NewAnswers(&fakeCorpus{}, nil).WithVault(vault).VaultChanges(ann, "")
	if err != nil {
		t.Fatal(err)
	}
	first := result.Data.(VaultChangesResult)
	restarted := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	result, err = restarted.VaultChanges(ann, first.Cursor)
	if again := result.Data.(VaultChangesResult); err != nil || again.Cursor != first.Cursor || len(again.Files) != 0 || vault.renders != 1 {
		t.Fatalf("a poll after a restart answered %+v, %v after %d renders, want the cursor back and 1 render", again, err, vault.renders)
	}
	if _, err := restarted.VaultChanges(bob, first.Cursor); err != nil || vault.renders != 2 {
		t.Fatalf("bob's poll on ann's cursor rendered %d times in all, %v; want 2", vault.renders, err)
	}
}

// blockingVault holds every render until release is closed, counting those
// under way at once.
type blockingVault struct {
	fakeVault
	release      chan struct{}
	started      chan struct{}
	now, highest atomic.Int32
	kept         sync.Mutex // fakeVault keeps unguarded
}

func (b *blockingVault) Keep(ctx context.Context, manifest map[string]string) (string, error) {
	b.kept.Lock()
	defer b.kept.Unlock()
	return b.fakeVault.Keep(ctx, manifest)
}

func (b *blockingVault) Snapshot(ctx context.Context, cursor string) (map[string]string, bool, error) {
	b.kept.Lock()
	defer b.kept.Unlock()
	return b.fakeVault.Snapshot(ctx, cursor)
}

func (b *blockingVault) Files(ctx context.Context) ([]VaultFile, error) {
	if n := b.now.Add(1); n > b.highest.Load() {
		b.highest.Store(n)
	}
	defer b.now.Add(-1)
	b.started <- struct{}{}
	<-b.release
	return b.fakeVault.Files(ctx)
}

// Readers' vaults render one at a time, each render being the whole vault in
// memory, and apart from the request: one not done in vaultRenderWait is a
// 503 to retry, a second request joins it rather than render again, and the
// next poll is answered from it without a render (P3, P4).
func TestVaultChangesRenderOneVaultAtATime(t *testing.T) {
	vault := &blockingVault{release: make(chan struct{}), started: make(chan struct{}, 4), fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
		"bob@example.com": {{Path: "b.md", Data: []byte("b")}},
	}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ann := WithReader(t.Context(), "ann@example.com")

	done := make(chan error, 3)
	for _, reader := range []string{"ann@example.com", "ann@example.com", "bob@example.com"} {
		go func() {
			_, err := answers.VaultChanges(WithReader(t.Context(), reader), "")
			done <- err
		}()
	}
	for range 3 {
		if err := <-done; !errors.Is(err, ErrVaultRendering) {
			t.Fatalf("a request on an unfinished render answered %v, want ErrVaultRendering", err)
		}
	}
	gone, cancel := context.WithCancel(ann)
	cancel()
	if _, err := answers.VaultChanges(gone, ""); !errors.Is(err, context.Canceled) {
		t.Errorf("a request that ended answered %v", err)
	}
	close(vault.release)
	result, err := answers.VaultChanges(ann, "")
	if err != nil || !slices.Equal(paths(result.Data.(VaultChangesResult)), []string{"a.md"}) {
		t.Fatalf("the poll after the render answered %+v, %v", result.Data, err)
	}
	if _, err := answers.VaultChanges(WithReader(t.Context(), "bob@example.com"), ""); err != nil {
		t.Fatal(err)
	}
	if n := len(vault.started); n != 2 {
		t.Errorf("%d renders for ann and bob, want one each", n)
	}
	if n := vault.highest.Load(); n != 1 {
		t.Errorf("%d renders ran at once, want 1", n)
	}
}

// A desk at its newest cursor is answered that cursor back while a new
// version renders, stale rather than a 503 (P4).
func TestVaultChangesAnswerTheNewestCursorWhileRendering(t *testing.T) {
	vault := &blockingVault{release: make(chan struct{}), started: make(chan struct{}, 4), fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ann := WithReader(t.Context(), "ann@example.com")
	go func() { <-vault.started; vault.release <- struct{}{} }()
	result, err := answers.VaultChanges(ann, "")
	if err != nil {
		t.Fatal(err)
	}
	first := result.Data.(VaultChangesResult)
	vault.version = "v2"
	result, err = answers.VaultChanges(ann, first.Cursor)
	if again := result.Data.(VaultChangesResult); err != nil || again.Cursor != first.Cursor || len(again.Files) != 0 {
		t.Fatalf("a poll at the newest cursor while rendering answered %+v, %v", again, err)
	}
	if _, err := answers.VaultChanges(ann, "c0"); !errors.Is(err, ErrVaultRendering) {
		t.Fatalf("a cursor behind answered %v while rendering, want ErrVaultRendering", err)
	}
	close(vault.release)
}

// A render not done in time is a 503 a desk retries after Retry-After,
// never the 500 of 2026-11-19's abandoned renders.
func TestVaultChangesUnfinishedRenderIsRetryLater(t *testing.T) {
	vault := &blockingVault{release: make(chan struct{}), started: make(chan struct{}, 1), fakeVault: fakeVault{files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	defer close(vault.release)
	endpoint, err := New(console.Default(), NewAnswers(&fakeCorpus{}, nil).WithVault(vault), slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	if err != nil {
		t.Fatal(err)
	}
	r := httptest.NewRequestWithContext(WithReader(t.Context(), "ann@example.com"), http.MethodGet, "/v1/vault?cursor=", nil)
	w := httptest.NewRecorder()
	endpoint.Handler().ServeHTTP(w, r)
	if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" {
		t.Fatalf("an unfinished render answered %d, Retry-After %q", w.Code, w.Header().Get("Retry-After"))
	}
}

// An unknown version with nothing kept is no unchanged vault: a first sync
// renders rather than answer an empty cursor back.
func TestVaultChangesRenderAFirstSyncUnderAnUnknownVersion(t *testing.T) {
	vault := &keepingVault{countingVault: countingVault{fakeVault: fakeVault{files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}}
	result, err := NewAnswers(&fakeCorpus{}, nil).WithVault(vault).VaultChanges(WithReader(t.Context(), "ann@example.com"), "")
	if page := result.Data.(VaultChangesResult); err != nil || !page.Reset || len(page.Files) != 1 {
		t.Fatalf("a first sync under an unknown version answered %+v, %v", page, err)
	}
}

// A render under an unknown version (a continuation whose render this
// listener no longer holds, or no index) is answered to the retry after it
// finishes, never begun again by every retry, each then a 503 (P4).
func TestVaultChangesAnswerAFinishedRenderUnderAnUnknownVersion(t *testing.T) {
	vault := &blockingVault{release: make(chan struct{}), started: make(chan struct{}, 2), fakeVault: fakeVault{files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	defer close(vault.release)
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ann := WithReader(t.Context(), "ann@example.com")
	if _, err := answers.VaultChanges(ann, ""); !errors.Is(err, ErrVaultRendering) {
		t.Fatalf("an unfinished render answered %v, want ErrVaultRendering", err)
	}
	vault.release <- struct{}{}
	for finished := false; !finished; {
		answers.flights.mu.Lock()
		finished = answers.flights.by["ann@example.com"].finished()
		answers.flights.mu.Unlock()
	}
	result, err := answers.VaultChanges(ann, "")
	if err != nil || !slices.Equal(paths(result.Data.(VaultChangesResult)), []string{"a.md"}) {
		t.Fatalf("the retry after the render answered %+v, %v", result.Data, err)
	}
}

// A render the vault outran is still answered to the retry after it
// finishes, never discarded for another that the desk cannot wait out either.
func TestVaultChangesAnswerAFinishedRenderTheVaultOutran(t *testing.T) {
	vault := &blockingVault{release: make(chan struct{}), started: make(chan struct{}, 2), fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	defer close(vault.release)
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault)
	ann := WithReader(t.Context(), "ann@example.com")
	if _, err := answers.VaultChanges(ann, ""); !errors.Is(err, ErrVaultRendering) {
		t.Fatalf("an unfinished render answered %v, want ErrVaultRendering", err)
	}
	vault.release <- struct{}{}
	for finished := false; !finished; {
		answers.flights.mu.Lock()
		finished = answers.flights.by["ann@example.com"].finished()
		answers.flights.mu.Unlock()
	}
	vault.version = "v2"
	result, err := answers.VaultChanges(ann, "")
	if err != nil || !slices.Equal(paths(result.Data.(VaultChangesResult)), []string{"a.md"}) {
		t.Fatalf("the retry after a render the vault outran answered %+v, %v", result.Data, err)
	}
}

// Under WithVaultRenderEvery a version that moves again soon after an answer
// answers the reader's newest cursor back, stale, rendering nothing; another
// cursor, or one past the interval, renders as before.
func TestVaultChangesRenderAChangingVaultOncePerInterval(t *testing.T) {
	vault := &countingVault{fakeVault: fakeVault{version: "v1", files: map[string][]VaultFile{
		"ann@example.com": {{Path: "a.md", Data: []byte("a")}},
	}}}
	answers := NewAnswers(&fakeCorpus{}, nil).WithVault(vault).WithVaultRenderEvery(time.Hour)
	ctx := WithReader(t.Context(), "ann@example.com")
	poll := func(since string) VaultChangesResult {
		t.Helper()
		result, err := answers.VaultChanges(ctx, since)
		if err != nil {
			t.Fatal(err)
		}
		return result.Data.(VaultChangesResult)
	}
	first := poll("")
	vault.version, vault.files["ann@example.com"] = "v2", []VaultFile{{Path: "a.md", Data: []byte("b")}}
	if stale := poll(first.Cursor); stale.Cursor != first.Cursor || len(stale.Files) != 0 || vault.renders != 1 {
		t.Fatalf("a change inside the interval answered %+v after %d renders, want the cursor back and 1 render", stale, vault.renders)
	}
	if poll("c0"); vault.renders != 2 {
		t.Fatalf("a cursor not the reader's newest rendered %d times in all, want 2", vault.renders)
	}
	answers.renderEvery = 0
	if changed := poll(first.Cursor); len(changed.Files) != 1 || vault.renders != 3 {
		t.Fatalf("past the interval answered %+v after %d renders, want a.md and 3 renders", changed, vault.renders)
	}
}

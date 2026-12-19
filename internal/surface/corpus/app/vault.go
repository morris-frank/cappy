package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
)

// vaultChangesVersion is schemas/vault-changes.schema.json's schemaVersion.
const vaultChangesVersion = 1

// VaultChangesResult is vault-changes' payload, schemas/vault-changes.schema.json
// field for field; schemas/vault_changes_test.go maps the two.
type VaultChangesResult struct {
	SchemaVersion int               `json:"schemaVersion"`
	Since         string            `json:"since"`
	Cursor        string            `json:"cursor"`
	Reset         bool              `json:"reset"`
	More          bool              `json:"more"`
	Next          string            `json:"next,omitempty"`
	Files         []VaultChangeFile `json:"files"`
	Removed       []string          `json:"removed"`
}

// VaultChangeFile is one file of a VaultChangesResult, the schema's $defs file.
type VaultChangeFile struct {
	Path       string     `json:"path"`
	Digest     string     `json:"digest"`
	Data       []byte     `json:"data"`
	Source     string     `json:"source,omitempty"`
	Kind       string     `json:"kind,omitempty"`
	CapturedAt *time.Time `json:"capturedAt,omitempty"`
	Date       string     `json:"date,omitempty"`
}

// vaultPageBytes bounds the bytes one vault-changes page carries before
// base64, under Cloud Run's 32 MiB response over HTTP/1 once encoded; a file
// over it still arrives, alone on its page.
const vaultPageBytes = 16 << 20

// Vault is a reader's vault as hosted renders it, for the reader the context
// carries and no other, as Custody has no method that takes one.
type Vault interface {
	// Files is every file the reader's vault holds, rendered now into an
	// empty vault root: what `cappy capture render` wrote from a local copy.
	Files(ctx context.Context) ([]VaultFile, error)
	// Snapshot is the manifest, path to digest, Keep kept for the reader
	// under cursor, and false where it holds none.
	Snapshot(ctx context.Context, cursor string) (map[string]string, bool, error)
	// Keep keeps manifest for the reader and answers the cursor it is under.
	Keep(ctx context.Context, manifest map[string]string) (string, error)
	// Version names everything Files reads for the reader, read cheaply: two
	// renders under one Version are the same files. "" is unknown, and an
	// answer under it renders.
	Version(ctx context.Context) (string, error)
}

// VaultFile is one file of a reader's vault: where under the vault root it
// lands and its bytes, and for an item's file the capture facts [fetch]
// scope and retention read on the desk. A PDF's bytes are read only for the
// page that carries them: Data is then nil, Digest their content hash and
// Read reads them.
type VaultFile struct {
	Path       string
	Data       []byte
	Digest     string
	Read       func(ctx context.Context) ([]byte, error)
	Source     string
	Kind       string
	Date       string
	CapturedAt time.Time
}

// WithVault binds the vault vault-changes answers from; unbound, it is
// refused as nobody's is.
func (a *Answers) WithVault(vault Vault) *Answers {
	a.vault = vault
	return a
}

// WithVaultRenderEvery has a reader's newest cursor answered back, stale, for
// every after the answer that minted it, though the version moved: VaultRenderEvery
// on serve. Unset, every change renders at the next poll.
func (a *Answers) WithVaultRenderEvery(every time.Duration) *Answers {
	a.renderEvery = every
	return a
}

// VaultRenderEvery is how often serve renders one reader's vault while it
// keeps changing: a desk's push of ~900 sessions moved every version each
// minute, and back-to-back renders of a 26k-file vault held serve until Cloud
// Run answered its web pages 429 (2026-12-02). A desk's vault lags a burst by
// this much at most.
const VaultRenderEvery = 15 * time.Minute

// VaultChanges answers vault-changes: every file the reader's vault gained or
// changed since the cursor they name, and every path it lost, in pages. A
// since hosted holds no snapshot of, or none, is a reset: the whole vault. A
// continuation (next) names both ends, so every page of one answer is
// relative to the same two snapshots; a file is sent as rendered when the
// answer began where this listener still holds that render, else as rendered
// now, so one that changed between pages arrives changed and its digest
// differs from the cursor's, which the next answer then sends again.
//
// Nobody verified, or a listener with no vault, is ErrNotFound and never an
// empty reset, which a desk would take as a vault emptied and prune.
func (a *Answers) VaultChanges(ctx context.Context, since string) (console.Result, error) {
	reader, known := ReaderFrom(ctx)
	if !known || a.vault == nil {
		return console.Result{}, ErrNotFound
	}
	from, to, offset := parseVaultSince(since)
	version, skip, err := a.answerVersion(ctx, reader, from, to)
	if err != nil {
		return console.Result{}, err
	}
	if skip {
		return unchangedSince(from), nil
	}
	rendered, current, version, err := a.answerRender(ctx, reader, to, version)
	if errors.Is(err, ErrVaultRendering) && to == "" && from != "" && from == a.newest(ctx, reader) {
		// Stale while it renders: the desk holds the newest render answered,
		// and the next poll answers from the one under way.
		return unchangedSince(from), nil
	}
	if err != nil {
		return console.Result{}, err
	}
	old, held, err := a.snapshot(ctx, from)
	if err != nil {
		return console.Result{}, err
	}
	if to == "" && held && maps.Equal(old, current) {
		a.putVersion(ctx, reader, from, version)
		return unchangedSince(from), nil
	}
	to, target, kept, err := a.vaultTarget(ctx, to, current)
	if err != nil {
		return console.Result{}, err
	}
	if !kept {
		// Pruned between pages: start the answer again from since.
		return a.VaultChanges(ctx, from)
	}
	if version != "" {
		a.putVersion(ctx, reader, to, version)
	}
	page, err := changesPage(ctx, rendered, old, target, held, from, to, offset)
	if err != nil {
		return console.Result{}, err
	}
	// Only a page with more to come keeps the render: a desk's routine poll is
	// one page, and keeping its whole vault per reader ran serve out of memory.
	if page.More {
		a.renders.put(reader, to, rendered)
	}
	return vaultResult(page), nil
}

// answerVersion is the version a fresh answer runs under, and whether from
// was answered under it already or too recently to render again; a
// continuation (to set) reads none. It is read before the render, so one that
// changes in between is a newer render under an older version: the next
// answer renders again, and none is ever skipped.
func (a *Answers) answerVersion(ctx context.Context, reader, from, to string) (string, bool, error) {
	if to != "" {
		return "", false, nil
	}
	version, err := a.vault.Version(ctx)
	if err != nil {
		return "", false, fmt.Errorf("read the vault's version: %w", err)
	}
	return version, a.unchanged(ctx, reader, from, version) || a.versions.recent(reader, from, a.renderEvery), nil
}

// answerRender is the render an answer slices, its manifest and the version
// the answer records: a continuation's render kept under to, with no
// manifest, else renderVault's, whose version, read before it began, a fresh
// answer records in place of version.
func (a *Answers) answerRender(ctx context.Context, reader, to, version string) (map[string]VaultFile, map[string]string, string, error) {
	if rendered := a.renders.get(reader, to); rendered != nil {
		return rendered, nil, version, nil
	}
	render, err := a.renderVault(ctx, reader, version)
	if err != nil {
		return nil, nil, version, err
	}
	if to == "" {
		version = render.version
	}
	return render.files, render.current, version, nil
}

// changesPage is the page of the answer from old to target at offset: since
// and, on its first page, the removals where old is held, else a reset; and
// the changed files from offset as rendered.
func changesPage(ctx context.Context, rendered map[string]VaultFile, old, target map[string]string, held bool, from, to string, offset int) (VaultChangesResult, error) {
	page := VaultChangesResult{Cursor: to, Reset: !held}
	if held {
		page.Since = from
		if offset == 0 {
			page.Removed = removedPaths(old, target)
		}
	}
	err := fillVaultPage(ctx, &page, rendered, changedPaths(old, target), from, offset)
	return page, err
}

// unchangedSince answers from back with nothing changed.
func unchangedSince(from string) console.Result {
	return vaultResult(VaultChangesResult{Since: from, Cursor: from})
}

// ErrVaultRendering is a vault whose render is under way and not done in
// vaultRenderWait: the endpoint's 503, which a desk retries and, failing
// that, leaves its vault as it was until the next poll.
var ErrVaultRendering = errors.New("corpus: the vault is still rendering")

// vaultRenderWait is how long an answer waits for its reader's render; a
// render is 45-110 s on the 2026-11 corpus and runs on without the request.
const vaultRenderWait = 250 * time.Millisecond

// vaultRenderTimeout bounds one render no request waits on.
const vaultRenderTimeout = 10 * time.Minute

// renderVault is the reader's render under version: one finished under it
// and not yet answered from, else the one under way or a new one, waited on
// for vaultRenderWait. A render runs apart from the request that began it,
// one per reader, so a desk whose request ends leaves it to finish for the
// next poll rather than start another (P3, P4: on 2026-11-19 abandoned
// renders piled up behind 100 s requests and answered 500).
func (a *Answers) renderVault(ctx context.Context, reader, version string) (*vaultFlight, error) {
	f := a.flights.join(reader, version, func(f *vaultFlight) {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), vaultRenderTimeout)
		defer cancel()
		began := time.Now()
		f.files, f.current, f.err = a.renderNow(ctx)
		// Its request's line has logged by now, so the render logs its own.
		slog.InfoContext(ctx, "corpus surface: a vault rendered", "ms", time.Since(began).Milliseconds(), "files", len(f.files), "err", f.err)
	})
	select {
	case <-f.done:
	case <-time.After(vaultRenderWait):
		return nil, ErrVaultRendering
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	a.flights.take(reader, f)
	return f, f.err
}

// renderNow is the reader's vault rendered now, by path, and its manifest
// of path to digest.
//
// One at a time: each render is gigabytes, and desks rendering together after
// a pass changed every Version ran serve out of its 4 GiB (each OOM restart
// of 2026-11-16 to -19 followed a run of /v1/vault renders).
func (a *Answers) renderNow(ctx context.Context) (map[string]VaultFile, map[string]string, error) {
	select {
	case a.rendering <- struct{}{}:
		defer func() { <-a.rendering }()
	case <-ctx.Done():
		return nil, nil, ctx.Err()
	}
	files, err := a.vault.Files(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("render the vault: %w", err)
	}
	rendered := make(map[string]VaultFile, len(files))
	current := make(map[string]string, len(files))
	for _, f := range files {
		rendered[f.Path] = f
		current[f.Path] = f.digest()
	}
	return rendered, current, nil
}

// vaultFlights is, per reader, the render under way or finished and not yet
// answered from: held no longer than vaultRenderKeep, as a whole vault each.
type vaultFlights struct {
	mu sync.Mutex
	by map[string]*vaultFlight
}

// vaultFlight is one render under the version read before it began; done
// closes once files, current and err are set.
type vaultFlight struct {
	version string
	done    chan struct{}
	at      time.Time
	files   map[string]VaultFile
	current map[string]string
	err     error
}

// join is reader's render to answer version from: under way or finished,
// whatever its version, which the answer then records, so the next poll
// renders again; else render, begun now. A finished render is answered even
// under a version moved since: renders run 100-120 s and a desk waits 60 s,
// so discarding one that the vault outran began another every poll and no
// desk synced while the vault kept changing (2026-12-09).
func (v *vaultFlights) join(reader, version string, render func(*vaultFlight)) *vaultFlight {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.by == nil {
		v.by = map[string]*vaultFlight{}
	}
	for other, f := range v.by {
		if f.finished() && time.Since(f.at) >= vaultRenderKeep {
			delete(v.by, other)
		}
	}
	if f, ok := v.by[reader]; ok && (!f.finished() || f.err == nil) {
		return f
	}
	f := &vaultFlight{version: version, done: make(chan struct{})}
	v.by[reader] = f
	go func() {
		render(f)
		v.mu.Lock()
		f.at = time.Now()
		close(f.done)
		v.mu.Unlock()
	}()
	return f
}

// take drops f, answered from, unless another has taken its place.
func (v *vaultFlights) take(reader string, f *vaultFlight) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.by[reader] == f {
		delete(v.by, reader)
	}
}

// finished is whether f's render is done; under vaultFlights' lock.
func (f *vaultFlight) finished() bool {
	select {
	case <-f.done:
		return true
	default:
		return false
	}
}

// vaultRenderKeep is how long a listener keeps the render an answer began
// from, for the pages that continue it.
const vaultRenderKeep = 15 * time.Minute

// vaultRenders keeps, per reader, the render under the answer's cursor, so a
// continuation slices it rather than rendering the whole vault again: that
// render is 45-60s on the 2026-11 corpus, and a reset of ~15k files is ~100
// pages. A miss (another instance, or kept too long) renders now, as before.
type vaultRenders struct {
	mu sync.Mutex
	by map[string]vaultRender
}

type vaultRender struct {
	cursor string
	files  map[string]VaultFile
	at     time.Time
}

// get is reader's render under cursor, nil for none.
func (r *vaultRenders) get(reader, cursor string) map[string]VaultFile {
	r.mu.Lock()
	defer r.mu.Unlock()
	if kept, ok := r.by[reader]; ok && cursor != "" && kept.cursor == cursor && time.Since(kept.at) < vaultRenderKeep {
		return kept.files
	}
	return nil
}

// put keeps files as reader's render under cursor, one per reader, and drops
// every reader's kept too long.
func (r *vaultRenders) put(reader, cursor string, files map[string]VaultFile) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.by == nil {
		r.by = map[string]vaultRender{}
	}
	for other, kept := range r.by {
		if time.Since(kept.at) >= vaultRenderKeep {
			delete(r.by, other)
		}
	}
	if kept, ok := r.by[reader]; ok && kept.cursor == cursor {
		return
	}
	r.by[reader] = vaultRender{cursor: cursor, files: files, at: time.Now()}
}

// vaultVersions keeps, per reader, the Version their newest cursor was
// answered under, so a desk's poll with nothing changed renders nothing: a
// render is the whole vault, 45-60s and gigabytes on the 2026-11 corpus, and
// every desk polls about once a minute. A miss (another instance, a restart)
// renders, as before.
type vaultVersions struct {
	mu sync.Mutex
	by map[string]vaultVersion
}

type vaultVersion struct {
	cursor, version string
	at              time.Time
}

// unchanged is whether cursor is reader's newest and was answered under
// version; never for an unknown version.
func (v *vaultVersions) unchanged(reader, cursor, version string) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	kept, ok := v.by[reader]
	return ok && version != "" && cursor != "" && kept.cursor == cursor && kept.version == version
}

// recent is whether cursor is reader's newest and was answered less than
// every ago.
func (v *vaultVersions) recent(reader, cursor string, every time.Duration) bool {
	v.mu.Lock()
	defer v.mu.Unlock()
	kept, ok := v.by[reader]
	return ok && cursor != "" && kept.cursor == cursor && time.Since(kept.at) < every
}

// put records cursor as reader's newest, answered under version.
func (v *vaultVersions) put(reader, cursor, version string) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.by == nil {
		v.by = map[string]vaultVersion{}
	}
	v.by[reader] = vaultVersion{cursor, version, time.Now()}
}

// VaultVersionKeeper is a Vault that also keeps the reader's newest cursor and
// the version it was answered under beyond this listener, so the first poll
// after a restart that changed nothing is answered without a render (P3).
type VaultVersionKeeper interface {
	KeptVersion(ctx context.Context) (cursor, version string, err error)
	KeepVersion(ctx context.Context, cursor, version string) error
}

// unchanged is vaultVersions' unchanged, falling back to what the vault kept;
// an unreadable record is unknown, and the answer renders.
func (a *Answers) unchanged(ctx context.Context, reader, cursor, version string) bool {
	if a.versions.unchanged(reader, cursor, version) {
		return true
	}
	keeper, ok := a.vault.(VaultVersionKeeper)
	if !ok || cursor == "" || version == "" {
		return false
	}
	keptCursor, keptVersion, err := keeper.KeptVersion(ctx)
	if err != nil || keptCursor != cursor || keptVersion != version {
		return false
	}
	a.versions.put(reader, cursor, version)
	return true
}

// newest is the cursor reader was last answered, here or where the vault
// keeps it; "" for none known.
func (a *Answers) newest(ctx context.Context, reader string) string {
	a.versions.mu.Lock()
	kept, ok := a.versions.by[reader]
	a.versions.mu.Unlock()
	if ok {
		return kept.cursor
	}
	if keeper, ok := a.vault.(VaultVersionKeeper); ok {
		if cursor, _, err := keeper.KeptVersion(ctx); err == nil {
			return cursor
		}
	}
	return ""
}

// putVersion records cursor as reader's newest, here and where the vault
// keeps it; a record that fails to keep costs only a render after a restart.
func (a *Answers) putVersion(ctx context.Context, reader, cursor, version string) {
	a.versions.put(reader, cursor, version)
	if keeper, ok := a.vault.(VaultVersionKeeper); ok {
		_ = keeper.KeepVersion(ctx, cursor, version)
	}
}

// vaultTarget is the snapshot an answer runs to and its cursor: current,
// kept now, for a fresh answer; a continuation's to, false once pruned.
func (a *Answers) vaultTarget(ctx context.Context, to string, current map[string]string) (string, map[string]string, bool, error) {
	if to != "" {
		target, kept, err := a.snapshot(ctx, to)
		return to, target, kept, err
	}
	to, err := a.vault.Keep(ctx, current)
	if err != nil {
		return "", nil, false, fmt.Errorf("keep the vault's snapshot: %w", err)
	}
	return to, current, true, nil
}

// changedPaths is every path of target whose digest old lacks, sorted.
func changedPaths(old, target map[string]string) []string {
	var changed []string
	for path, digest := range target {
		if old[path] != digest {
			changed = append(changed, path)
		}
	}
	slices.Sort(changed)
	return changed
}

// removedPaths is every path of old target lacks, sorted.
func removedPaths(old, target map[string]string) []string {
	var removed []string
	for path := range old {
		if _, kept := target[path]; !kept {
			removed = append(removed, path)
		}
	}
	slices.Sort(removed)
	return removed
}

// fillVaultPage adds changed's files from offset to page as rendered now, up
// to vaultPageBytes, and where some remain the from~to~offset that continues.
func fillVaultPage(ctx context.Context, page *VaultChangesResult, rendered map[string]VaultFile, changed []string, from string, offset int) error {
	size, at := 0, offset
	for ; at < len(changed); at++ {
		f, ok := rendered[changed[at]]
		if !ok {
			continue // gone since the snapshot: the next answer removes it
		}
		data := f.Data
		if data == nil && f.Read != nil {
			var err error
			if data, err = f.Read(ctx); err != nil {
				return fmt.Errorf("read %s: %w", f.Path, err)
			}
		}
		if size > 0 && size+len(data) > vaultPageBytes {
			break
		}
		size += len(data)
		page.Files = append(page.Files, wireFile(f, data))
	}
	if at < len(changed) {
		page.More, page.Next = true, from+"~"+page.Cursor+"~"+strconv.Itoa(at)
	}
	return nil
}

// snapshot is the reader's manifest under cursor, false for none or "".
func (a *Answers) snapshot(ctx context.Context, cursor string) (map[string]string, bool, error) {
	if cursor == "" {
		return nil, false, nil
	}
	manifest, held, err := a.vault.Snapshot(ctx, cursor)
	if err != nil {
		return nil, false, fmt.Errorf("read the vault's snapshot: %w", err)
	}
	return manifest, held, nil
}

// parseVaultSince reads since: a cursor, or a continuation's from~to~offset.
// A continuation that does not parse is read as a cursor nothing holds,
// which is a reset.
func parseVaultSince(since string) (from, to string, offset int) {
	parts := strings.Split(since, "~")
	if len(parts) != 3 {
		return since, "", 0
	}
	offset, err := strconv.Atoi(parts[2])
	if err != nil || offset < 0 || parts[1] == "" {
		return since, "", 0
	}
	return parts[0], parts[1], offset
}

// digest is the file's content hash, as given or of its bytes.
func (f VaultFile) digest() string {
	if f.Data == nil && f.Digest != "" {
		return f.Digest
	}
	return contenthash.String(string(f.Data))
}

func wireFile(f VaultFile, data []byte) VaultChangeFile {
	wire := VaultChangeFile{
		Path:   f.Path,
		Digest: contenthash.String(string(data)),
		Data:   data,
		Source: f.Source,
		Kind:   f.Kind,
		Date:   f.Date,
	}
	if !f.CapturedAt.IsZero() {
		at := f.CapturedAt.UTC()
		wire.CapturedAt = &at
	}
	return wire
}

func vaultResult(page VaultChangesResult) console.Result {
	page.SchemaVersion = vaultChangesVersion
	page.Files, page.Removed = orEmpty(page.Files), orEmpty(page.Removed)
	summary := fmt.Sprintf("%d files and %d removals", len(page.Files), len(page.Removed))
	if page.More {
		summary += ", more to come"
	}
	return answered("vault-changes", summary, page)
}

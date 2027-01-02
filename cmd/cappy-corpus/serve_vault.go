package main

import (
	"bytes"
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakenote "github.com/morris-frank/cappy/internal/intake/adapter/note"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/okf"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/publish/adapter/vault"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// vaultPrefix is where serve keeps each reader's vault snapshots, one object
// per cursor under the hash of their address, outside intake/ so no reader of
// custody meets one. A cursor is its snapshot's key: when it was kept, then
// random, so vaultSnapshotAge can be read off the key alone.
const vaultPrefix = "vault/"

// vaultSnapshotAge is how long a snapshot outlives the one after it: a desk
// whose cursor has gone is answered a reset, which costs a whole vault's
// bytes once and loses nothing.
const vaultSnapshotAge = 30 * 24 * time.Hour

// Files renders the reader's vault into an empty directory as `cappy capture
// render` rendered a local copy, and answers every file in it: each meeting
// document Holdings gives the reader, through the Republisher, and each
// library item it lists, its projection note or else the note serve draws,
// through intake's note publisher. Holdings is the one place the reader's
// access is decided, so what it stops giving arrives as a removal. A PDF is
// rendered as a stand-in and answered as the capture's bytes, read only for
// the page that sends it. Retention and [fetch] scope stay the desk's. A corpus
// admin syncs everything their grant lets them read on the page too.
func (p teamCorpus) Files(ctx context.Context) ([]corpusapp.VaultFile, error) {
	data, err := dataStore()
	if err != nil {
		return nil, err
	}
	done := steptrace.Step(ctx, "vault.holdings")
	held, err := p.Holdings(ctx)
	done()
	if err != nil {
		return nil, err
	}
	root, err := os.MkdirTemp("", "vault-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(root) }()
	out := localfs.New(root)

	done = steptrace.Step(ctx, "vault.documents")
	documents, err := vaultDocuments(ctx, data, held.Documents)
	done()
	if err != nil {
		return nil, err
	}
	lexicon, err := teamLexicon()
	if err != nil {
		return nil, err
	}
	done = steptrace.Step(ctx, "vault.republish")
	_, err = meetingapp.NewRepublisher(documents, overridestore.New(data), notePublisher{note.New(vault.New(out)).WithLexicon(lexicon)}).Republish(ctx)
	done()
	if err != nil {
		return nil, fmt.Errorf("render the meetings: %w", err)
	}
	done = steptrace.Step(ctx, "vault.items")
	items, err := p.vaultItems(ctx, data, held)
	done()
	if err != nil {
		return nil, err
	}
	defer steptrace.Step(ctx, "vault.publish")()
	notes := intakenote.New(vault.New(out), out)
	described := map[string]corpusapp.VaultFile{}
	for _, item := range items {
		published, err := notes.Publish(ctx, item)
		if err != nil {
			slog.WarnContext(ctx, "corpus surface: a library note was left out of a vault", "err", err)
			continue
		}
		about := corpusapp.VaultFile{
			Source:     string(item.Capture.Intake.Source.Kind),
			Kind:       item.Capture.Intake.Artifact.Kind,
			CapturedAt: item.Capture.Intake.CapturedAt,
			Date:       okf.Value(item.Note, "date"),
		}
		described[filepath.ToSlash(strings.TrimPrefix(published.Path, root+string(filepath.Separator)))] = about
		if published.Attachment != "" {
			pdf, key := about, item.Capture.Key
			pdf.Digest = item.Capture.Intake.Artifact.ContentHash
			pdf.Read = func(ctx context.Context) ([]byte, error) {
				object, err := data.Get(ctx, key)
				return object.Data, err
			}
			described[published.Attachment] = pdf
		}
	}
	files, err := vaultFilesIn(root, described)
	if err != nil {
		return nil, err
	}
	sessions, err := vaultSessions(ctx, data, held.Captures)
	return append(files, sessions...), err
}

// vaultSessions is each agent session among held as the file it lands as in
// the vault, its newest capture's JSONL as custody holds it, the bytes read
// only for the page that sends them, as a PDF's are: a desk's sessions are
// gigabytes. A resumed session's earlier captures are not its own files.
func vaultSessions(ctx context.Context, data objectstore.Reader, held []corpusapp.HeldCapture) ([]corpusapp.VaultFile, error) {
	defer steptrace.Step(ctx, "vault.sessions")()
	var keys []string
	for _, c := range held {
		if intakedomain.SourceKind(c.Source) == intakedomain.SourceKindSessions {
			keys = append(keys, c.Key)
		}
	}
	captures := artifactstore.NewReader(data)
	read, err := readEach(ctx, "session", len(keys), func(i int) (intakedomain.StoredCapture, error) {
		capture, err := captures.Capture(ctx, keys[i])
		return intakedomain.StoredCapture{Key: keys[i], Intake: capture}, err
	})
	if err != nil {
		return nil, err
	}
	newest := map[string]intakedomain.StoredCapture{}
	for _, c := range read {
		locator := c.Intake.Source.Locator
		if held, ok := newest[locator]; !ok || cmp.Or(c.Intake.CapturedAt.Compare(held.Intake.CapturedAt), strings.Compare(c.Key, held.Key)) > 0 {
			newest[locator] = c
		}
	}
	files := make([]corpusapp.VaultFile, 0, len(newest))
	taken := map[string]bool{}
	for _, locator := range slices.Sorted(maps.Keys(newest)) {
		c := newest[locator]
		names := slices.DeleteFunc(intakenote.SessionFiles(c.Intake), func(name string) bool { return taken[name] })
		if len(names) == 0 {
			slog.WarnContext(ctx, "corpus surface: a session was left out of a vault: each name it may take is another's", "key", c.Key)
			continue
		}
		taken[names[0]] = true
		key := c.Key
		files = append(files, corpusapp.VaultFile{
			Path:       names[0],
			Digest:     c.Intake.Artifact.ContentHash,
			Source:     string(c.Intake.Source.Kind),
			Kind:       c.Intake.Artifact.Kind,
			CapturedAt: c.Intake.CapturedAt,
			Date:       intakenote.SessionDay(c.Intake),
			Read: func(ctx context.Context) ([]byte, error) {
				object, err := data.Get(ctx, key)
				return object.Data, err
			},
		})
	}
	return files, nil
}

// Version names what Files reads for the reader: the index Holdings and the
// drawn notes come from, the reader's Holdings under it (a document named by
// its hash, a projection note by its digest, the reader's hides applied), and
// the override records the Republisher reads live. A capture's sidecar is
// read live too, but a correction is followed by a pass, which changes the
// index. Without an index, on the live projection, it is unknown.
//
// The notes' digests and the override records are as vaultListings last
// listed them, as the index is as last read, so a desk's poll with nothing
// changed reads nothing from the bucket (P3).
func (p teamCorpus) Version(ctx context.Context) (string, error) {
	if p.index == nil {
		return "", nil
	}
	index, err := p.index.version(ctx)
	if err != nil || index == "" {
		return "", err
	}
	held, err := p.holdings(ctx, nil)
	if err != nil {
		return "", err
	}
	notes, overrides, err := p.index.listings.held(ctx, p.index.data)
	if err != nil {
		return "", err
	}
	withNotesIn(held.Captures, notes)
	encoded, err := json.Marshal(struct {
		Render    int `json:",omitzero"`
		Index     string
		Holdings  corpusapp.Holdings
		Overrides []string
	}{vaultRender, index, held, overrides})
	if err != nil {
		return "", err
	}
	return contenthash.String(string(encoded)), nil
}

// vaultRender is the version of how Files renders what it reads, in
// Version so a change to it reaches every desk at the next poll rather than
// at the index's next change: 1 folds a paper's full text into its note
// (intakenote.OnePerPaper), so a desk's hash-suffixed duplicate goes; 2
// renders Slack and HubSpot into Slack/ and HubSpot/ under
// date-first names, so each desk's conversations/ arrives as removals; 3
// adds each agent session the reader may read, as its JSONL, in sessions/; 4
// moves Zotero's library/ to Zotero/, named for its source as the others are.
const vaultRender = 4

// vaultListingFresh is how long Version answers from the listings it holds
// before it lists again, beside the answer rather than before it: extractions/
// is ~9 listing pages, 0.6-1 s of every desk's minutely poll (2026-11-19). A
// note or override changed is seen a refresh later, never skipped: the render
// that follows reads them live, and the version moves once they are listed.
const vaultListingFresh = 30 * time.Second

// vaultListings is the bucket's listings Version reads, shared by every
// reader: each projection note's digest and the override records' names.
// Only the first is waited on; a stale one is answered while the next is
// listed, one at a time, as corpusIndex does the index.
//
// records is each override record those names name, read once: a name holds
// one record for good, so a meeting's page reads none of the ~150 once warm
// (P2). One this serve writes is held at once (wrote), and kept through a
// listing begun before it.
type vaultListings struct {
	mu         sync.Mutex
	at         time.Time
	notes      map[string]objectstore.Digest
	overrides  []string
	refreshing bool
	records    map[string]meetingdomain.Override
}

// held is the listings held, listed now where none are.
func (l *vaultListings) held(ctx context.Context, data objectstore.Store) (map[string]objectstore.Digest, []string, error) {
	l.mu.Lock()
	if l.at.IsZero() {
		l.mu.Unlock()
		return l.list(ctx, data)
	}
	notes, overrides := l.notes, l.overrides
	if time.Since(l.at) >= vaultListingFresh && !l.refreshing {
		l.refreshing = true
		go func() {
			ctx, cancel := context.WithTimeout(context.Background(), corpusIndexRefresh)
			defer cancel()
			if _, _, err := l.list(ctx, data); err != nil {
				slog.WarnContext(ctx, "corpus surface: kept the vault's stale listings", "err", err)
			}
			l.mu.Lock()
			l.refreshing = false
			l.mu.Unlock()
		}()
	}
	l.mu.Unlock()
	return notes, overrides, nil
}

// list lists both now and holds them.
func (l *vaultListings) list(ctx context.Context, data objectstore.Store) (map[string]objectstore.Digest, []string, error) {
	defer steptrace.Step(ctx, "vault.listings")()
	notes, err := data.Digests(ctx, projectionNotes)
	if err != nil {
		return nil, nil, err
	}
	overrides, err := overridestore.New(data).Names(ctx)
	if err != nil {
		return nil, nil, err
	}
	l.mu.Lock()
	for name := range l.records {
		if !slices.Contains(overrides, name) {
			overrides = append(overrides, name)
		}
	}
	slices.Sort(overrides)
	l.at, l.notes, l.overrides = time.Now(), notes, overrides
	l.mu.Unlock()
	return notes, overrides, nil
}

// heldOverrides is the index's listings, which hold the override records;
// nil without an index, where they are read live.
func (p teamCorpus) heldOverrides() *vaultListings {
	if p.index == nil {
		return nil
	}
	return &p.index.listings
}

// overrideRecords is every override record held, read from the bucket only
// where the listing names one not yet read.
func (l *vaultListings) overrideRecords(ctx context.Context, data objectstore.Store) ([]meetingdomain.Override, error) {
	defer steptrace.Step(ctx, "overrides.held")()
	_, names, err := l.held(ctx, data)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	var missing []string
	for _, name := range names {
		if _, read := l.records[name]; !read {
			missing = append(missing, name)
		}
	}
	l.mu.Unlock()
	read, err := readOverrides(ctx, overridestore.New(data), missing)
	if err != nil {
		return nil, err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.records == nil {
		l.records = map[string]meetingdomain.Override{}
	}
	maps.Copy(l.records, read)
	held := make([]meetingdomain.Override, 0, len(names))
	for _, name := range names {
		held = append(held, l.records[name])
	}
	slices.SortFunc(held, func(a, b meetingdomain.Override) int { return strings.Compare(a.Hash, b.Hash) })
	return held, nil
}

// readOverrides reads names, 16 at a time: a cold serve's first meeting
// page reads every record (~150, 5 s one by one).
func readOverrides(ctx context.Context, store overridestore.Store, names []string) (map[string]meetingdomain.Override, error) {
	defer steptrace.Step(ctx, "overrides.read")()
	var (
		mu    sync.Mutex
		read  = make(map[string]meetingdomain.Override, len(names))
		first error
		wg    sync.WaitGroup
		slots = make(chan struct{}, 16)
	)
	for _, name := range names {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			override, err := store.Read(ctx, name)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				first = cmp.Or(first, err)
				return
			}
			read[name] = override
		}()
	}
	wg.Wait()
	return read, first
}

// wrote holds a record this serve just wrote, so its next read draws it.
func (l *vaultListings) wrote(override meetingdomain.Override) {
	name := overridestore.Name(override.Hash)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.records == nil {
		l.records = map[string]meetingdomain.Override{}
	}
	l.records[name] = override
	if !l.at.IsZero() && !slices.Contains(l.overrides, name) {
		l.overrides = slices.Sorted(slices.Values(append(slices.Clone(l.overrides), name)))
	}
}

// vaultItems is each capture Holdings lists that intake's note publisher
// renders, as renderLibrary chose them: a source with a folder, a local file
// only with a projection and only where no meeting the reader holds cites it.
// Its note is the projection note custody holds, else the one serve draws.
func (p teamCorpus) vaultItems(ctx context.Context, data objectstore.Reader, held corpusapp.Holdings) ([]intakenote.Item, error) {
	cited := map[string]bool{}
	for _, document := range held.Documents {
		for _, part := range document.Parts {
			cited[part] = true
		}
	}
	var listed []corpusapp.HeldCapture
	for _, c := range held.Captures {
		kind := intakedomain.SourceKind(c.Source)
		if intakenote.Drawn(kind, c.Note != "") && (kind != intakedomain.SourceKindLocalFile || !cited[c.ContentHash]) {
			listed = append(listed, c)
		}
	}
	drawn := map[string]corpusapp.Document{}
	if slices.ContainsFunc(listed, func(c corpusapp.HeldCapture) bool { return c.Note == "" }) {
		docs, err := p.documents(ctx)
		if err != nil {
			return nil, err
		}
		for _, doc := range docs {
			drawn[doc.Locator] = doc
		}
	}
	captures := artifactstore.NewReader(data)
	items, err := readEach(ctx, "library item", len(listed), func(i int) (intakenote.Item, error) {
		capture, err := captures.Capture(ctx, listed[i].Key)
		if err != nil {
			return intakenote.Item{}, err
		}
		item := intakenote.Item{Capture: intakedomain.StoredCapture{Key: listed[i].Key, Intake: capture}}
		if doc, ok := drawn[capture.Source.Locator]; ok && listed[i].Note == "" {
			if doc, err = p.withBody(ctx, doc); err != nil {
				return intakenote.Item{}, err
			}
			item.Note = doc.Markdown
		}
		if listed[i].Note != "" {
			object, err := data.Get(ctx, listed[i].Note)
			if err != nil {
				return intakenote.Item{}, err
			}
			item.Note = string(object.Data)
		}
		if item.Note == "" {
			return intakenote.Item{}, fmt.Errorf("%s has no note to render", listed[i].Key)
		}
		if intakenote.Attached(capture) {
			// A stand-in its content hash names, so two PDFs share a name only
			// where their bytes are the same, as attach decides on the real ones.
			item.File = []byte(capture.Artifact.ContentHash)
		}
		return item, nil
	})
	items = intakenote.OnePerPaper(items)
	// When each was said, then its locator: names are taken first come, and
	// so the earliest of a day's conversations under one title keeps the bare
	// name render after render, a later one the disambiguated.
	slices.SortStableFunc(items, func(a, b intakenote.Item) int {
		return cmp.Or(
			a.Capture.Intake.Association.OccurredAt.Compare(b.Capture.Intake.Association.OccurredAt),
			strings.Compare(a.Capture.Intake.Source.Locator, b.Capture.Intake.Source.Locator))
	})
	return items, err
}

// vaultFilesIn is every file under root, as described where it was rendered
// from an item; a PDF's stand-in is answered by its description alone.
func vaultFilesIn(root string, described map[string]corpusapp.VaultFile) ([]corpusapp.VaultFile, error) {
	var files []corpusapp.VaultFile
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		file := described[filepath.ToSlash(rel)]
		file.Path = filepath.ToSlash(rel)
		if file.Read == nil {
			if file.Data, err = os.ReadFile(path); err != nil {
				return err
			}
		}
		files = append(files, file)
		return nil
	})
	return files, err
}

// vaultDocuments is the meeting documents Holdings gave the reader, read
// at once in parallel, as the Republisher's DocumentReader.
func vaultDocuments(ctx context.Context, data objectstore.Reader, held []corpusapp.HeldDocument) (heldDocuments, error) {
	stored := docstore.NewReader(data)
	read, err := readEach(ctx, "document", len(held), func(i int) ([2]string, error) {
		document, err := stored.Read(ctx, held[i].Hash)
		return [2]string{held[i].Hash, string(document)}, err
	})
	documents := heldDocuments{}
	for _, pair := range read {
		documents[pair[0]] = []byte(pair[1])
	}
	return documents, err
}

// heldDocuments is documents already read, by hash.
type heldDocuments map[string][]byte

func (h heldDocuments) List(context.Context) ([]string, error) {
	return slices.Sorted(func(yield func(string) bool) {
		for hash := range h {
			if !yield(hash) {
				return
			}
		}
	}), nil
}

func (h heldDocuments) Read(_ context.Context, hash string) ([]byte, error) {
	document, ok := h[hash]
	if !ok {
		return nil, objectstore.ErrNotFound
	}
	return document, nil
}

// vaultReaderPrefix is the reader's own snapshots' prefix, under the hash of
// their address so no key names them; "" for nobody.
func vaultReaderPrefix(ctx context.Context) string {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known {
		return ""
	}
	return vaultPrefix + strings.TrimPrefix(contenthash.String(strings.ToLower(reader)), "sha256:")[:32] + "/"
}

// Snapshot is the manifest Keep kept for the reader under cursor. A cursor
// that is not one Keep mints is none, so no request names a key of its own.
func (p teamCorpus) Snapshot(ctx context.Context, cursor string) (map[string]string, bool, error) {
	prefix := vaultReaderPrefix(ctx)
	if prefix == "" || !vaultCursor(cursor) {
		return nil, false, nil
	}
	data, err := dataStore()
	if err != nil {
		return nil, false, err
	}
	object, err := data.Get(ctx, prefix+cursor)
	if errors.Is(err, objectstore.ErrNotFound) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	var manifest map[string]string
	if err := json.Unmarshal(object.Data, &manifest); err != nil {
		return nil, false, fmt.Errorf("vault snapshot %s: %w", cursor, err)
	}
	return manifest, true, nil
}

// Keep writes manifest as the reader's newest snapshot, create-only under a
// fresh cursor, then removes theirs older than vaultSnapshotAge.
func (p teamCorpus) Keep(ctx context.Context, manifest map[string]string) (string, error) {
	prefix := vaultReaderPrefix(ctx)
	if prefix == "" {
		return "", errors.New("nobody verified has a vault to keep")
	}
	data, err := dataStore()
	if err != nil {
		return "", err
	}
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return "", err
	}
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	now := time.Now()
	cursor := strconv.FormatInt(now.UnixNano(), 10) + "-" + hex.EncodeToString(random)
	if err := data.Create(ctx, prefix+cursor, strings.NewReader(string(encoded))); err != nil {
		return "", err
	}
	if remover, ok := data.(objectstore.Remover); ok {
		if kept, err := data.List(ctx, prefix); err == nil {
			for _, key := range kept {
				if at, ok := vaultCursorTime(strings.TrimPrefix(key, prefix)); ok && now.Sub(at) > vaultSnapshotAge {
					_ = remover.Remove(ctx, key)
				}
			}
		}
	}
	return cursor, nil
}

// vaultVersionKey is the reader's newest cursor and its version under their
// prefix; no cursor is named so, so Keep never prunes it.
const vaultVersionKey = "version"

var _ corpusapp.VaultVersionKeeper = teamCorpus{}

// KeptVersion is the cursor and version KeepVersion kept for the reader, ""
// for none.
func (p teamCorpus) KeptVersion(ctx context.Context) (string, string, error) {
	prefix := vaultReaderPrefix(ctx)
	if prefix == "" {
		return "", "", nil
	}
	data, err := dataStore()
	if err != nil {
		return "", "", err
	}
	object, err := data.Get(ctx, prefix+vaultVersionKey)
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", "", nil
	}
	if err != nil {
		return "", "", err
	}
	var kept struct{ Cursor, Version string }
	if err := json.Unmarshal(object.Data, &kept); err != nil {
		return "", "", err
	}
	return kept.Cursor, kept.Version, nil
}

// KeepVersion keeps cursor as the reader's newest, answered under version.
func (p teamCorpus) KeepVersion(ctx context.Context, cursor, version string) error {
	prefix := vaultReaderPrefix(ctx)
	if prefix == "" {
		return errors.New("nobody verified has a vault to keep")
	}
	data, err := dataStore()
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(struct{ Cursor, Version string }{cursor, version})
	if err != nil {
		return err
	}
	held, err := data.Get(ctx, prefix+vaultVersionKey)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		return data.Create(ctx, prefix+vaultVersionKey, bytes.NewReader(encoded))
	case err != nil:
		return err
	}
	return data.Replace(ctx, prefix+vaultVersionKey, encoded, held.Generation)
}

// vaultCursor is whether cursor is one Keep mints.
func vaultCursor(cursor string) bool {
	_, ok := vaultCursorTime(cursor)
	return ok
}

// vaultCursorTime is when a cursor Keep minted was kept.
func vaultCursorTime(cursor string) (time.Time, bool) {
	at, random, ok := strings.Cut(cursor, "-")
	nanos, err := strconv.ParseInt(at, 10, 64)
	if !ok || err != nil || len(random) != 16 {
		return time.Time{}, false
	}
	if _, err := hex.DecodeString(random); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, nanos), true
}

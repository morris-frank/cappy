package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/vaultchanges"
	"github.com/morris-frank/cappy/internal/intake/adapter/note"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	publishapp "github.com/morris-frank/cappy/internal/publish/app"
)

// vaultStateFile is where, in the data root, the desk keeps the cursor its
// vault is at and every file it wrote there with the digest it wrote: what
// tells a file it may rewrite or remove from one somebody edited since, and
// one it never wrote, which it never touches.
const vaultStateFile = "vault-changes.json"

// corpusDir is where, in the data root, the collections land: files of
// collectionSources, which are searched and read by tools rather than browsed
// as notes, kept out of the vault so Obsidian neither indexes nor syncs them.
const corpusDir = "corpus"

var collectionSources = []string{
	string(intakedomain.SourceKindSlack), string(intakedomain.SourceKindHubSpot),
	string(intakedomain.SourceKindSessions),
}

// vaultRenderTries, each after httpx's ~60 s of its own and a 30 s pause,
// outlast serve's ten-minute render bound.
const vaultRenderTries = 6

// vaultState is vaultStateFile. Scope is [fetch]'s narrowing and retention as
// the cursor was reached under, so an edit to either starts over from no
// cursor: a file it held back is not sent again otherwise.
type vaultState struct {
	Cursor string                 `json:"cursor"`
	Scope  string                 `json:"scope"`
	Files  map[string]vaultRecord `json:"files"`
}

// vaultRecord is one file the desk wrote: the digest of the bytes it wrote,
// and what scope and retention read of it.
type vaultRecord struct {
	Digest     string    `json:"digest"`
	Source     string    `json:"source,omitempty"`
	Kind       string    `json:"kind,omitempty"`
	CapturedAt time.Time `json:"capturedAt,omitzero"`
	Date       string    `json:"date,omitempty"`
}

// vaultResult is what one sync did: paths written, removed, left alone
// because somebody edited them or cappy never wrote them, and each failure.
type vaultResult struct {
	Cursor  string         `json:"cursor"`
	Reset   bool           `json:"reset"`
	Written []string       `json:"written"`
	Removed []string       `json:"removed"`
	Edited  []string       `json:"edited"`
	Failed  []vaultFailure `json:"failed,omitempty"`
}

type vaultFailure struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

func (r vaultResult) summary() string {
	return fmt.Sprintf("%d vault files written, %d removed, %d left as edited, %d failed", len(r.Written), len(r.Removed), len(r.Edited), len(r.Failed))
}

// syncVault brings the vault root to what hosted renders for this identity:
// vault-changes since the cursor kept in dataRoot, every page applied, then
// the new cursor kept. A file is written where nothing is, where what is
// there is what the desk last wrote, or merged around the operator's own
// words where it is a note whose fence nobody edited; anything else is left
// and counted. A removal, a reset's absentee, and a file scope or retention
// no longer keeps remove only a file the desk wrote, unedited since. A serve
// without the route, or one refusing this identity, is exit 4 in words and
// leaves the vault as it was.
//
// narrowing is what scope and retention were built from, kept beside the
// cursor. A pause above zero waits out serve's 503 while it renders the
// vault afresh (45-300 s on the 2026-11 corpus, beyond httpx's own retries),
// asking again vaultRenderTries times; none leaves it to the next poll.
func syncVault(ctx context.Context, remote corpusCustody, dataRoot, vaultRoot string, scope fetchScope, retention note.Retention, narrowing string, pause time.Duration) (vaultResult, error) {
	result := vaultResult{Written: []string{}, Removed: []string{}, Edited: []string{}}
	statePath := filepath.Join(dataRoot, vaultStateFile)
	state, err := readVaultState(statePath)
	if err != nil {
		return result, err
	}
	if state.Scope != narrowing {
		state.Cursor, state.Scope = "", narrowing
	}
	sync := vaultSync{root: vaultRoot, corpus: filepath.Join(dataRoot, corpusDir), state: &state, result: &result, scope: scope, retention: retention}
	sync.collect()
	since, seen := state.Cursor, map[string]bool{}
	for {
		var page vaultchanges.VaultChanges
		err := remote.hosted.Read(ctx, corpusPrefix+"/vault", url.Values{"cursor": {since}}, &page)
		for tries := 0; pause > 0 && tries < vaultRenderTries && errors.Is(err, hostedcustody.ErrUnavailable); tries++ {
			select {
			case <-ctx.Done():
				return result, ctx.Err()
			case <-time.After(pause):
			}
			err = remote.hosted.Read(ctx, corpusPrefix+"/vault", url.Values{"cursor": {since}}, &page)
		}
		if err != nil {
			if errors.Is(err, objectstore.ErrNotFound) {
				err = errors.New("it has no vault-changes route, or none for this identity: the vault is rendered hosted, so that serve needs upgrading")
			}
			return result, cli.NewExitError(cli.ExitDependencyUnavailable,
				fmt.Errorf("read your vault's changes from %s: %w", remote.base, err))
		}
		result.Reset = result.Reset || page.Reset
		for _, file := range page.Files {
			seen[file.Path] = true
			sync.write(file)
		}
		for _, path := range page.Removed {
			sync.remove(path)
		}
		if !page.More || page.Next == nil {
			result.Cursor = page.Cursor
			break
		}
		since = *page.Next
	}
	for _, path := range slices.Sorted(mapKeys(state.Files)) {
		record := state.Files[path]
		if result.Reset && !seen[path] || !sync.keeps(record) {
			sync.remove(path)
		}
	}
	state.Cursor = result.Cursor
	return result, writeVaultState(statePath, state)
}

// vaultSync is one syncVault's writes against its state.
type vaultSync struct {
	root      string
	corpus    string
	state     *vaultState
	result    *vaultResult
	scope     fetchScope
	retention note.Retention
}

// keeps is whether scope and retention keep a file. A meeting's note carries
// no source, so it is kept unless transcripts are excluded, as a shared
// account's setup does: the note holds the meeting's transcript.
func (s vaultSync) keeps(r vaultRecord) bool {
	if r.Source == "" {
		return !slices.Contains(s.scope.exclude, "transcript")
	}
	return s.scope.allows(heldCapture{Source: r.Source, Kind: r.Kind, CapturedAt: r.CapturedAt}) &&
		!s.retention.Expired(intakedomain.SourceKind(r.Source), r.Date)
}

func (s vaultSync) write(file vaultchanges.File) {
	record := vaultRecord{Digest: file.Digest, Source: deref(file.Source), Kind: deref(file.Kind), Date: deref(file.Date)}
	if file.CapturedAt != nil {
		record.CapturedAt = *file.CapturedAt
	}
	if !s.keeps(record) {
		s.remove(file.Path)
		return
	}
	target, err := s.target(file.Path, record.Source)
	if err != nil {
		s.fail(file.Path, err)
		return
	}
	data, err := base64.StdEncoding.DecodeString(file.Data)
	if err == nil && contenthash.String(string(data)) != file.Digest {
		err = errors.New("its bytes do not hash to its digest")
	}
	if err != nil {
		s.fail(file.Path, err)
		return
	}
	existing, err := os.ReadFile(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if err = os.MkdirAll(filepath.Dir(target), 0o755); err == nil {
			err = atomicfile.WriteNew(target, data, 0o644)
		}
	case err != nil:
	case string(existing) == string(data):
	case s.wrote(file.Path, existing):
		err = atomicfile.Replace(target, data, 0o644)
	case strings.HasSuffix(file.Path, ".md"):
		merged, ok := publishapp.Merge(string(existing), string(data))
		if !ok {
			s.edited(file.Path)
			return
		}
		data = []byte(merged)
		if merged != string(existing) {
			err = atomicfile.Replace(target, data, 0o644)
		}
	default:
		s.edited(file.Path)
		return
	}
	if err != nil {
		s.fail(file.Path, err)
		return
	}
	if string(existing) != string(data) {
		s.result.Written = append(s.result.Written, file.Path)
	}
	// record keeps file.Digest, what hosted rendered, even where the file is
	// that merged around the operator's words: those words are not the
	// desk's, so the file stays one wrote never claims, merged again on the
	// next write and left as edited on removal.
	s.state.Files[file.Path] = record
}

// remove deletes path where the desk wrote it and nobody changed it since;
// one changed is left and counted, one it never wrote is not its to touch.
func (s vaultSync) remove(path string) {
	record, ours := s.state.Files[path]
	if !ours {
		return
	}
	target, err := s.target(path, record.Source)
	if err != nil {
		s.fail(path, err)
		return
	}
	existing, err := os.ReadFile(target)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		s.fail(path, err)
		return
	case !s.wrote(path, existing):
		s.edited(path)
	default:
		if err := os.Remove(target); err != nil {
			s.fail(path, err)
			return
		}
		s.result.Removed = append(s.result.Removed, path)
		s.retire(filepath.Dir(target), s.rootOf(record.Source))
	}
	delete(s.state.Files, path)
}

// retire removes dir and each parent below the vault root that a removal
// left empty — conversations/ once its notes moved to their sources' folders
// — stopping at the first that still holds anything, which os.Remove refuses.
func (s vaultSync) retire(dir, root string) {
	root = filepath.Clean(root)
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if os.Remove(dir) != nil {
			return
		}
		dir = filepath.Dir(dir)
	}
}

// wrote is whether existing is the bytes the desk last wrote at path.
func (s vaultSync) wrote(path string, existing []byte) bool {
	record, ok := s.state.Files[path]
	return ok && record.Digest == contenthash.String(string(existing))
}

// target is path under the root its source lands in, refused where it would
// land anywhere else.
func (s vaultSync) target(path, source string) (string, error) {
	local := filepath.FromSlash(path)
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("%q is not a path under the vault root", path)
	}
	return filepath.Join(s.rootOf(source), local), nil
}

// rootOf is the corpus directory for a collection's source, else the vault.
func (s vaultSync) rootOf(source string) string {
	if slices.Contains(collectionSources, source) {
		return s.corpus
	}
	return s.root
}

// collect moves each collection file the desk wrote into the vault before
// collections left it, unedited since, to the corpus directory; one edited
// stays where it is, the vault's emptied folders going with it.
func (s vaultSync) collect() {
	for _, path := range slices.Sorted(mapKeys(s.state.Files)) {
		record := s.state.Files[path]
		if !slices.Contains(collectionSources, record.Source) || !filepath.IsLocal(filepath.FromSlash(path)) {
			continue
		}
		from := filepath.Join(s.root, filepath.FromSlash(path))
		existing, err := os.ReadFile(from)
		if err != nil || !s.wrote(path, existing) {
			continue
		}
		to := filepath.Join(s.corpus, filepath.FromSlash(path))
		err = os.MkdirAll(filepath.Dir(to), 0o755)
		if err == nil {
			err = os.Rename(from, to)
		}
		if err != nil {
			s.fail(path, err)
			continue
		}
		s.retire(filepath.Dir(from), s.root)
	}
}

func (s vaultSync) edited(path string) {
	s.result.Edited = append(s.result.Edited, path)
}

func (s vaultSync) fail(path string, err error) {
	s.result.Failed = append(s.result.Failed, vaultFailure{Key: path, Reason: err.Error()})
}

// accountVault is syncVault as the signed-in dev into the vault root,
// config.toml re-read so a [fetch] edit applies.
func accountVault(ctx context.Context, root string, getenv func(string) string, pause time.Duration) (vaultResult, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return vaultResult{}, cli.NewExitError(cli.ExitInvalidInvocation, err)
	}
	scope, err := accountScope(cfg.Fetch)
	if err != nil {
		return vaultResult{}, err
	}
	remote, err := corpusSource(ctx, cfg.Fetch, getenv)
	if err != nil {
		return vaultResult{}, err
	}
	data, err := datadir.Root()
	if err != nil {
		return vaultResult{}, err
	}
	stated := cfg.Fetch
	// opt_in's retirement changed this shape, so every desk syncs afresh once
	// and receives the sources it used to leave hosted.
	narrowing, _ := json.Marshal([]any{stated.Sources, stated.Kinds, stated.ExcludeKinds, stated.Since, stated.NewsDays, stated.ResearchDays})
	retention := note.NewRetention(time.Now(), stated.NewsDays, stated.ResearchDays)
	return syncVault(ctx, remote, data, root, scope, retention, contenthash.String(string(narrowing)), pause)
}

func readVaultState(path string) (vaultState, error) {
	state := vaultState{Files: map[string]vaultRecord{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return state, fmt.Errorf("%s is not the vault's state: %w", path, err)
	}
	if state.Files == nil {
		state.Files = map[string]vaultRecord{}
	}
	return state, nil
}

func writeVaultState(path string, state vaultState) error {
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if kept, err := os.ReadFile(path); err == nil && string(kept) == string(data) {
		return nil // a sync that changed nothing leaves the file as it was
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return atomicfile.Replace(path, data, 0o644)
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

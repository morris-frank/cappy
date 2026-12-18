// Package checkout is the team vault's local clone, kept with go-git: cloned
// on first open, committed, fetched, joined and pushed as teamvault/app's
// Sync asks. It holds no credential of its own; the bearer token it sends is
// the dev's identity, handed in.
//
// A join is never git's textual merge: app.Merge decides per file, the
// files it changed are written into the working tree, and the result is
// committed with both heads as parents, so a push is a fast-forward of the
// remote's main made only of this person's commits — the two things
// `cappy-corpus serve`'s remote takes.
package checkout

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	git "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/format/gitattributes"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/morris-frank/cappy/internal/teamvault/app"
	"github.com/morris-frank/cappy/internal/teamvault/domain"
)

const (
	main       = plumbing.ReferenceName("refs/heads/main")
	remoteMain = plumbing.ReferenceName("refs/remotes/origin/main")
)

// Repo is one checkout; it implements app.Checkout.
type Repo struct {
	dir  string
	url  string
	me   app.Identity
	opts []client.Option
	repo *git.Repository
}

var _ app.Checkout = (*Repo)(nil)

// Option configures how the remote is reached.
type Option func(*Repo)

// WithHTTPClient is the client every request goes through, the bearer token
// its transport's to send, so a token that expires is replaced per request.
func WithHTTPClient(c *http.Client) Option {
	return func(r *Repo) { r.opts = append(r.opts, client.WithHTTPClient(c)) }
}

// Open opens the checkout at dir, cloning url's main into it when dir is
// absent or empty. A directory holding anything else is refused, never
// taken over: it is somebody's notes.
func Open(ctx context.Context, dir, url string, me app.Identity, opts ...Option) (*Repo, error) {
	// go-git walks dir from / and refuses an absolute symlink on the way
	// (~/vault onto /mnt/c under WSL), so it is handed the real path.
	if real, err := filepath.EvalSymlinks(filepath.Dir(dir)); err == nil {
		dir = filepath.Join(real, filepath.Base(dir))
	}
	r := &Repo{dir: dir, url: url, me: me}
	for _, o := range opts {
		o(r)
	}
	repo, err := git.PlainOpen(dir)
	switch {
	case err == nil:
		if err := follow(repo, url); err != nil {
			return nil, fmt.Errorf("checkout: point %s at %s: %w", dir, url, err)
		}
	case errors.Is(err, git.ErrRepositoryNotExists):
		if entries, readErr := os.ReadDir(dir); readErr == nil && len(entries) > 0 {
			return nil, fmt.Errorf("checkout: %s holds files and is not a checkout of the team vault; move them aside and it is cloned there", dir)
		}
		repo, err = git.PlainCloneContext(ctx, dir, &git.CloneOptions{
			URL: url, ReferenceName: main, SingleBranch: true, ClientOptions: r.opts,
		})
		if err != nil {
			_ = os.RemoveAll(filepath.Join(dir, ".git"))
			return nil, fmt.Errorf("checkout: clone %s: %w", url, err)
		}
	default:
		return nil, fmt.Errorf("checkout: open %s: %w", dir, err)
	}
	r.repo = repo
	return r, nil
}

// follow makes origin url, so a checkout cloned from an address the desk no
// longer reaches it by, IAP's before /entra, pulls from the one it is handed.
func follow(repo *git.Repository, url string) error {
	cfg, err := repo.Config()
	if err != nil {
		return err
	}
	origin, ok := cfg.Remotes[git.DefaultRemoteName]
	if !ok || slices.Equal(origin.URLs, []string{url}) {
		return nil
	}
	origin.URLs = []string{url}
	return repo.SetConfig(cfg)
}

func (r *Repo) signature(at time.Time) *object.Signature {
	name, _, _ := strings.Cut(r.me.Email, "@")
	return &object.Signature{Name: name, Email: r.me.Email, When: at}
}

// Commit stages every change, deletions included, and commits it, but for
// a path .gitattributes hands to Git LFS: go-git would store its bytes, not
// a pointer, so it stays for the git CLI.
func (r *Repo) Commit(ctx context.Context, message string, at time.Time) (bool, error) {
	wt, err := r.repo.Worktree()
	if err != nil {
		return false, err
	}
	status, err := wt.Status()
	if err != nil {
		return false, err
	}
	if status.IsClean() {
		return false, nil
	}
	r.stampAuthors(ctx, status)
	if err := stage(ctx, wt, status); err != nil {
		return false, err
	}
	_, err = wt.Commit(message, &git.CommitOptions{Author: r.signature(at)})
	if errors.Is(err, git.ErrEmptyCommit) {
		return false, nil
	}
	return err == nil, err
}

// stampAuthors names the committer as the owner of each note in status that
// is new to the checkout, as domain.StampAuthor says. A note it cannot read
// or write is committed as it is, the failure logged: the owner is a nicety,
// the commit is not.
func (r *Repo) stampAuthors(ctx context.Context, status git.Status) {
	if strings.TrimSpace(r.me.Name) == "" {
		return
	}
	for p, s := range status {
		if s.Worktree != git.Untracked || !domain.Stampable(p) {
			continue
		}
		full := filepath.Join(r.dir, filepath.FromSlash(p))
		note, err := os.ReadFile(full) //nolint:gosec // a path inside the checkout, from its own status
		if err != nil {
			slog.WarnContext(ctx, "checkout: a new note could not be read to name its owner", "path", p, "err", err)
			continue
		}
		stamped, ok := domain.StampAuthor(note, r.me.Name)
		if !ok {
			continue
		}
		if err := os.WriteFile(full, stamped, 0o600); err != nil { //nolint:gosec // as above
			slog.WarnContext(ctx, "checkout: a new note's owner could not be written", "path", p, "err", err)
		}
	}
}

// Pull fetches main and joins it: nothing when the remote has nothing new, a
// fast-forward when nothing here is unpushed, else app.Merge committed.
func (r *Repo) Pull(ctx context.Context, at time.Time) (app.Pulled, error) {
	if err := r.fetch(ctx); err != nil {
		return app.Pulled{}, err
	}
	h, news, err := r.resolve()
	if err != nil || !news {
		return app.Pulled{}, err
	}
	arrived, err := r.arrivals(h.local, h.remote)
	if err != nil {
		return app.Pulled{}, err
	}
	merged, err := r.join(h, at)
	if err != nil {
		return app.Pulled{}, err
	}
	return r.settle(ctx, h, merged, arrived, at)
}

// heads are the three commits a pull joins.
type heads struct{ base, local, remote *object.Commit }

// fetch brings origin's main to remoteMain; already up to date is no error.
func (r *Repo) fetch(ctx context.Context) error {
	err := r.repo.FetchContext(ctx, &git.FetchOptions{
		RefSpecs:      []config.RefSpec{config.RefSpec("+" + main + ":" + remoteMain)},
		ClientOptions: r.opts,
	})
	if err != nil && !errors.Is(err, git.NoErrAlreadyUpToDate) {
		return err
	}
	return nil
}

// resolve finds local, remote and their merge base; news is false when
// the remote holds nothing local does not, and there is nothing to join.
func (r *Repo) resolve() (heads, bool, error) {
	local, err := r.commitAt(main)
	if err != nil {
		return heads{}, false, err
	}
	remote, err := r.commitAt(remoteMain)
	if err != nil {
		return heads{}, false, err
	}
	if local.Hash == remote.Hash {
		return heads{}, false, nil
	}
	bases, err := local.MergeBase(remote)
	if err != nil {
		return heads{}, false, err
	}
	if len(bases) == 0 {
		return heads{}, false, fmt.Errorf("checkout: main here and on %s share no history", r.url)
	}
	if bases[0].Hash == remote.Hash {
		return heads{}, false, nil
	}
	return heads{base: bases[0], local: local, remote: remote}, true, nil
}

// join merges the three trees and writes the result into the working tree.
func (r *Repo) join(h heads, at time.Time) (app.Merged, error) {
	trees := make([]app.Tree, 3)
	for i, c := range []*object.Commit{h.base, h.local, h.remote} {
		var err error
		if trees[i], err = treeOf(c); err != nil {
			return app.Merged{}, err
		}
	}
	merged := app.Merge(trees[0], trees[1], trees[2], at)
	if err := r.write(trees[1], merged.Files); err != nil {
		return app.Merged{}, err
	}
	return merged, nil
}

// settle moves main onto the written tree: a reset when nothing here is
// unpushed, else a commit with both heads as parents.
func (r *Repo) settle(ctx context.Context, h heads, merged app.Merged, arrived []app.Arrival, at time.Time) (app.Pulled, error) {
	wt, err := r.repo.Worktree()
	if err != nil {
		return app.Pulled{}, err
	}
	if h.base.Hash == h.local.Hash {
		// A fast-forward: the tree is written, the branch and index follow.
		if err := wt.Reset(&git.ResetOptions{Commit: h.remote.Hash, Mode: git.MixedReset}); err != nil {
			return app.Pulled{}, err
		}
		return app.Pulled{Arrived: arrived}, nil
	}
	status, err := wt.Status()
	if err != nil {
		return app.Pulled{}, err
	}
	if err := stage(ctx, wt, status); err != nil {
		return app.Pulled{}, err
	}
	_, err = wt.Commit(app.Message(r.me.Desk), &git.CommitOptions{
		Author: r.signature(at), Parents: []plumbing.Hash{h.local.Hash, h.remote.Hash}, AllowEmptyCommits: true,
	})
	if err != nil {
		return app.Pulled{}, err
	}
	return app.Pulled{Arrived: arrived, Copies: merged.Copies}, nil
}

// Push sends main. A refusal carries every `error:` line the remote sent,
// because its report holds one reason per ref and serve's names each link.
func (r *Repo) Push(ctx context.Context) (bool, error) {
	var remote strings.Builder
	err := r.repo.PushContext(ctx, &git.PushOptions{
		RefSpecs:      []config.RefSpec{config.RefSpec(main + ":" + main)},
		ClientOptions: r.opts,
		Progress:      &remote,
	})
	if err != nil {
		if reasons := Reasons(remote.String()); len(reasons) > 0 {
			err = fmt.Errorf("%w: %s", err, strings.Join(reasons, "; "))
		}
	}
	return pushed(err)
}

// Reasons are the `error: ` lines of a remote's progress output, prefix cut,
// in the order the remote sent them.
func Reasons(progress string) []string {
	var reasons []string
	for line := range strings.Lines(progress) {
		if reason, ok := strings.CutPrefix(strings.TrimSpace(line), "error: "); ok {
			reasons = append(reasons, reason)
		}
	}
	return reasons
}

// pushed classifies a push's error: already up to date sent nothing, a
// refused fast-forward is app.ErrBehind, anything else fails as it came.
func pushed(err error) (bool, error) {
	switch {
	case errors.Is(err, git.NoErrAlreadyUpToDate):
		return false, nil
	case err != nil && (strings.Contains(err.Error(), "non-fast-forward") || strings.Contains(err.Error(), "not a fast-forward")):
		return false, fmt.Errorf("%w: %w", app.ErrBehind, err)
	case err != nil:
		return false, err
	}
	return true, nil
}

// Scanned is a working tree as one walk sees it: a fingerprint that moves
// when any file is added, removed, resized or touched, and its conflict
// copies.
type Scanned struct {
	Print  string
	Copies []string
}

// Scan walks the working tree at dir, .git aside; a dir not there yet is an
// empty tree.
func Scan(dir string) (Scanned, error) {
	var paths []string
	sum := sha256.New()
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == dir && errors.Is(err, fs.ErrNotExist) {
				return fs.SkipAll
			}
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		rel = filepath.ToSlash(rel)
		paths = append(paths, rel)
		_, _ = fmt.Fprintf(sum, "%s\x00%d\x00%d\n", rel, info.Size(), info.ModTime().UnixNano())
		return nil
	})
	return Scanned{Print: hex.EncodeToString(sum.Sum(nil)), Copies: app.ConflictCopies(paths)}, err
}

func (r *Repo) commitAt(name plumbing.ReferenceName) (*object.Commit, error) {
	ref, err := r.repo.Reference(name, true)
	if err != nil {
		return nil, fmt.Errorf("checkout: %s: %w", name.Short(), err)
	}
	return r.repo.CommitObject(ref.Hash())
}

// arrivals are the commits remote holds that local does not.
func (r *Repo) arrivals(local, remote *object.Commit) ([]app.Arrival, error) {
	held := map[plumbing.Hash]bool{}
	if err := object.NewCommitPreorderIter(local, nil, nil).ForEach(func(c *object.Commit) error {
		held[c.Hash] = true
		return nil
	}); err != nil {
		return nil, err
	}
	var arrived []app.Arrival
	err := object.NewCommitPreorderIter(remote, held, nil).ForEach(func(c *object.Commit) error {
		if !held[c.Hash] {
			arrived = append(arrived, app.Arrival{Author: c.Author.Email, Message: c.Message})
		}
		return nil
	})
	return arrived, err
}

func treeOf(c *object.Commit) (app.Tree, error) {
	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	files := app.Tree{}
	err = tree.Files().ForEach(func(f *object.File) error {
		files[f.Name] = entryID(f.Mode, f.Hash)
		return nil
	})
	return files, err
}

// entryID is a tree entry as app.Merge compares it: its blob, and its mode
// when that is not a regular file's. A link and a file holding its target's
// path share a blob; were the mode left out, a pull would leave either one
// standing where the other arrived, the next commit would send the type
// back, and two desks that disagree would trade it forever.
func entryID(mode filemode.FileMode, hash plumbing.Hash) string {
	if mode == filemode.Regular {
		return hash.String()
	}
	return mode.String() + ":" + hash.String()
}

func parseEntryID(id string) (filemode.FileMode, plumbing.Hash, error) {
	m, h, ok := strings.Cut(id, ":")
	if !ok {
		return filemode.Regular, plumbing.NewHash(id), nil
	}
	mode, err := filemode.New(m)
	return mode, plumbing.NewHash(h), err
}

// write makes the working tree, which holds from, hold to: each file that
// differs is written from its blob, and each one to lacks removed.
func (r *Repo) write(from, to app.Tree) error {
	var paths []string
	for p := range from {
		paths = append(paths, p)
	}
	for p := range to {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	for _, p := range slices.Compact(paths) {
		want, keep := to[p]
		if keep && from[p] == want {
			continue
		}
		full := filepath.Join(r.dir, filepath.FromSlash(p))
		if !keep {
			if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err := r.writeEntry(full, want); err != nil {
			return fmt.Errorf("checkout: write %s: %w", p, err)
		}
	}
	return nil
}

// writeEntry puts one entry at full: a link as a link, anything else as a
// file. Whatever stood there goes first, so a file never writes through a
// link to its target.
func (r *Repo) writeEntry(full, id string) error {
	mode, hash, err := parseEntryID(id)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return err
	}
	if err := os.Remove(full); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if mode == filemode.Symlink {
		target, err := r.blobText(hash)
		if err != nil {
			return err
		}
		return os.Symlink(target, full)
	}
	if err := r.writeBlob(full, hash); err != nil {
		return err
	}
	if mode == filemode.Executable {
		return os.Chmod(full, 0o755) //nolint:gosec // the tree says executable
	}
	return nil
}

func (r *Repo) blobText(hash plumbing.Hash) (string, error) {
	blob, err := r.repo.BlobObject(hash)
	if err != nil {
		return "", err
	}
	src, err := blob.Reader()
	if err != nil {
		return "", err
	}
	defer func() { _ = src.Close() }()
	b, err := io.ReadAll(src)
	return string(b), err
}

func (r *Repo) writeBlob(full string, hash plumbing.Hash) error {
	blob, err := r.repo.BlobObject(hash)
	if err != nil {
		return err
	}
	src, err := blob.Reader()
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		return err
	}
	dst, err := os.Create(full) //nolint:gosec // a path inside the checkout, from its own tree
	if err != nil {
		return err
	}
	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()
		return err
	}
	return dst.Close()
}

// stage adds every change in status, deletions included, but for a path
// .gitattributes hands to Git LFS.
func stage(ctx context.Context, wt *git.Worktree, status git.Status) error {
	if err := wt.AddWithOptions(&git.AddOptions{All: true}); err != nil {
		return err
	}
	held, err := lfsTracked(wt, status)
	if err != nil {
		return fmt.Errorf("checkout: read .gitattributes: %w", err)
	}
	if len(held) > 0 {
		if err := wt.Restore(&git.RestoreOptions{Staged: true, Files: held}); err != nil {
			return err
		}
		slog.WarnContext(ctx, "checkout: the team vault keeps these in Git LFS, which the desk does not speak; commit them with git", "paths", held)
	}
	return nil
}

// lfsTracked is each changed path in status that .gitattributes marks
// filter=lfs.
func lfsTracked(wt *git.Worktree, status git.Status) ([]string, error) {
	patterns, err := gitattributes.ReadPatterns(wt.Filesystem(), nil)
	if err != nil || len(patterns) == 0 {
		return nil, err
	}
	matcher := gitattributes.NewMatcher(patterns)
	var held []string
	for path := range status {
		attrs, _ := matcher.Match(strings.Split(path, "/"), []string{"filter"})
		if a, ok := attrs["filter"]; ok && a.Value() == "lfs" {
			held = append(held, path)
		}
	}
	slices.Sort(held)
	return held, nil
}

package checkout_test

import (
	"context"
	"io"
	"net/http/cgi"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/teamvault/adapter/checkout"
	"github.com/morris-frank/cappy/internal/teamvault/app"
)

var (
	ada = app.Identity{Email: "ada@acme.example", Desk: "studio"}
	at  = time.Date(2026, 10, 4, 15, 4, 0, 0, time.UTC)
)

// remote is a bare repository standing in for `cappy-corpus serve`'s, seeded
// with one note.
func remote(t *testing.T) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	git(t, root, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(root, "seed")
	git(t, root, "clone", "--quiet", bare, seed)
	write(t, seed, "plan.md", "the plan\n")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "--quiet", "-m", "seed")
	git(t, seed, "push", "--quiet", "origin", "HEAD:main")
	return bare
}

// teammate is somebody else's clone of bare, for edits the desk did not make.
func teammate(t *testing.T, bare string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "bob")
	git(t, filepath.Dir(dir), "clone", "--quiet", bare, dir)
	return dir
}

func open(t *testing.T, bare, dir string) *checkout.Repo {
	t.Helper()
	repo, err := checkout.Open(context.Background(), dir, bare, ada)
	if err != nil {
		t.Fatal(err)
	}
	return repo
}

func TestFirstRunClonesThenEditsAreCommittedAndPushed(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	if got := read(t, dir, "plan.md"); got != "the plan\n" {
		t.Fatalf("clone holds %q", got)
	}

	write(t, dir, "plan.md", "the plan, revised\n")
	write(t, dir, "notes/new.md", "a new note\n")
	out, err := app.Sync(context.Background(), repo, ada, at)
	if err != nil {
		t.Fatal(err)
	}
	if !out.Committed || !out.Pushed {
		t.Fatalf("outcome %+v", out)
	}
	if got := git(t, bare, "show", "main:notes/new.md"); got != "a new note" {
		t.Fatalf("remote holds %q", got)
	}
	if got := git(t, bare, "log", "-1", "--format=%ae %s", "main"); got != "ada@acme.example cappy: studio" {
		t.Fatalf("pushed %q", got)
	}

	// A second open is the same checkout, not a second clone.
	again := open(t, bare, dir)
	out, err = app.Sync(context.Background(), again, ada, at)
	if err != nil || out.Committed || out.Pushed {
		t.Fatalf("an unchanged tree synced as %+v, %v", out, err)
	}
}

func TestADeletionIsCommitted(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	if err := os.Remove(filepath.Join(dir, "plan.md")); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
		t.Fatal(err)
	}
	if got := git(t, bare, "ls-tree", "--name-only", "main"); got != "" {
		t.Fatalf("remote still holds %q", got)
	}
}

func TestARemoteEditIsPulled(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	bob := teammate(t, bare)
	write(t, bob, "bob.md", "from bob\n")
	git(t, bob, "add", "-A")
	git(t, bob, "commit", "--quiet", "-m", "bob")
	git(t, bob, "push", "--quiet", "origin", "HEAD:main")

	if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
		t.Fatal(err)
	}
	if got := read(t, dir, "bob.md"); got != "from bob\n" {
		t.Fatalf("pulled %q", got)
	}
}

func TestAConcurrentEditYieldsAConflictCopyAndNoMarkers(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	bob := teammate(t, bare)
	write(t, bob, "plan.md", "bob's plan\n")
	write(t, bob, "bob.md", "from bob\n")
	git(t, bob, "add", "-A")
	git(t, bob, "commit", "--quiet", "-m", "bob")
	git(t, bob, "push", "--quiet", "origin", "HEAD:main")

	write(t, dir, "plan.md", "ada's plan\n")
	write(t, dir, "ada.md", "from ada\n")
	out, err := app.Sync(context.Background(), repo, ada, at)
	if err != nil {
		t.Fatal(err)
	}
	copyName := "plan (conflict 2026-10-04).md"
	if len(out.Copies) != 1 || out.Copies[0] != copyName {
		t.Fatalf("copies %v", out.Copies)
	}
	for path, want := range map[string]string{"plan.md": "bob's plan\n", copyName: "ada's plan\n", "bob.md": "from bob\n", "ada.md": "from ada\n"} {
		if got := read(t, dir, path); got != want {
			t.Errorf("%s holds %q, want %q", path, got, want)
		}
		if got := git(t, bare, "show", "main:"+path); got != strings.TrimSpace(want) {
			t.Errorf("remote's %s holds %q, want %q", path, got, want)
		}
	}
	if got := git(t, bare, "grep", "-c", "<<<<<<<", "main"); got != "" {
		t.Fatalf("markers in %q", got)
	}
	if status := git(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("the checkout is left dirty: %q", status)
	}

	// Deleting the copy is an edit like any other.
	before, err := checkout.Scan(dir)
	if err != nil || len(before.Copies) != 1 {
		t.Fatalf("copies %v, %v", before.Copies, err)
	}
	if err := os.Remove(filepath.Join(dir, copyName)); err != nil {
		t.Fatal(err)
	}
	after, err := checkout.Scan(dir)
	if err != nil || len(after.Copies) != 0 || after.Print == before.Print {
		t.Fatalf("a deleted copy is still listed: %+v, %v", after, err)
	}
}

func TestADirectoryThatIsNotACheckoutIsRefused(t *testing.T) {
	bare := remote(t)
	dir := t.TempDir()
	write(t, dir, "mine.md", "not the team's\n")
	if _, err := checkout.Open(context.Background(), dir, bare, ada); err == nil {
		t.Fatal("a directory of somebody's own notes was taken over")
	}
}

// A checkout cloned from one address follows the one it is opened with, as a
// desk's moves to /entra when it signs in to Entra rather than pasting IAP's.
func TestAnOpenedCheckoutFollowsTheAddressItIsHanded(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	open(t, bare, dir)
	moved := filepath.Join(t.TempDir(), "moved.git")
	if err := os.Rename(bare, moved); err != nil {
		t.Fatal(err)
	}
	open(t, moved, dir)
	if got := git(t, dir, "remote", "get-url", "origin"); got != moved {
		t.Fatalf("origin = %q, want %q", got, moved)
	}
}

// The remote names every refused link on the side-band and only the first in
// its report, so a refusal carries every reason, not one per sync.
func TestARefusedPushNamesEveryReasonTheRemoteGave(t *testing.T) {
	bare := remote(t)
	hook := filepath.Join(bare, "hooks", "pre-receive")
	if err := os.WriteFile(hook, []byte("#!/bin/sh\necho 'error: a.md: [[x]] resolves nowhere' >&2\necho 'error: b.md: [[y]] resolves nowhere' >&2\nexit 1\n"), 0o700); err != nil { //nolint:gosec // a hook must be executable
		t.Fatal(err)
	}
	// Over smart HTTP, as serve's remote is, so receive-pack and its hook run.
	git(t, bare, "config", "http.receivepack", "true")
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(&cgi.Handler{
		Path: gitPath, Args: []string{"http-backend"},
		Env:    []string{"GIT_PROJECT_ROOT=" + filepath.Dir(bare), "GIT_HTTP_EXPORT_ALL=1"},
		Stderr: io.Discard,
	})
	t.Cleanup(srv.Close)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, srv.URL+"/"+filepath.Base(bare), dir)
	write(t, dir, "a.md", "[[x]]\n")
	if _, err := repo.Commit(context.Background(), "edit", at); err != nil {
		t.Fatal(err)
	}
	_, err = repo.Push(context.Background())
	if err == nil {
		t.Fatal("the push was accepted")
	}
	for _, want := range []string{"a.md: [[x]]", "b.md: [[y]]"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal does not name %q: %v", want, err)
		}
	}
}

func TestReasonsAreTheRemotesErrorLinesInOrder(t *testing.T) {
	for _, c := range []struct {
		name, progress string
		want           []string
	}{
		{"no output", "", nil},
		{"no error line", "remote: Counting objects: 3\nTotal 3\n", nil},
		{"one", "error: a.md: [[x]] resolves nowhere\n", []string{"a.md: [[x]] resolves nowhere"}},
		{"several, interleaved", "remote: hook\nerror: a\n  error: b  \r\nerror:c\nerror: c\n", []string{"a", "b", "c"}},
		{"last line unterminated", "error: a\nerror: b", []string{"a", "b"}},
		{"prefix only mid-line", "remote: error: a\n", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := checkout.Reasons(c.progress); !slices.Equal(got, c.want) {
				t.Errorf("Reasons(%q) = %q, want %q", c.progress, got, c.want)
			}
		})
	}
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=bob", "GIT_AUTHOR_EMAIL=bob@acme.example",
		"GIT_COMMITTER_NAME=bob", "GIT_COMMITTER_EMAIL=bob@acme.example",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil && (len(args) <= 0 || args[0] != "grep") {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, dir, name, body string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name)) //nolint:gosec // a test's own temp dir
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// A path .gitattributes hands to Git LFS is never committed by the desk,
// new or edited: go-git would push its bytes where a pointer belongs.
func TestAnLFSTrackedFileIsLeftForGit(t *testing.T) {
	bare := remote(t)
	seed := teammate(t, bare)
	write(t, seed, ".gitattributes", "*.mp3 filter=lfs diff=lfs merge=lfs -text\n")
	write(t, seed, "old.mp3", "a pointer\n")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "--quiet", "-m", "lfs")
	git(t, seed, "push", "--quiet", "origin", "HEAD:main")

	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	write(t, dir, "old.mp3", "raw audio\n")
	write(t, dir, "talks/new.mp3", "raw audio\n")
	write(t, dir, "notes/new.md", "a note\n")
	if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
		t.Fatal(err)
	}
	if got := git(t, bare, "ls-tree", "-r", "--name-only", "main"); got != ".gitattributes\nnotes/new.md\nold.mp3\nplan.md" {
		t.Fatalf("remote holds %q", got)
	}
	if got := git(t, bare, "show", "main:old.mp3"); got != "a pointer" {
		t.Fatalf("remote old.mp3 is %q", got)
	}
	if got := read(t, dir, "talks/new.mp3"); got != "raw audio\n" {
		t.Fatalf("the held file became %q", got)
	}
}

// Nor by the commit joining a teammate's work: it once staged every held
// file, pushing their bytes.
func TestAnLFSTrackedFileStaysOutOfAMerge(t *testing.T) {
	bare := remote(t)
	seed := teammate(t, bare)
	write(t, seed, ".gitattributes", "*.mp3 filter=lfs diff=lfs merge=lfs -text\n")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "--quiet", "-m", "lfs")
	git(t, seed, "push", "--quiet", "origin", "HEAD:main")

	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	write(t, seed, "bob.md", "from bob\n")
	git(t, seed, "add", "-A")
	git(t, seed, "commit", "--quiet", "-m", "bob")
	git(t, seed, "push", "--quiet", "origin", "HEAD:main")
	write(t, dir, "ada.md", "from ada\n")
	write(t, dir, "talks/new.mp3", "raw audio\n")
	if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
		t.Fatal(err)
	}
	if got := git(t, bare, "ls-tree", "-r", "--name-only", "main"); got != ".gitattributes\nada.md\nbob.md\nplan.md" {
		t.Fatalf("remote holds %q", got)
	}
}

// A link a teammate commits arrives as a link, and the next sync finds
// nothing to commit: a link written as a file of its target's path is a
// type change the desk would push back, and the teammate's desk would
// answer it, forever.
func TestALinkFromATeammateArrivesAsALink(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)
	bob := teammate(t, bare)
	link(t, bob, "snippets/brand.css", "../brand/brand.css")
	git(t, bob, "add", "-A")
	git(t, bob, "commit", "--quiet", "-m", "bob")
	git(t, bob, "push", "--quiet", "origin", "HEAD:main")

	for range 2 {
		if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.Readlink(filepath.Join(dir, "snippets/brand.css")); err != nil || got != "../brand/brand.css" {
		t.Fatalf("pulled a link as %q, %v", got, err)
	}
	if got := git(t, bare, "log", "--format=%ae", "main"); strings.Contains(got, "ada@") {
		t.Fatalf("the desk pushed back a pulled link: %q", got)
	}
}

// A teammate turning a file into a link, its content unchanged, is pulled
// as a link, even while this desk has its own edits unpushed.
func TestATypeChangeIsPulledAndNotPushedBack(t *testing.T) {
	bare := remote(t)
	bob := teammate(t, bare)
	write(t, bob, "snippets/brand.css", "../brand/brand.css")
	git(t, bob, "add", "-A")
	git(t, bob, "commit", "--quiet", "-m", "as a file")
	git(t, bob, "push", "--quiet", "origin", "HEAD:main")
	dir := filepath.Join(t.TempDir(), "team")
	repo := open(t, bare, dir)

	if err := os.Remove(filepath.Join(bob, "snippets/brand.css")); err != nil {
		t.Fatal(err)
	}
	link(t, bob, "snippets/brand.css", "../brand/brand.css")
	git(t, bob, "add", "-A")
	git(t, bob, "commit", "--quiet", "-m", "as a link")
	git(t, bob, "push", "--quiet", "origin", "HEAD:main")
	write(t, dir, "ada.md", "from ada\n")

	for range 2 {
		if _, err := app.Sync(context.Background(), repo, ada, at); err != nil {
			t.Fatal(err)
		}
	}
	if got, err := os.Readlink(filepath.Join(dir, "snippets/brand.css")); err != nil || got != "../brand/brand.css" {
		t.Fatalf("pulled a link as %q, %v", got, err)
	}
	if got := git(t, bare, "ls-tree", "main", "snippets/brand.css"); !strings.HasPrefix(got, "120000 ") {
		t.Fatalf("the remote holds %q, not a link", got)
	}
	if status := git(t, dir, "status", "--porcelain"); status != "" {
		t.Fatalf("the checkout is left dirty: %q", status)
	}
}

func link(t *testing.T, dir, name, target string) {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}

// A note new to the vault is committed naming whoever saved it as its
// owner; a note already there, edited, is not, since editing is not owning.
func TestANewNoteIsCommittedNamingItsOwnerAndAnEditedOneIsNot(t *testing.T) {
	bare := remote(t)
	dir := filepath.Join(t.TempDir(), "team")
	named := ada
	named.Name = "Ada Lovelace"
	repo, err := checkout.Open(context.Background(), dir, bare, named)
	if err != nil {
		t.Fatal(err)
	}
	write(t, dir, "eng/new.md", "---\ntype: note\ndate: 2026-12-10\n---\nbody\n")
	write(t, dir, "templates/default.md", "---\ntype: note\nauthor:\n---\n")
	write(t, dir, "plan.md", "---\ntype: note\n---\nthe plan, revised\n")
	if _, err := app.Sync(context.Background(), repo, named, at); err != nil {
		t.Fatal(err)
	}
	if got := git(t, bare, "show", "main:eng/new.md"); got != "---\ntype: note\nauthor: Ada Lovelace\ndate: 2026-12-10\n---\nbody" {
		t.Errorf("the new note is committed as %q", got)
	}
	if got := read(t, dir, "eng/new.md"); !strings.Contains(got, "author: Ada Lovelace\n") {
		t.Errorf("the working tree holds %q", got)
	}
	if got := git(t, bare, "show", "main:templates/default.md"); strings.Contains(got, "Ada") {
		t.Errorf("a template is stamped: %q", got)
	}
	if got := git(t, bare, "show", "main:plan.md"); strings.Contains(got, "author") {
		t.Errorf("an edited note is stamped: %q", got)
	}
}

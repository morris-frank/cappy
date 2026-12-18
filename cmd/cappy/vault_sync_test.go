package main

import (
	"context"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	teamvault "github.com/morris-frank/cappy/internal/teamvault/app"
)

func TestTheCommitterIsWhomTheIAPTokenNames(t *testing.T) {
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"ada@acme.example","aud":"x"}`))
	email, err := newTokenSource(envOf(map[string]string{envVaultToken: "header." + payload + ".signature"}), envVaultToken, noAccount).email(t.Context())
	if err != nil || email != "ada@acme.example" {
		t.Fatalf("email %q, %v", email, err)
	}
	if _, err := newTokenSource(envOf(map[string]string{envVaultToken: "opaque"}), envVaultToken, noAccount).email(t.Context()); err == nil || !strings.Contains(err.Error(), envVaultToken) {
		t.Fatalf("a token naming nobody is %v", err)
	}
}

func TestTheOwnerStampedOnANewNoteIsTheNameTheTokenGives(t *testing.T) {
	for claims, want := range map[string]string{
		`{"email":"ada@acme.example","name":" Ada Lovelace "}`: "Ada Lovelace",
		`{"email":"ada@acme.example"}`:                         "",
	} {
		token := "header." + base64.RawURLEncoding.EncodeToString([]byte(claims)) + ".signature"
		email, name, err := newTokenSource(envOf(map[string]string{envVaultToken: token}), envVaultToken, noAccount).who(t.Context())
		if err != nil || email != "ada@acme.example" || name != want {
			t.Errorf("%s: who = %q, %q, %v; want name %q", claims, email, name, err, want)
		}
	}
}

func TestNoVaultNamedIsNotAFailure(t *testing.T) {
	_, err := vaultTargetFrom(t.Context(), credentialEnv(map[string]string{envVaultDir: t.TempDir()}))
	if err == nil || !strings.Contains(err.Error(), envVaultURL) {
		t.Fatalf("no url is %v", err)
	}
	if newVaultCopies(credentialEnv(nil)) != nil {
		t.Fatal("the board reads a vault nobody named")
	}
}

// The desk's loop: cloned on its first look, an edit committed and pushed
// once it has held still, and a conflict copy on the board until deleted.
func TestTheDeskKeepsTheTeamVault(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	runGit(t, root, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(root, "seed")
	runGit(t, root, "clone", "--quiet", bare, seed)
	writeFile(t, filepath.Join(seed, "plan.md"), "the plan\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "--quiet", "-m", "seed")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")

	vaultRoot := filepath.Join(root, "vault")
	k := &vaultKeeper{
		target: vaultTarget{
			dir: filepath.Join(vaultRoot, teamDir), url: bare,
			me: teamvault.Identity{Email: "ada@acme.example", Desk: "studio"},
		},
		told:   map[string]bool{},
		settle: teamvault.Settle{Quiet: vaultQuiet},
	}
	ctx := context.Background()
	t0 := time.Now()
	k.look(ctx, t0)
	if k.repo == nil {
		t.Fatal("the first look cloned nothing")
	}

	writeFile(t, filepath.Join(k.target.dir, "ada.md"), "from ada\n")
	k.look(ctx, t0.Add(time.Second))
	if got := runGit(t, bare, "ls-tree", "--name-only", "main"); strings.Contains(got, "ada.md") {
		t.Fatal("pushed before the edit settled")
	}
	k.look(ctx, t0.Add(time.Second+vaultQuiet))
	if got := runGit(t, bare, "show", "main:ada.md"); got != "from ada" {
		t.Fatalf("remote holds %q", got)
	}

	copyPath := filepath.Join(k.target.dir, "plan (conflict 2026-10-04).md")
	writeFile(t, copyPath, "mine\n")
	board := newVaultCopies(credentialEnv(map[string]string{envVaultDir: vaultRoot, envVaultURL: bare}))
	if got := board.list(t0); len(got) != 1 {
		t.Fatalf("the board shows %v", got)
	}
	if err := os.Remove(copyPath); err != nil {
		t.Fatal(err)
	}
	if got := board.list(t0.Add(vaultLook)); len(got) != 0 {
		t.Fatalf("a deleted copy is still shown: %v", got)
	}
}

// git's own housekeeping between two syncs (a repack moving every object
// into a new pack) does not stop the next: the checkout is read afresh, not
// through the pack list of an earlier open (2026-12-09's "object not found").
func TestTheDeskSyncsAfterGitRepacksTheCheckout(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	runGit(t, root, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(root, "seed")
	runGit(t, root, "clone", "--quiet", bare, seed)
	writeFile(t, filepath.Join(seed, "plan.md"), "the plan\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "--quiet", "-m", "seed")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")

	k := &vaultKeeper{
		target: vaultTarget{dir: filepath.Join(root, "vault", teamDir), url: bare, me: teamvault.Identity{Email: "ada@acme.example", Desk: "studio"}},
		told:   map[string]bool{},
		settle: teamvault.Settle{Quiet: vaultQuiet},
	}
	ctx, t0 := context.Background(), time.Now()
	k.look(ctx, t0)
	writeFile(t, filepath.Join(k.target.dir, "ada.md"), "from ada\n")
	k.look(ctx, t0.Add(time.Second))
	k.look(ctx, t0.Add(time.Second+vaultQuiet))

	runGit(t, k.target.dir, "gc", "--quiet", "--prune=now")
	writeFile(t, filepath.Join(k.target.dir, "ada.md"), "again\n")
	k.look(ctx, t0.Add(2*time.Second+vaultQuiet))
	k.look(ctx, t0.Add(2*time.Second+2*vaultQuiet))
	if got := runGit(t, bare, "show", "main:ada.md"); got != "again" {
		t.Fatalf("after a repack the remote holds %q, want the edit pushed", got)
	}
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=bob", "GIT_AUTHOR_EMAIL=bob@acme.example",
		"GIT_COMMITTER_NAME=bob", "GIT_COMMITTER_EMAIL=bob@acme.example", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// look's outcomes, each pinned: when it opens the checkout, syncs, logs and
// backs off. The vault root's shared files are installed beside the checkout
// on a sync, so a test matches the keeper's own lines alone.
func TestTheDeskLooksBeforeItActs(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	ctx := context.Background()
	keeper := func(t *testing.T, url string) (*vaultKeeper, *vaultSaid) {
		said := &vaultSaid{}
		return &vaultKeeper{
			target: vaultTarget{dir: filepath.Join(t.TempDir(), "vault", teamDir), url: url, me: teamvault.Identity{Email: "ada@acme.example", Desk: "studio"}},
			told:   map[string]bool{}, settle: teamvault.Settle{Quiet: vaultQuiet}, said: said,
		}, said
	}

	t.Run("no checkout and the interval not due opens nothing", func(t *testing.T) {
		log := capturedLog(t)
		k, said := keeper(t, seededTeamVault(t))
		t0 := time.Now()
		k.pulled = t0
		k.look(ctx, t0.Add(vaultPull-time.Second))
		if k.repo != nil || !k.pulled.Equal(t0) || log.Len() != 0 || said.read().Kept {
			t.Fatalf("repo %v, pulled %v, said %+v, log %q", k.repo, k.pulled, said.read(), log)
		}
		if _, err := os.Stat(k.target.dir); !os.IsNotExist(err) {
			t.Fatalf("the checkout was touched: %v", err)
		}
	})

	t.Run("a failed open is logged and tried again a pull later", func(t *testing.T) {
		log := capturedLog(t)
		k, said := keeper(t, filepath.Join(t.TempDir(), "missing.git"))
		t0 := time.Now()
		k.look(ctx, t0)
		if k.repo != nil || !k.pulled.Equal(t0) || strings.Count(log.String(), "could not be opened") != 1 || said.read().Kept {
			t.Fatalf("repo %v, pulled %v, said %+v, log %q", k.repo, k.pulled, said.read(), log)
		}
		log.Reset()
		k.look(ctx, t0.Add(vaultPull-time.Second))
		if !k.pulled.Equal(t0) || log.Len() != 0 {
			t.Fatalf("did not back off: pulled %v, log %q", k.pulled, log)
		}
		k.look(ctx, t0.Add(vaultPull))
		if !k.pulled.Equal(t0.Add(vaultPull)) || !strings.Contains(log.String(), "could not be opened") {
			t.Fatalf("not tried again: pulled %v, log %q", k.pulled, log)
		}
	})

	t.Run("a tree that cannot be read is logged and not synced", func(t *testing.T) {
		log := capturedLog(t)
		k, said := keeper(t, seededTeamVault(t))
		t0 := time.Now()
		k.look(ctx, t0)
		locked := filepath.Join(k.target.dir, "locked")
		if err := os.Mkdir(locked, 0o000); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.Chmod(locked, 0o750) })
		log.Reset()
		k.look(ctx, t0.Add(vaultPull))
		if !k.pulled.Equal(t0) || !strings.Contains(log.String(), "could not be read") || !said.read().Synced.Equal(t0) {
			t.Fatalf("pulled %v, said %+v, log %q", k.pulled, said.read(), log)
		}
	})

	t.Run("an unsettled tree within the interval is left alone", func(t *testing.T) {
		log := capturedLog(t)
		k, said := keeper(t, seededTeamVault(t))
		t0 := time.Now()
		k.look(ctx, t0)
		log.Reset()
		k.look(ctx, t0.Add(vaultQuiet))
		writeFile(t, filepath.Join(k.target.dir, "ada.md"), "from ada\n")
		k.look(ctx, t0.Add(vaultQuiet+time.Second))
		if !k.pulled.Equal(t0) || log.Len() != 0 || !said.read().Synced.Equal(t0) {
			t.Fatalf("pulled %v, said %+v, log %q", k.pulled, said.read(), log)
		}
	})

	t.Run("a sync that succeeds is said and logged", func(t *testing.T) {
		log := capturedLog(t)
		k, said := keeper(t, seededTeamVault(t))
		t0 := time.Now()
		k.look(ctx, t0)
		if k.repo == nil || !k.pulled.Equal(t0) || !said.read().Synced.Equal(t0) || strings.Contains(log.String(), "level=ERROR") {
			t.Fatalf("the clone: repo %v, pulled %v, said %+v, log %q", k.repo, k.pulled, said.read(), log)
		}
		writeFile(t, filepath.Join(k.target.dir, "ada.md"), "from ada\n")
		k.look(ctx, t0.Add(time.Second))
		at := t0.Add(time.Second + vaultQuiet)
		k.look(ctx, at)
		if r := said.read(); !k.pulled.Equal(at) || !r.Synced.Equal(at) || r.Err != nil || !strings.Contains(log.String(), "the team vault is pushed") {
			t.Fatalf("pulled %v, said %+v, log %q", k.pulled, r, log)
		}
	})

	t.Run("a sync that fails is said, logged and not retried until the tree changes", func(t *testing.T) {
		log := capturedLog(t)
		bare := seededTeamVault(t)
		k, said := keeper(t, bare)
		t0 := time.Now()
		k.look(ctx, t0)
		if err := os.Rename(bare, bare+".gone"); err != nil {
			t.Fatal(err)
		}
		writeFile(t, filepath.Join(k.target.dir, "ada.md"), "from ada\n")
		k.look(ctx, t0.Add(time.Second))
		at := t0.Add(time.Second + vaultQuiet)
		k.look(ctx, at)
		if r := said.read(); !k.pulled.Equal(at) || !r.Synced.Equal(t0) || r.Err == nil || !strings.Contains(log.String(), "did not sync") {
			t.Fatalf("pulled %v, said %+v, log %q", k.pulled, r, log)
		}
		log.Reset()
		k.look(ctx, at.Add(vaultQuiet))
		if !k.pulled.Equal(at) || log.Len() != 0 {
			t.Fatalf("retried at once: pulled %v, log %q", k.pulled, log)
		}
	})
}

// seededTeamVault is a bare team vault holding one commit on main.
func seededTeamVault(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	runGit(t, root, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(root, "seed")
	runGit(t, root, "clone", "--quiet", bare, seed)
	writeFile(t, filepath.Join(seed, "plan.md"), "the plan\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "--quiet", "-m", "seed")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")
	return bare
}

// An edit still being made when the pull interval comes round is not
// committed half-way: a whiteboard saving every few seconds under a long
// CAPPY_VAULT_QUIET is pushed once, after it holds still.
func TestThePullIntervalWaitsForAnEditToSettle(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	runGit(t, root, "init", "--quiet", "--bare", "--initial-branch=main", bare)
	seed := filepath.Join(root, "seed")
	runGit(t, root, "clone", "--quiet", bare, seed)
	writeFile(t, filepath.Join(seed, "plan.md"), "the plan\n")
	runGit(t, seed, "add", "-A")
	runGit(t, seed, "commit", "--quiet", "-m", "seed")
	runGit(t, seed, "push", "--quiet", "origin", "HEAD:main")

	quiet := 5 * time.Minute
	k := &vaultKeeper{
		target: vaultTarget{dir: filepath.Join(root, "vault", teamDir), url: bare, me: teamvault.Identity{Email: "ada@acme.example", Desk: "studio"}},
		told:   map[string]bool{},
		settle: teamvault.Settle{Quiet: quiet},
	}
	ctx, t0 := context.Background(), time.Now()
	k.look(ctx, t0)
	board := filepath.Join(k.target.dir, "board.md")
	at := t0
	for i := range 4 {
		at = t0.Add(time.Duration(i+1) * vaultPull)
		writeFile(t, board, fmt.Sprintf("stroke %d\n", i))
		k.look(ctx, at)
		k.look(ctx, at.Add(time.Second))
	}
	if got := runGit(t, bare, "ls-tree", "--name-only", "main"); strings.Contains(got, "board.md") {
		t.Fatal("a pull interval pushed an edit still being made")
	}
	k.look(ctx, at.Add(quiet))
	if got := runGit(t, bare, "show", "main:board.md"); got != "stroke 3" {
		t.Fatalf("remote holds %q, want the settled edit", got)
	}
}

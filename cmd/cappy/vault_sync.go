package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/teamvault/adapter/checkout"
	teamvault "github.com/morris-frank/cappy/internal/teamvault/app"
)

// The team vault, kept by the desk as <CAPPY_VAULT_DIR>/team: a checkout of
// `cappy-corpus serve`'s git remote at CAPPY_VAULT_URL, reached as the dev with
// token_source.go's token for the same serve `cappy capture render` reads. Cappy
// stores no credential but `cappy login`'s; it keeps what the reader was given.
const (
	envVaultURL   = "CAPPY_VAULT_URL"
	envVaultToken = "CAPPY_CORPUS_TOKEN"
	// envVaultQuiet lengthens vaultQuiet on one desk (a Go duration, "5m"):
	// a whiteboard saving every few seconds is then one commit, not dozens.
	envVaultQuiet = "CAPPY_VAULT_QUIET"
	teamDir       = "team"
)

// How the desk keeps it: a commit and push a few seconds after edits settle,
// a pull on an interval, and the tree looked at between.
var (
	vaultQuiet = 3 * time.Second
	vaultPull  = time.Minute
	vaultLook  = time.Second
)

var errNoVault = errors.New("no team vault is named")

// vaultTarget is where the checkout is, what it pulls from, and who commits.
type vaultTarget struct {
	dir, url string
	tokens   tokenSource
	me       teamvault.Identity
}

func vaultTargetFrom(ctx context.Context, getenv func(string) string) (vaultTarget, error) {
	url := strings.TrimSpace(getenv(envVaultURL))
	if url == "" {
		return vaultTarget{}, fmt.Errorf("%w: %s is not set", errNoVault, envVaultURL)
	}
	root := strings.TrimSpace(getenv(envVaultDir))
	if root == "" {
		return vaultTarget{}, fmt.Errorf("%s is not set, so the team vault has nowhere to live", envVaultDir)
	}
	// `serve` takes a push only of commits its caller authored, so the
	// token's email is who commits; its name is who owns a note they add.
	tokens := newTokenSource(getenv, envVaultToken, gceAccount)
	email, name, err := tokens.who(ctx)
	if err != nil {
		return vaultTarget{}, err
	}
	return vaultTarget{
		dir: filepath.Join(root, teamDir), url: tokens.hosted(url), tokens: tokens,
		me: teamvault.Identity{Email: email, Desk: deskName(), Name: name},
	}, nil
}

// open opens the checkout, cloning it where there is none, every request
// signed with the token current when it is sent.
func (v vaultTarget) open(ctx context.Context) (*checkout.Repo, error) {
	return checkout.Open(ctx, v.dir, v.url, v.me, checkout.WithHTTPClient(v.tokens.client(httpx.New())))
}

// deskName is this machine, as its commits name it.
func deskName() string {
	host, err := os.Hostname()
	if err != nil || host == "" {
		return "desk"
	}
	return strings.TrimSuffix(host, ".local")
}

// serveVault keeps the team vault until ctx ends. Nothing named is one log
// line; a remote not answering is logged and tried again on the next pull.
func serveVault(ctx context.Context, getenv func(string) string, said *vaultSaid) {
	target, err := vaultTargetFrom(ctx, getenv)
	if errors.Is(err, errNoVault) {
		slog.InfoContext(ctx, "desk: the team vault is not kept here", "why", err.Error())
		return
	}
	said.synced(time.Time{}, err)
	if err != nil {
		slog.ErrorContext(ctx, "desk: the team vault is not kept", "err", err)
		return
	}
	quiet := vaultQuiet
	if d, err := time.ParseDuration(strings.TrimSpace(getenv(envVaultQuiet))); err == nil && d > quiet {
		quiet = d
	}
	keeper := &vaultKeeper{target: target, told: map[string]bool{}, settle: teamvault.Settle{Quiet: quiet}, said: said}
	look := time.NewTicker(vaultLook)
	defer look.Stop()
	for {
		keeper.look(ctx, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-look.C:
		}
	}
}

// vaultKeeper is one desk's loop over the checkout.
type vaultKeeper struct {
	target vaultTarget
	repo   *checkout.Repo
	settle teamvault.Settle
	// pulled is when the last sync or clone was tried.
	pulled time.Time
	// told is each other desk already said.
	told map[string]bool
	said *vaultSaid
}

// look syncs when the tree has settled after an edit or a pull is due. With
// no checkout yet, only a due pull opens (clones) one, and that first open is
// the one the sync uses.
func (k *vaultKeeper) look(ctx context.Context, now time.Time) {
	interval := now.Sub(k.pulled) >= vaultPull
	var opened *checkout.Repo
	if k.repo == nil {
		if !interval {
			return
		}
		k.pulled = now
		if opened = k.open(ctx); opened == nil {
			return
		}
	}
	scan, err := checkout.Scan(k.target.dir)
	if err != nil {
		slog.ErrorContext(ctx, "desk: the team vault could not be read", "err", err)
		return
	}
	if !k.settle.Due(scan.Print, now) && (!interval || k.settle.Pending()) {
		return
	}
	k.pulled = now
	if opened == nil {
		if opened = k.open(ctx); opened == nil {
			return
		}
	}
	out, err := teamvault.Sync(ctx, opened, k.target.me, now)
	if after, scanErr := checkout.Scan(k.target.dir); scanErr == nil {
		k.settle.Seen(after.Print)
	}
	k.report(ctx, out, err)
	k.said.synced(now, err)
	if err == nil {
		installVaultRoot(ctx, filepath.Dir(k.target.dir))
	}
}

// open opens the checkout afresh, keeping it as k.repo, or logs why not and
// is nil. Afresh for every sync: go-git reads the pack list once per open, so
// a checkout held across git's own repack misses every object it moved
// ("object not found" for hours, 2026-12-09).
func (k *vaultKeeper) open(ctx context.Context) *checkout.Repo {
	repo, err := k.target.open(ctx)
	if err != nil {
		slog.ErrorContext(ctx, "desk: the team vault could not be opened", "err", err)
		return nil
	}
	k.repo = repo
	return repo
}

func (k *vaultKeeper) report(ctx context.Context, out teamvault.Outcome, err error) {
	for _, copyPath := range out.Copies {
		slog.WarnContext(ctx, "desk: the team vault changed a note here and there at once; theirs is at its path and yours beside it until you delete it",
			"copy", filepath.Join(k.target.dir, filepath.FromSlash(copyPath)))
	}
	for _, desk := range out.OtherDesks {
		if !k.told[desk] {
			k.told[desk] = true
			slog.WarnContext(ctx, "desk: your team vault is also kept on another desk; each commits as you, and an edit made on both at once becomes a conflict copy",
				"desk", desk, "here", k.target.me.Desk)
		}
	}
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "desk: the team vault did not sync", "err", err)
	case out.Pushed:
		slog.InfoContext(ctx, "desk: the team vault is pushed")
	}
}

// vaultSaid is the keeper's last word, for the menu bar: whether the vault is
// kept, when it last synced, and why it did not. A nil one hears nothing.
type vaultSaid struct {
	mu      sync.Mutex
	reading menubar.VaultReading
}

// synced records a sync at now, or err; a zero now is the vault being kept
// and nothing synced yet.
func (s *vaultSaid) synced(now time.Time, err error) {
	if s == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reading.Kept, s.reading.Err = true, err
	if err == nil && !now.IsZero() {
		s.reading.Synced = now
	}
}

func (s *vaultSaid) read() menubar.VaultReading {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reading
}

// vaultCopies is what the board shows of the team vault: the conflict copies
// still in the checkout, read again at most every vaultLook, so a copy
// deleted by hand leaves the board on its own.
type vaultCopies struct {
	dir string

	mu     sync.Mutex
	read   time.Time
	copies []string
}

func newVaultCopies(getenv func(string) string) *vaultCopies {
	root := strings.TrimSpace(getenv(envVaultDir))
	if root == "" || strings.TrimSpace(getenv(envVaultURL)) == "" {
		return nil
	}
	return &vaultCopies{dir: filepath.Join(root, teamDir)}
}

func (v *vaultCopies) list(now time.Time) []string {
	if v == nil {
		return nil
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if now.Sub(v.read) >= vaultLook {
		v.read = now
		if scan, err := checkout.Scan(v.dir); err == nil {
			v.copies = scan.Copies
		}
	}
	return v.copies
}

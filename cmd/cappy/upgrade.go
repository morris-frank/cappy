package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/selfupdate"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// releasePublicKey verifies the SHA256SUMS release.yml signs. Its secret half
// is the MINISIGN_SECRET_KEY repository secret and nowhere in this tree;
// rotating it is a new key here and a new secret there, in one release.
const releasePublicKey = "RWQeC5/JDtE5LSneqqIitWvvj/CdVuDWZO5pAbqALTlUbcTo0pbvCaMY"

// deskPIDFile is where `cappy watch` records itself for `cappy upgrade` to
// signal, beside desk.lock and distinct from cappy-worker's serve.pid, since the
// two may share a data root.
const deskPIDFile = "desk.pid"

// releaseAsset is this build's file in a release, as release.yml names it.
func releaseAsset() string { return "cappy-" + runtime.GOOS + "-" + runtime.GOARCH }

// newUpgradeCmd installs what the worker's release row reads: the repository
// is private, and the worker holds the GitHub token cappy does not. The
// worker only carries the bytes; the signature, checked here, vouches for them.
func newUpgradeCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "upgrade-desk")
	cmd.Long = "Download the latest release's cappy for this machine, install it over this one and hand a running\n" +
		"`cappy watch` over to it.\n\n" +
		"The release's SHA256SUMS must carry the signature of the key built into cappy, and the download must\n" +
		"hash to the digest it names, before anything runs it. The binary it replaces is kept beside it as\n" +
		"cappy.prev, or beside Cappy.app when it is the bundle's, so a rollback is a move."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		return upgradeDesk(cmd.Context(), w, cmd.OutOrStdout())
	}
	return cmd
}

// upgradeDesk is `cappy upgrade`, and `cappy watch`'s own once a day.
func upgradeDesk(ctx context.Context, w *worker, stdout io.Writer) error {
	live, pidFile, err := deskPaths()
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, err)
	}
	u, err := deskUpgradeFor(ctx, w, live, pidFile)
	if err != nil {
		return err
	}
	return u.run(ctx, stdout)
}

// deskUpgrade is the composition both halves share: `cappy upgrade` stages,
// installs and signals, and `cappy watch` execs the same live path when
// signalled.
type deskUpgrade struct {
	release selfupdate.Release
	app     selfupdate.Release
	svc     selfupdate.Service
	signal  func(pidFile string) (int, error)
	pidFile string
}

func deskUpgradeFor(ctx context.Context, w *worker, live, pidFile string) (deskUpgrade, error) {
	release, err := releaseFor(ctx, w, releaseAsset())
	if err != nil {
		return deskUpgrade{}, err
	}
	app, err := releaseFor(ctx, w, appAsset())
	if err != nil {
		return deskUpgrade{}, err
	}
	return deskUpgrade{
		release: release,
		app:     app,
		svc:     selfupdate.Service{Live: live, Check: selfupdate.CommandChecker{}, Handover: handover.Exec{}},
		signal:  handover.Signal,
		pidFile: pidFile,
	}, nil
}

// releaseFor reads asset from the latest release through the worker's release
// row, vouched for by the key built into cappy.
func releaseFor(ctx context.Context, w *worker, asset string) (selfupdate.Release, error) {
	op, err := w.operation("release")
	if err != nil {
		return selfupdate.Release{}, err
	}
	t := w.workers.active()
	header := http.Header{}
	if w.signed(t) {
		token, err := w.tokens.token(ctx, w.path(t, op))
		if err != nil {
			return selfupdate.Release{}, err
		}
		header.Set("Authorization", "Bearer "+token)
	}
	return selfupdate.Release{
		BaseURL:   w.path(t, op),
		Asset:     asset,
		PublicKey: releasePublicKey,
		Client:    httpx.New(httpx.WithTimeout(10*time.Minute), httpx.WithRetry(3, time.Second)),
		Header:    header,
	}, nil
}

func (u deskUpgrade) run(ctx context.Context, stdout io.Writer) error {
	// A failure here is Stage's to classify, which reads the manifest again.
	if signed, err := u.release.Signed(ctx); err == nil && hashesTo(u.svc.Live, signed) {
		cli.Writef(stdout, "cappy at %s is already the latest release\n", u.svc.Live)
		return nil
	}
	if inBundle(u.svc.Live) {
		if err := u.installApp(ctx, u.svc.Live); err != nil {
			return err
		}
		cli.Writef(stdout, "installed the latest Cappy.app around %s\n", u.svc.Live)
		return u.handOver(stdout)
	}
	digest, err := u.release.Stage(ctx, u.svc.Staged())
	if err != nil {
		return stageError(err)
	}
	u.svc.Digest = digest
	installed, err := u.svc.Prepare(ctx)
	if err != nil {
		return err
	}
	cli.Writef(stdout, "installed cappy %s at %s\n", installed, u.svc.Live)
	return u.handOver(stdout)
}

// stageError is a refused release as itself, and anything else as the
// release being out of reach.
func stageError(err error) error {
	if errors.Is(err, selfupdate.ErrUnsigned) || errors.Is(err, selfupdate.ErrWrongDigest) {
		return err
	}
	return cli.NewExitError(cli.ExitDependencyUnavailable, err)
}

func (u deskUpgrade) handOver(stdout io.Writer) error {
	pid, err := u.signal(u.pidFile)
	if errors.Is(err, handover.ErrNoDaemon) {
		cli.Writef(stdout, "no cappy watch to hand over; the next start runs it\n")
		return nil
	}
	if err != nil {
		return err
	}
	cli.Writef(stdout, "handed pid %d over to it\n", pid)
	return nil
}

func hashesTo(path, digest string) bool {
	body, err := os.ReadFile(path)
	sum := sha256.Sum256(body)
	return err == nil && hex.EncodeToString(sum[:]) == digest
}

// releaseBuild is whether v is a release's own version: not "dev", and not
// install-local's `git describe`, whose "-<n>-g<sha>" or "-dirty" a release
// tag never has, so a developer's own build outlives the next minute.
func releaseBuild(v string) bool { return v != "dev" && !strings.Contains(v, "-") }

// upgradeDaily is the desk's once a day: due on its first look, then a day
// after the last. Wall time, since a sleeping Mac's monotonic clock stands
// still.
type upgradeDaily struct{ last time.Time }

func (d *upgradeDaily) due(now time.Time) bool {
	now = now.Round(0)
	if !d.last.IsZero() && now.Sub(d.last) < 24*time.Hour {
		return false
	}
	d.last = now
	return true
}

// serveUpgrades upgrades the desk as `cappy upgrade` does, a minute after
// start and then once a day, until ctx ends or the handover replaces this
// process. A failure is the menu's line and a log line, never a dialog. A dev
// build is never replaced by a release.
func serveUpgrades(ctx context.Context, w *worker, said *upgradeSaid) {
	if !releaseBuild(version) {
		slog.InfoContext(ctx, "desk: a dev build does not upgrade itself", "version", version)
		return
	}
	var daily upgradeDaily
	tick := time.NewTicker(time.Minute)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
		if daily.due(time.Now()) {
			said.tried(ctx, upgradeDesk(ctx, w, io.Discard))
		}
	}
}

// upgradeSaid is the last self-upgrade's failure, for the menu bar, until one
// succeeds, and the menu's Upgrade Cappy, nil on a dev build, as
// serveUpgrades' is.
type upgradeSaid struct {
	mu      sync.Mutex
	failed  string
	upgrade func(context.Context) error
}

func (s *upgradeSaid) tried(ctx context.Context, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.failed = ""
	if err != nil {
		slog.ErrorContext(ctx, "desk: the upgrade failed", "err", err)
		s.failed = upgradeReason(err)
	}
}

// upgradeReason is err in a menu line's few words: a refusal named, anything
// else its innermost cause.
func upgradeReason(err error) string {
	switch {
	case errors.Is(err, selfupdate.ErrUnsigned):
		return "release not signed"
	case errors.Is(err, selfupdate.ErrWrongDigest):
		return "release digest mismatch"
	case errors.Is(err, selfupdate.ErrUnusable):
		return "release does not run"
	}
	reason := err.Error()
	if i := strings.LastIndex(reason, ": "); i >= 0 {
		reason = reason[i+2:]
	}
	if r := []rune(reason); len(r) > 60 {
		reason = string(r[:59]) + "…"
	}
	return reason
}

// with is desk's menu with Upgrade Cappy and the last failure under it.
func (s *upgradeSaid) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		if s.upgrade != nil {
			d.Upgrade = func(ctx context.Context) { s.tried(ctx, s.upgrade(ctx)) }
		}
		s.mu.Lock()
		d.UpdateFailed = s.failed
		s.mu.Unlock()
		return d
	}
}

// deskPaths are the desk's binary — deskBinary over the one this process runs
// from, symlinks resolved so the install replaces the file and not the link —
// and the desk's pid file.
func deskPaths() (live, pidFile string, err error) {
	exe, err := os.Executable()
	if err != nil {
		return "", "", fmt.Errorf("upgrade: cannot tell where this cappy is installed: %w", err)
	}
	if live, err = filepath.EvalSymlinks(exe); err != nil {
		return "", "", err
	}
	if home, err := os.UserHomeDir(); err == nil {
		live = deskBinary(live, bundleLocations(home))
	}
	if pidFile, err = datadir.Path(deskPIDFile); err != nil {
		return "", "", err
	}
	return live, pidFile, nil
}

// armDeskHandover records the desk's pid and replaces this process with the
// installed cappy when SIGHUP arrives, as cappy-worker's armHandover does for the
// worker. A desk that cannot arm it still runs: the next start runs an
// installed binary either way.
func armDeskHandover(ctx context.Context) func() {
	live, pidFile, err := deskPaths()
	if err != nil {
		slog.WarnContext(ctx, "watch: no self-upgrade in this process", "err", err)
		return func() {}
	}
	removePID, err := handover.WritePID(pidFile)
	if err != nil {
		slog.WarnContext(ctx, "watch: could not record the pid; `cappy upgrade` will not find this process", "err", err)
		return func() {}
	}
	svc := selfupdate.Service{Live: live, Handover: handover.Exec{}}

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
		case <-done:
		case <-hup:
			slog.InfoContext(ctx, "watch: handing over", "binary", svc.Live)
			if err := svc.Complete(os.Args); err != nil {
				slog.ErrorContext(ctx, "watch: handover failed; still running the previous binary", "err", err)
			}
		}
	}()
	return func() {
		signal.Stop(hup)
		close(done)
		removePID()
	}
}

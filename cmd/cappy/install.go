package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// newInstallCmd explicitly registers or removes the watch login service.
// Running watch from a terminal never registers it.
func newInstallCmd() *cobra.Command {
	var remove bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "install-desk")
	cmd.Long = "Write ~/Library/LaunchAgents/" + deskLabel + ".plist running this cappy's `watch` at login and\n" +
		"keeping it alive, logging under ~/Library/Logs/cappy, and bootstrap it. Re-running it replaces\n" +
		"what is installed. `--remove` boots it out and deletes the plist.\n\n" +
		"The plist names Cappy.app's executable when this cappy is it, or when ~/Applications or\n" +
		"/Applications holds a Cappy.app, and this binary otherwise. `cappy upgrade` installs over the\n" +
		"same path, so an upgrade hands the running service the new binary without a reinstall.\n\n" +
		"Under Windows WSL, register and start a Task Scheduler task for the current\n" +
		"Windows account, WSL distribution and Linux user. `--remove` stops and removes it."
	cmd.Flags().BoolVar(&remove, "remove", false, "stop and remove the login service")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		s, err := localWatchService()
		if err != nil {
			return err
		}
		if remove {
			return s.remove(cmd.Context(), cmd.OutOrStdout())
		}
		return s.install(cmd.Context(), cmd.OutOrStdout())
	}
	return cmd
}

type watchService interface {
	installed(context.Context) (string, error)
	install(context.Context, io.Writer) error
	remove(context.Context, io.Writer) error
}

func localWatchService() (watchService, error) {
	if inWSL() {
		return localWSLDesk()
	}
	return localDesk()
}

// localDesk is this machine's launchd agent for this cappy, exit 4 off a Mac.
func localDesk() (deskService, error) {
	if runtime.GOOS != "darwin" {
		return deskService{}, cli.NewExitError(cli.ExitDependencyUnavailable,
			fmt.Errorf("the desk login service requires macOS or Windows WSL (running %s)", runtime.GOOS))
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return deskService{}, cli.NewExitError(cli.ExitDependencyUnavailable, err)
	}
	live, _, err := deskPaths()
	if err != nil {
		return deskService{}, cli.NewExitError(cli.ExitDependencyUnavailable, err)
	}
	return newDeskService(home, live, os.Getenv("PATH"), "gui/"+strconv.Itoa(os.Getuid()), launchctl), nil
}

// launchctl runs launchctl, the gap named as AGENTS.md's shelling-out rule
// asks: launchd is reachable through XPC and a private framework or through
// this binary, and nothing in the standard library speaks either.
func launchctl(ctx context.Context, args ...string) error {
	out, err := exec.CommandContext(ctx, "launchctl", args...).CombinedOutput()
	if err != nil {
		return fmt.Errorf("launchctl %s: %w: %s", args[0], err, out)
	}
	return nil
}

// deskQuit is the menu's Quit: under launchd, which names the job in
// XPC_SERVICE_NAME, the agent booted out of domain first, or KeepAlive starts
// it again; its plist stays, so the next login starts it. Then stop. The
// bootout outlives the press's context, which the bootout itself ends.
func deskQuit(getenv func(string) string, domain string, run func(context.Context, ...string) error, stop func()) func(context.Context) {
	return func(ctx context.Context) {
		if getenv("XPC_SERVICE_NAME") == deskLabel {
			if err := run(context.WithoutCancel(ctx), "bootout", domain+"/"+deskLabel); err != nil {
				slog.WarnContext(ctx, "desk: quit", "err", err)
			}
		}
		stop()
	}
}

// deskService is the desk's launchd agent, launchctl behind a port so a test
// installs one without asking this machine's launchd.
type deskService struct {
	home      string
	agent     launchAgent
	domain    string
	launchctl func(ctx context.Context, args ...string) error
}

func newDeskService(home, live, path, domain string, run func(context.Context, ...string) error) deskService {
	return deskService{
		home: home,
		agent: launchAgent{
			Binary: live,
			LogDir: filepath.Join(home, "Library", "Logs", "cappy"),
			Path:   path,
			Home:   home,
		},
		domain:    domain,
		launchctl: run,
	}
}

func (s deskService) plist() string {
	return filepath.Join(s.home, "Library", "LaunchAgents", deskLabel+".plist")
}

func (s deskService) installed(context.Context) (string, error) {
	if _, err := os.Stat(s.plist()); err == nil {
		return s.plist(), nil
	}
	return "", nil
}

func (s deskService) target() string { return s.domain + "/" + deskLabel }

func (s deskService) install(ctx context.Context, stdout io.Writer) error {
	body, err := s.agent.render()
	if err != nil {
		return err
	}
	for _, dir := range []string{filepath.Dir(s.plist()), s.agent.LogDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return err
		}
	}
	if err := s.stop(ctx); err != nil {
		return err
	}
	if err := atomicfile.Replace(s.plist(), body, 0o644); err != nil {
		return err
	}
	if err := s.launchctl(ctx, "bootstrap", s.domain, s.plist()); err != nil {
		return err
	}
	// A label the dev once disabled stays disabled across a bootstrap.
	if err := s.launchctl(ctx, "enable", s.target()); err != nil {
		return err
	}
	cli.Writef(stdout, "installed and started %s, running %s watch\nlogs: %s\n", deskLabel, s.agent.Binary, s.agent.LogDir)
	s.retire(ctx)
	return nil
}

// retire boots out every former label and deletes its plist, last, because
// the desk that calls it from `watch` may be running under one: the bootout
// ends that process, and the label just bootstrapped is the one left.
func (s deskService) retire(ctx context.Context) {
	for _, label := range formerLabels {
		plist := filepath.Join(s.home, "Library", "LaunchAgents", label+".plist")
		if _, err := os.Stat(plist); err != nil {
			continue
		}
		if err := os.Remove(plist); err != nil {
			slog.WarnContext(ctx, "desk: remove a former plist", "plist", plist, "err", err)
		}
		_ = s.launchctl(ctx, "bootout", s.domain+"/"+label)
	}
}

// adopt moves a desk whose `watch` launchd still starts under its former
// label onto deskLabel: the new plist written and bootstrapped, then the
// former booted out, which ends this process. True when it moved one, so the
// caller stops rather than run a second desk beside the new one.
func adopt(ctx context.Context, getenv func(string) string, s deskService) (bool, error) {
	if getenv("XPC_SERVICE_NAME") != formerLabels[0] {
		return false, nil
	}
	return true, s.install(ctx, io.Discard)
}

func (s deskService) remove(ctx context.Context, stdout io.Writer) error {
	if err := s.stop(ctx); err != nil {
		return err
	}
	if err := os.Remove(s.plist()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	cli.Writef(stdout, "removed %s\n", deskLabel)
	return nil
}

// stop boots the label out and waits for launchd to let it go: bootout
// returns before the job has stopped, and bootstrapping a label still loaded
// fails and leaves nothing running. A label not loaded is refused by bootout,
// which is the ordinary first install.
func (s deskService) stop(ctx context.Context) error {
	_ = s.launchctl(ctx, "bootout", s.target())
	for range 30 {
		if s.launchctl(ctx, "print", s.target()) != nil {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
	return fmt.Errorf("%s did not stop; not replacing a running service", deskLabel)
}

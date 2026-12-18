package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// quotaPushEvery is how often `cappy watch` measures and pushes: inside the
// worker's fifteen-minute reading age, and well clear of the usage endpoint's
// 429 for a token polled too often (claudeusage.go's claudeUsageReuse).
const quotaPushEvery = 5 * time.Minute

// claudeProfilesDir is where this desk keeps one Claude config directory per
// login, under the home directory.
const claudeProfilesDir = ".claude-profiles"

func newQuotaPushCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "quota-push")
	cmd.Long = "Measure each Claude login under ~/.claude-profiles and hand the worker each\n" +
		"account's quota: the windows' use and resets, when it was read, and that the desk\n" +
		"read it. No token or credential leaves this machine. The login Claude Code has\n" +
		"active (CLAUDE_CONFIG_DIR, else ~/.claude) is never refreshed. `cappy watch` runs\n" +
		"this every five minutes."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return err
		}
		lines, failed, err := pushQuotas(cmd.Context(), w, deskUsage(cmd.Context(), os.Getenv, home))
		for _, line := range lines {
			cli.Writef(cmd.OutOrStdout(), "%s\n", line)
		}
		if err != nil {
			return err
		}
		if failed > 0 {
			return cli.NewExitError(cli.ExitCapabilityFailure, errors.New("some readings were not pushed"))
		}
		return nil
	}
	return cmd
}

// serveQuotaPush pushes every quotaPushEvery while the desk runs. A tick that
// fails is one log line and the next tick tries again: a desk offline, or a
// worker not answering, is the usual case rather than a fault.
func serveQuotaPush(ctx context.Context, w *worker, getenv func(string) string) {
	home, err := os.UserHomeDir()
	if err != nil {
		slog.InfoContext(ctx, "desk: no home directory, so no quota is pushed", "err", err)
		return
	}
	// One source across ticks keeps its quarantine of dead refresh tokens;
	// its profiles are read again each tick, so a new login is measured.
	usage := deskUsage(ctx, getenv, home)
	serveEvery(ctx, quotaPushEvery, func(ctx context.Context) {
		usage.Profiles = deskUsage(ctx, getenv, home).Profiles
		lines, failed, err := pushQuotas(ctx, w, usage)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			slog.InfoContext(ctx, "desk: no quota was pushed this pass", "err", err)
		default:
			slog.InfoContext(ctx, "desk: quota pushed", "accounts", len(lines), "failed", failed)
		}
	})
}

// deskUsage measures every profile under home's claudeProfilesDir in
// process, keychain first on macOS, and never refreshes the one Claude Code
// has active. ~/.claude itself is not measured: Claude Code keeps its login
// under an unsuffixed keychain item, and it is the usual active one anyway.
// It keeps no cache, so nothing of a reading stays on the desk.
func deskUsage(ctx context.Context, getenv func(string) string, home string) *adapter.ClaudeUsage {
	dirs, _ := filepath.Glob(filepath.Join(home, claudeProfilesDir, "*"))
	var profiles []string
	for _, dir := range dirs {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			profiles = append(profiles, dir)
		}
	}
	listed := strings.Join(profiles, string(filepath.ListSeparator))
	active := getenv("CLAUDE_CONFIG_DIR")
	if active == "" {
		active = filepath.Join(home, ".claude")
	}
	return &adapter.ClaudeUsage{
		Profiles: agentrun.Profiles(ctx, func(key string) string {
			if key == agentrun.EnvClaudeCredentials {
				return listed
			}
			return ""
		}, adapter.ClaudeProfile{}),
		ActiveDir: active,
		Keychain:  adapter.PlatformKeychain(),
	}
}

// pushQuotas measures usage and posts each account's reading to the worker
// as quota-push, one line per account. A worker that does not answer ends the
// pass, since every later post would fail too; any other refusal is that
// account's failure.
func pushQuotas(ctx context.Context, w *worker, usage agentrun.UsageSource) ([]string, int, error) {
	readings, err := usage.Usage(ctx)
	if err != nil {
		return nil, 0, err
	}
	var (
		lines  []string
		failed int
	)
	for _, u := range readings {
		if u.Status != "ok" || !u.Quota.Known() {
			lines = append(lines, fmt.Sprintf("%s: unmeasured, not pushed: %s", u.Account, u.Status))
			continue
		}
		body, err := adapter.QuotaReadingJSON(u.Account, domain.SourceDesk, u.Quota)
		if err != nil {
			return lines, failed, err
		}
		answer, err := w.write(ctx, "quota-push", string(body))
		if err != nil {
			if errors.Is(err, errWorkerUnreachable) || ctx.Err() != nil {
				return lines, failed, err
			}
			failed++
			lines = append(lines, fmt.Sprintf("%s: %s, not pushed: %v", u.Account, u.Quota, err))
			continue
		}
		lines = append(lines, fmt.Sprintf("%s: %s, read %s: %s", u.Account, u.Quota, u.Quota.ReadAt.Format(time.TimeOnly), answer.Summary))
	}
	return lines, failed, nil
}

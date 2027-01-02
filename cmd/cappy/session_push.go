package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/localsession"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
)

// envClaudeConfigDirs is agentrun's rotation of Claude profiles, read here
// beside ~/.claude.
const envClaudeConfigDirs = "CAPPY_CLAUDE_CONFIG_DIRS"

// sessionsSentFile is the ledger of session files this desk has sent, by
// path, as they were when sent: a file unchanged since is not read again.
const sessionsSentFile = "sessions-sent.json"

// sessionPushEvery is how often `cappy watch` pushes, and livePushEvery how
// often under [fetch] live_sessions: often enough that a running session's
// page follows it, and a pass with nothing changed reads no file and sends
// nothing.
const (
	sessionPushEvery = time.Hour
	livePushEvery    = 5 * time.Minute
)

func newSessionPushCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "session-push")
	cmd.Long = "Send every Claude Code and Codex session on this machine — under ~/.claude, ~/.claude-api,\n" +
		"~/.claude-profiles/*, CAPPY_CLAUDE_CONFIG_DIRS, ~/.codex, ~/.codex-profiles/*, CODEX_HOME\n" +
		"and [codex] homes — to the corpus as you,\n" +
		"gzipped and unredacted: `cappy-corpus serve` redacts it, holds it and grants it to you\n" +
		"alone (and a corpus-admin), keeping its latest copy alone. A running session waits for\n" +
		"its end, unless [fetch] live_sessions sends it as it stands and again when it changes\n" +
		"or ends. One unchanged since it was sent is not read again. Serve already holding the\n" +
		"bytes counts as sent. `cappy watch` runs this every hour, or five minutes when live."
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		sent, failed, err := pushSessions(cmd.Context(), os.Getenv)
		if err != nil {
			return err
		}
		cli.Writef(cmd.OutOrStdout(), "%d sent, %d failed\n", sent, len(failed))
		for _, f := range failed {
			cli.Writef(cmd.ErrOrStderr(), "%s\n", f)
		}
		if len(failed) > 0 {
			return cli.NewExitError(cli.ExitCapabilityFailure, errors.New("some sessions were not sent"))
		}
		return nil
	}
	return cmd
}

// serveSessionPush pushes every sessionPushEvery, or livePushEvery, while
// the desk runs, a failure one log line a pass.
func serveSessionPush(ctx context.Context, getenv func(string) string) {
	every := sessionPushEvery
	if cfg, err := config.LoadFromDataDir(); err == nil && cfg.Fetch.LiveSessions {
		every = livePushEvery
	}
	serveEvery(ctx, every, func(ctx context.Context) {
		sent, failed, err := pushSessions(ctx, getenv)
		switch {
		case ctx.Err() != nil:
		case err != nil:
			slog.InfoContext(ctx, "desk: no session was pushed this pass", "err", err)
		case sent+len(failed) > 0:
			slog.InfoContext(ctx, "desk: sessions pushed", "sent", sent, "failed", len(failed))
		}
	})
}

// pushSessions sends every ended session the ledger does not hold as it is,
// and every running one under [fetch] live_sessions.
func pushSessions(ctx context.Context, getenv func(string) string) (int, []string, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return 0, nil, err
	}
	corpus, err := corpusSource(ctx, cfg.Fetch, getenv)
	if err != nil {
		return 0, nil, err
	}
	ledger, err := datadir.Path(sessionsSentFile)
	if err != nil {
		return 0, nil, err
	}
	files, err := localsession.Find(claudeProfiles(getenv), codexHomes(getenv))
	if err != nil {
		return 0, nil, err
	}
	return sendSessions(ctx, corpus.hosted, ledger, files, localsession.NewProbe().Liveness, cfg.Fetch.LiveSessions, sessionBackoff)
}

// A batch is sent once it holds batchSessions sessions or batchBytes of them
// unzipped, a session larger alone: few enough requests that a first push of
// thousands stays clear of the gateway's ban (1200 a minute an address, with
// everything else the desk asks), and small enough that serve redacts one
// well inside its timeout and Cloud Run's 32 MiB a request.
const (
	batchSessions = 50
	batchBytes    = 32 << 20

	// throttledTries is how often a throttled batch is sent before the pass
	// ends, waiting sessionBackoff, then twice that, and so on, between.
	throttledTries = 5
	sessionBackoff = 30 * time.Second
)

// sendSessions is pushSessions past its configuration: every file liveness
// says ended, or running when live, and the ledger at ledger does not hold as
// it is, a running one stamped so that its end sends it again, sent through
// hosted in batches, the ledger written after each so an interrupted push
// resumes. A refusal (401, 403) ends the pass, since every later batch would
// be refused too; a throttled batch (429: the one instance busy, or the
// gateway's ban) is sent again after backoff, doubling, which is safe since
// serve answers bytes it holds 409.
func sendSessions(ctx context.Context, hosted hostedcustody.Client, ledger string, files []localsession.File, liveness func(localsession.File) localsession.Liveness, live bool, backoff time.Duration) (int, []string, error) {
	held, err := readLedger(ledger)
	if err != nil {
		return 0, nil, err
	}
	p := &sessionPusher{hosted: hosted, ledger: ledger, backoff: backoff, held: held}
	for _, f := range files {
		stamp, send := sessionToSend(held, f, liveness, live)
		if !send {
			continue
		}
		s, err := localsession.Read(ctx, f)
		switch {
		case errors.Is(err, localsession.ErrNotASession):
			p.hold(f.Path, stamp)
			continue
		case err != nil:
			p.fail(f, err.Error())
			continue
		}
		s.Running = strings.HasSuffix(stamp, runningStamp)
		if err := p.add(ctx, f, stamp, s); err != nil {
			return p.sent, p.failed, err
		}
	}
	return p.sent, p.failed, p.flush(ctx)
}

// sessionToSend is the stamp f is held as once sent, and whether to send
// it: not when held already as it is, measured or not, nor when it has not
// ended and is not sent running. Measuring liveness is the cost, so a file
// held as it is is not measured.
func sessionToSend(held map[string]string, f localsession.File, liveness func(localsession.File) localsession.Liveness, live bool) (string, bool) {
	stamp := sessionStamp(f)
	if held[f.Path] == stamp {
		return stamp, false
	}
	state := liveness(f)
	running := live && state.Running
	if running {
		stamp += runningStamp
	}
	return stamp, held[f.Path] != stamp && (state.Ended || running)
}

// sessionPusher is one pass of sendSessions: the batch it gathers, what it
// has sent and failed, and the ledger it stamps, written when stamped.
type sessionPusher struct {
	hosted  hostedcustody.Client
	ledger  string
	backoff time.Duration

	held    map[string]string
	stamped bool
	sent    int
	failed  []string

	batch  []localsession.File
	stamps []string
	read   []localsession.Sent
	size   int
}

// add puts s into the batch, to be held as stamp once sent, flushing first
// when it would take a batch past batchBytes and after when the batch holds
// batchSessions.
func (p *sessionPusher) add(ctx context.Context, f localsession.File, stamp string, s localsession.Sent) error {
	if len(p.batch) > 0 && p.size+len(s.Raw) > batchBytes {
		if err := p.flush(ctx); err != nil {
			return err
		}
	}
	p.batch, p.stamps, p.read, p.size = append(p.batch, f), append(p.stamps, stamp), append(p.read, s), p.size+len(s.Raw)
	if len(p.batch) < batchSessions {
		return nil
	}
	return p.flush(ctx)
}

// flush uploads the batch, records each session's outcome and writes the
// ledger if anything was stamped. A refusal, throttling past throttledTries
// or a cancelled context ends the pass and records nothing of the batch.
func (p *sessionPusher) flush(ctx context.Context) error {
	if len(p.batch) > 0 {
		answered, err := uploadSessions(ctx, p.hosted, p.read, p.backoff)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, hostedcustody.ErrRefused) || errors.Is(err, hostedcustody.ErrThrottled) {
			return err
		}
		p.record(answered, err)
		p.batch, p.stamps, p.read, p.size = nil, nil, nil, 0
	}
	if !p.stamped {
		return nil
	}
	p.stamped = false
	return writeLedger(p.ledger, p.held)
}

// record files each session of the batch as sent (201, or 409: serve holds
// it already) or failed, by serve's answer in order or the request's err.
func (p *sessionPusher) record(answered localsession.Outcomes, err error) {
	for i, f := range p.batch {
		switch {
		case err != nil:
			p.fail(f, err.Error())
		case i >= len(answered.Sessions):
			p.fail(f, "serve did not answer it")
		case answered.Sessions[i].Status == http.StatusCreated, answered.Sessions[i].Status == http.StatusConflict:
			p.sent++
			p.hold(f.Path, p.stamps[i])
		default:
			o := answered.Sessions[i]
			p.fail(f, fmt.Sprintf("%d %s", o.Status, o.Reason))
		}
	}
}

// hold stamps path into the ledger as stamp, so a later pass skips it.
func (p *sessionPusher) hold(path, stamp string) {
	p.held[path], p.stamped = stamp, true
}

func (p *sessionPusher) fail(f localsession.File, why string) {
	p.failed = append(p.failed, f.Path+": "+why)
}

// uploadSessions sends read as one batch, again after backoff, doubling, while
// it is throttled, throttledTries times in all.
func uploadSessions(ctx context.Context, hosted hostedcustody.Client, read []localsession.Sent, backoff time.Duration) (localsession.Outcomes, error) {
	newUploads := func(ctx context.Context, base string) (*http.Request, error) {
		return localsession.NewUploads(ctx, base, read)
	}
	for try, wait := 1, backoff; ; try, wait = try+1, 2*wait {
		var answered localsession.Outcomes
		err := hosted.UploadBatch(ctx, newUploads, &answered)
		if !errors.Is(err, hostedcustody.ErrThrottled) || try >= throttledTries {
			return answered, err
		}
		select {
		case <-ctx.Done():
			return localsession.Outcomes{}, ctx.Err()
		case <-time.After(wait):
		}
	}
}

// runningStamp marks a session sent running, so the same bytes ended are
// sent again and serve's note of them says so.
const runningStamp = " running"

// sessionStamp is how the ledger holds f: its size and modification time.
func sessionStamp(f localsession.File) string {
	return fmt.Sprintf("%d %s", f.Size, f.ModTime.UTC().Format(time.RFC3339Nano))
}

// readLedger is the ledger at path, empty when there is none yet.
func readLedger(path string) (map[string]string, error) {
	held := map[string]string{}
	switch data, err := os.ReadFile(path); {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, err
	default:
		if err := json.Unmarshal(data, &held); err != nil {
			return nil, fmt.Errorf("%s: %w", path, err)
		}
	}
	return held, nil
}

func writeLedger(path string, held map[string]string) error {
	data, err := json.MarshalIndent(held, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Replace(path, append(data, '\n'), 0o600)
}

// claudeProfiles is every Claude profile this machine names, the rotation's,
// ~/.claude, the Console login at ~/.claude-api and each ~/.claude-profiles
// directory, each once.
func claudeProfiles(getenv func(string) string) []string {
	candidates := filepath.SplitList(getenv(envClaudeConfigDirs))
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".claude"), filepath.Join(home, ".claude-api"))
		candidates = append(candidates, profileDirs(filepath.Join(home, claudeProfilesDir))...)
	}
	return distinctDirs(candidates)
}

// codexHomes is every Codex home this machine names, the rotation's, the
// ambient CODEX_HOME, ~/.codex and each ~/.codex-profiles directory, each once.
func codexHomes(getenv func(string) string) []string {
	candidates := append(config.CodexHomes(getenv), getenv("CODEX_HOME"))
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, filepath.Join(home, ".codex"))
		candidates = append(candidates, profileDirs(filepath.Join(home, ".codex-profiles"))...)
	}
	return distinctDirs(candidates)
}

// profileDirs is each directory under parent, sorted, none when it is absent.
func profileDirs(parent string) []string {
	entries, _ := os.ReadDir(parent)
	var dirs []string
	for _, e := range entries {
		if e.IsDir() {
			dirs = append(dirs, filepath.Join(parent, e.Name()))
		}
	}
	return dirs
}

func distinctDirs(candidates []string) []string {
	var dirs []string
	seen := map[string]bool{}
	for _, dir := range candidates {
		if dir != "" && !seen[filepath.Clean(dir)] {
			seen[filepath.Clean(dir)] = true
			dirs = append(dirs, dir)
		}
	}
	return dirs
}

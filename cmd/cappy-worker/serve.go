package main

import (
	"context"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
)

// newServeCmd runs the daemon: every surface this host can serve, in one
// process, until it is signalled.
//
// It is the composition root the surfaces have been waiting for. A surface
// under internal/surface is a driving adapter with no inbound edges — nothing
// imports it by law — so a surface, the task runner behind it and the
// endpoint routing beside it sat in this repository imported by each other
// and by lint fixtures, and by nothing that could start them.
//
// `serve` writes nothing to stdout. Its result is that it is still running, and
// the interaction contract puts diagnostics on stderr — which under launchd,
// and systemd alike is the log the operator actually reads.
func newServeCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "serve")
	cmd.Long = "Run cappy's daemon: every surface this host can serve, in one process.\n\n" +
		"The worker's API answers every board act and GET /v1/events on CAPPY_API_PORT, " +
		"defaulting to 17082, and writes, so it is off until a caller is configured: " +
		"CAPPY_API_OPERATOR on a loopback bind, or IAP's pool and audience on a host.\n\n" +
		"Slack answers @mario, and a direct message to it, by saving a shared task drafted from the " +
		"thread, over Socket Mode, while this worker holds the app's lock; it starts no agent, and " +
		"without CAPPY_SLACK_BOT_TOKEN and CAPPY_SLACK_APP_TOKEN it is one log line and off. " +
		"Whether this worker answers Slack is the board's chat badge.\n\n" +
		"The desk is not here: the hotkeys and " +
		"desktop notifications are `cappy watch`'s, reading this API and its event " +
		"stream, so a worker on a VM serves exactly what one on a laptop does.\n\n" +
		"Every minute it fires each saved task's schedule that is due, as `tasks schedule` " +
		"stored it, reading cron in this host's local time: the task's prompt is dispatched " +
		"as the API dispatches it, once however many windows passed while the daemon was down, " +
		"and a task forgotten since is said on the log and fires nothing.\n\n" +
		"The process defaults to the daemon profile — structured logs on stderr — " +
		"unless CAPPY_PROFILE says otherwise."

	// Declared rather than detected: see cli.ProfileFor. This is runtime.Daemon's
	// only producer, which is what makes the profile more than a two-valued
	// shadow of "is there a bucket".
	cmd.Annotations = map[string]string{cli.ProfileAnnotation: runtime.Daemon.String()}

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return serve(cmd.Context())
	}
	return cmd
}

// serve runs every surface this host can serve, in one process.
//
// It took the surface as an argument until 2026-09-15, and dispatched to
// exactly one. That shape said there were several interchangeable things to
// pick between; there were two, they are not alternatives, and an operator
// with a Launchpad on their desk was expected to run `serve telegram` in one
// place and `board` in another and keep both alive by hand. A daemon is one
// process, and this is it.
//
// **No surface is required**: a daemon whose Slack cannot start still serves
// the API, the schedules and the digest, and says once why Slack is off — on
// the log and in the state the board badges. It took Telegram's chat as
// required until the API could launch agents, and exited 4 without a bot
// token; the chat left once nothing waited on it.
//
// So `watch` takes no argument: one daemon starts Slack, the schedules and
// the worker's API, which is why the catalogue row names one capability
// and not three. The desk left for cappy, which is a client of this process.
// A test holds the supervisor templates to an installer that names them, because an argument that used to be required and is now exit 2
// is a restart loop under a supervisor nobody is watching.
func serve(ctx context.Context) error {
	// One watch per data root. A launch hosting the surfaces holds the lock
	// while it is open, and this waits for it rather than exiting into a
	// supervisor's restart loop; a data root that will not resolve is said
	// and served without: every surface that needs one says so as it starts.
	if dirs, err := agentRunDirs(); err != nil {
		slog.WarnContext(ctx, "serve: no watch lock without a data root", "err", err)
	} else {
		lock, err := waitWatchLock(ctx, dirs.dataDir)
		if err != nil {
			return err
		}
		defer lock.Release()
	}

	// Armed before any surface starts, because what it makes possible is a
	// property of being long-lived rather than of any surface: a daemon is
	// the only process that can be handed over, since it is the only one still
	// there when a newer binary arrives.
	stopHandover := armHandover(ctx)
	defer stopHandover()

	noteWaveNotices(ctx)
	return serveSurfaces(ctx)
}

// noteWaveNotices says once, as watch starts, that the loop's wave notices go
// nowhere the operator hears when the channel or the bot token posting to it
// does not resolve. chainNotifier says so only on the loop's log, per wave,
// which nobody reads; this is the log the operator does. Resolved is silence:
// whether Slack takes the post is learnt only by posting.
func noteWaveNotices(ctx context.Context) {
	var missing []string
	if _, err := secrets.Resolve(envSlackBotToken); err != nil {
		missing = append(missing, envSlackBotToken)
	}
	if _, err := secrets.Resolve(envSlackWaveChannel); err != nil {
		missing = append(missing, envSlackWaveChannel)
	}
	if len(missing) == 0 {
		return
	}
	slog.WarnContext(ctx, "serve: wave notices go nowhere; the loop log alone has them",
		"needs", strings.Join(missing, " and "))
}

// serveSurfaces is every surface, with no lock and no handover. The desk —
// the dictation hotkey and the notification centre — is cappy's, reading this process's API and its event stream, so a
// worker serves the same surfaces on a laptop and on a VM with no desk.
func serveSurfaces(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	// Every surface starts at once and none waits on another: one that
	// cannot start is said and off. This does not return while one is still
	// running, so it returns when ctx ends.
	//
	// events is the worker's API stream, which carries the run notices to
	// every desk.
	events := surfaceapi.NewBroker(eventsHeld)
	// state is whether this worker answers Slack, which the board badges.
	state := &chatState{}

	var wg sync.WaitGroup
	start := func(run func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			run(ctx)
		}()
	}
	// Scheduled tasks: a schedule is this machine's promise, and one that
	// cannot be kept is a log line.
	start(serveSchedules)
	// The task digest: composed here, only read by the board.
	start(serveDigest)
	start(func(ctx context.Context) { serveWorkerAPI(ctx, events, state) })
	// Slack, optional: a missing key is one line and nothing else stops.
	start(func(ctx context.Context) { serveSlack(ctx, state) })

	wg.Wait()
	return nil
}

// armHandover records this process's pid and replaces its own image with the
// installed binary when SIGHUP arrives — the signal `cappy-worker upgrade` sends from
// a terminal.
//
// A daemon that cannot arm this still serves. Losing the ability to upgrade
// without a restart is not a reason to refuse to run, and a crash loop here
// would be a far worse failure than the one it is reporting.
func armHandover(ctx context.Context) func() {
	svc, pidFile, err := upgradeService(ctx)
	if err != nil {
		slog.WarnContext(ctx, "serve: no self-upgrade in this process", "err", err)
		return func() {}
	}
	removePID, err := handover.WritePID(pidFile)
	if err != nil {
		slog.WarnContext(ctx, "serve: could not record the pid; `cappy-worker upgrade` will not find this process", "err", err)
		return func() {}
	}

	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case <-hup:
				slog.InfoContext(ctx, "serve: handing over", "binary", svc.Live)
				// Complete returns only when execve failed, which
				// leaves this process exactly as it was — still
				// serving the old binary, and still able to say so.
				if err := svc.Complete(os.Args); err != nil {
					slog.ErrorContext(ctx, "serve: handover failed; still running the previous binary", "err", err)
				}
			}
		}
	}()

	return func() {
		signal.Stop(hup)
		close(done)
		removePID()
	}
}

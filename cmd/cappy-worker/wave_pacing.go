package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	githubsource "github.com/morris-frank/cappy/internal/workspace/adapter/github"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// The loop's pacing state is read and written through `wave` and not through
// a verb of its own. It was five files `.claude/work-loop.sh` kept with cat
// and echo; the rules about them are internal/workloop/domain.Pacing's now,
// and every way they are touched by hand is one of the flags below. Flags rather
// than a row, for the reason --dry-run is one: "is the loop held" and "count
// this wave" are not operations anybody asks for separately — they are the
// state one wave is decided against, answered without running one.
//
// When a pass counts and when a hold's sleeper fires are the chain's, at
// internal/workloop/app's Chain; these flags remain for --budget, --boost and
// an operator asking by hand.

// pacingOptions is which of the pacing modes an invocation asked for. At most
// one is set; newWaveCmd refuses the rest as exit 2.
type pacingOptions struct {
	show   bool
	record string
	decide string
	boost  string
	cap    int
	hold   string
	reason string
}

func (o pacingOptions) any() bool {
	return o.show || o.record != "" || o.decide != "" || o.boost != "" || o.hold != ""
}

// pacingState is the loop's state on disk, in the shell's directory.
func pacingState() workloopadapter.PacingFiles {
	return workloopadapter.PacingFiles{Dir: loopLogDir()}
}

// launchPacing is `cappy launch`'s header boost button as the API's pacing row
// reaches it: each is one of the changes the flags below make, through the
// same pacingState().Update. The button's boost is the shortest a boost is
// for, at the default agents, which is `loop start batch --boost 1`; a longer
// one is typed.
type launchPacing struct{}

// pressBoostHours is how long the button's boost is for.
const pressBoostHours = 1

func (launchPacing) StartBoost(ctx context.Context) (tui.LoopPacing, error) {
	return writeLaunchPacing(ctx, func(p workloopdomain.Pacing) workloopdomain.Pacing { return p.Boost(time.Now(), pressBoostHours, 0) })
}

func (launchPacing) StopBoost(ctx context.Context) (tui.LoopPacing, error) {
	return writeLaunchPacing(ctx, workloopdomain.Pacing.Unboost)
}

func writeLaunchPacing(ctx context.Context, change func(workloopdomain.Pacing) workloopdomain.Pacing) (tui.LoopPacing, error) {
	state, err := pacingState().Update(ctx, change)
	if err != nil {
		return tui.LoopPacing{}, err
	}
	return loopPacingOf(state, time.Now()), nil
}

func runPacing(ctx context.Context, stdout io.Writer, asJSON bool, opts pacingOptions) error {
	now := time.Now()
	var decision *workloopdomain.Decision
	var change func(workloopdomain.Pacing) workloopdomain.Pacing
	switch {
	case opts.record == "started":
		change = func(p workloopdomain.Pacing) workloopdomain.Pacing { return p.Started(now) }
	case opts.record == "empty":
		change = workloopdomain.Pacing.Empty
	case opts.record != "":
		return cli.NewExitError(exitInvalidInvocation,
			fmt.Errorf("wave: --record takes started or empty, not %q", opts.record))
	case opts.decide != "":
		change = func(p workloopdomain.Pacing) workloopdomain.Pacing {
			d, after := p.Decide(now, opts.decide)
			decision = &d
			return after
		}
	case opts.boost == "off" || opts.boost == "0":
		change = workloopdomain.Pacing.Unboost
	case opts.boost != "":
		hours, err := strconv.Atoi(opts.boost)
		if err != nil || hours < 0 {
			return cli.NewExitError(exitInvalidInvocation,
				fmt.Errorf("wave: --boost takes whole hours or off, not %q", opts.boost))
		}
		change = func(p workloopdomain.Pacing) workloopdomain.Pacing { return p.Boost(now, hours, opts.cap) }
	case opts.hold == "off" || opts.hold == "0":
		change = workloopdomain.Pacing.Lift
	case opts.hold != "":
		minutes, err := strconv.Atoi(opts.hold)
		if err != nil || minutes < 0 {
			return cli.NewExitError(exitInvalidInvocation,
				fmt.Errorf("wave: --hold takes whole minutes or off, not %q", opts.hold))
		}
		change = func(p workloopdomain.Pacing) workloopdomain.Pacing {
			return p.OperatorHold(now, time.Duration(minutes)*time.Minute, opts.reason)
		}
	}

	// --pacing alone reads and writes nothing, not even the directory.
	var state workloopdomain.Pacing
	var err error
	if change == nil {
		state, err = pacingState().Read(ctx)
	} else {
		state, err = pacingState().Update(ctx, change)
	}
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, err)
	}
	result := pacingPayloadOf(state, decision, now)
	if asJSON {
		return result.result().WriteJSON(stdout)
	}
	out, palette := theme.NewWriter(stdout), theme.Default(theme.AppearanceFrom(ctx))
	cli.Writef(out, "%s\n", palette.Heading.Render(result.summary()))
	cli.Writef(out, "%s\n", palette.Muted.Render(fmt.Sprintf(
		"%d wave(s) today, %d empty pass(es) in a row", result.WavesToday, result.EmptyWaves)))
	return nil
}

// pacingResult is the envelope, every field a scalar number or one word. A duration is whole minutes rounded up, which is what the shell
// printed: a hold with forty seconds left is still a hold.
type pacingResult struct {
	WavesToday  int `json:"wavesToday"`
	EmptyWaves  int `json:"emptyWaves"`
	HeldMinutes int `json:"heldMinutes"`
	// HoldReason is why the governing hold was written, absent with none.
	HoldReason            string `json:"holdReason,omitempty"`
	Gate                  string `json:"gate"`
	BoostMinutesRemaining int    `json:"boostMinutesRemaining"`
	// Ceiling is the --cap a live boost asks a wave for, and 0 with none.
	Ceiling int `json:"ceiling"`
	// Action and HoldMinutes answer --decide, and are absent otherwise.
	Action      string `json:"action,omitempty"`
	HoldMinutes int    `json:"holdMinutes,omitempty"`
	Boosted     bool   `json:"boostedOverHold,omitempty"`
}

func pacingPayloadOf(p workloopdomain.Pacing, decision *workloopdomain.Decision, now time.Time) pacingResult {
	gate := p.GateAt(now)
	result := pacingResult{
		WavesToday:            p.WavesToday(now),
		EmptyWaves:            p.EmptyWaves,
		HeldMinutes:           minutesUp(gate.Held),
		Gate:                  gate.Reason,
		BoostMinutesRemaining: minutesUp(p.BoostLeft(now)),
		Ceiling:               p.BoostAgents(now),
	}
	if gate.Held > 0 {
		result.HoldReason = p.HoldReason
	}
	if decision != nil {
		result.Action = string(decision.Action)
		result.HoldMinutes = minutesUp(decision.For)
		result.Boosted = decision.Boosted
	}
	return result
}

func minutesUp(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int((d + time.Minute - 1) / time.Minute)
}

func (r pacingResult) summary() string {
	switch {
	case r.Action == string(workloopdomain.Hold):
		return fmt.Sprintf("hold for %dm", r.HoldMinutes)
	case r.Boosted:
		return "continue: boosted, so the chain takes a hold"
	case r.Action != "":
		return r.Action
	case r.HeldMinutes > 0:
		return fmt.Sprintf("held for %dm more: %s", r.HeldMinutes, r.Gate)
	case r.BoostMinutesRemaining > 0:
		return fmt.Sprintf("boosted for %dm at cap %d", r.BoostMinutesRemaining, r.Ceiling)
	default:
		return "open: " + r.Gate
	}
}

func (r pacingResult) result() console.Result {
	return console.Result{Operation: "loop-start-batch", Status: console.StatusOK, Summary: r.summary(), Data: r}
}

// runBudget prints the facts the integrator paces from, one key=value a line
// (.claude/agents/work-integrator.md reads them). It decides nothing, and a
// reading that failed is said rather than zeroed: an unreadable burn and an
// idle one must not pace the same.
func runBudget(ctx context.Context, stdout io.Writer, opts waveOptions) error {
	var b strings.Builder
	if burn := burnPayload(burnRows(ctx, os.Getenv)); burn == nil {
		b.WriteString("budget=unavailable\n")
	} else {
		fmt.Fprintf(&b, "burn_1h_units=%d\nburn_5h_units=%d\nburn_5h_median_units=%d\nburn_5h_vs_median=%g\n",
			burn.LastHourUnits, burn.LastFiveHoursUnits, burn.MedianFiveHourUnits, burn.FiveHourVsMedian)
	}

	switch live, _, err := (workloopadapter.WaveFiles{Dir: loopLogDir()}).Live(ctx); {
	case err != nil:
		b.WriteString("live_agents=unknown\n")
	case live:
		b.WriteString("live_agents=1\n")
	default:
		b.WriteString("live_agents=0\n")
	}

	now := time.Now()
	if state, err := pacingState().Read(ctx); err != nil {
		b.WriteString("pacing=unavailable\n")
	} else {
		p := pacingPayloadOf(state, nil, now)
		fmt.Fprintf(&b, "waves_today=%d\nempty_waves_running=%d\nboost_minutes_remaining=%d\n",
			p.WavesToday, p.EmptyWaves, p.BoostMinutesRemaining)
	}
	fmt.Fprintf(&b, "hour_local=%02d\n", now.Hour())

	// The cap a wave would run at, read off the wave's own dry run so the
	// number reported and the number used are one fact.
	launchCap := "unknown"
	if service, _, _, err := prepareWave(ctx, opts); err == nil {
		if wave, err := service.Run(ctx, true); err == nil {
			launchCap = strconv.Itoa(wave.Capacity.Agents)
		}
	}
	fmt.Fprintf(&b, "launch_cap=%s\n", launchCap)
	fmt.Fprintf(&b, "open_prs=%s\n", openPullRequestCount(ctx, opts.project))

	_, err := io.WriteString(stdout, b.String())
	return err
}

// openPullRequestCount is how many pull requests are open on project's
// origin, or "unknown" where GitHub could not be asked.
func openPullRequestCount(ctx context.Context, project string) string {
	dir, err := filepath.Abs(project)
	if err != nil {
		return "unknown"
	}
	remote := gogit.Origin(dir)
	if remote == nil {
		return "unknown"
	}
	found, err := githubsource.New(githubToken()).PullRequests(ctx, []workspacedomain.Remote{*remote})
	if err != nil {
		return "unknown"
	}
	open := 0
	for _, prs := range found {
		for _, pr := range prs {
			if pr.State == workspacedomain.PROpen {
				open++
			}
		}
	}
	return strconv.Itoa(open)
}

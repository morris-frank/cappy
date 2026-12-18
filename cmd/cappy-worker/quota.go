package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	agentrunadapter "github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/adapter/secretstore"
	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// What a launch would be paid for: the rotation and how fast it is being
// spent. The priced endpoint board below it was deleted on 2026-10-04 with the
// CodexBar telemetry that was its only source; no launch ever chose by it.

func newQuotaCmd() *cobra.Command {
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceWorker, "cappy-worker", "account-show")
	cmd.Long = "Show what a launch would be paid for, from both ends.\n\n" +
		"The rotation: one entry per account the profile directories in " +
		"CAPPY_CLAUDE_CONFIG_DIRS are logged in as, measured live with each one's own login " +
		"(refreshed when expired, never the active account's) — " +
		"the same reading a launch picks on — in the order a launch would take them, " +
		"config.toml's [rotation] pins applied, each measured with its age or " +
		"unmeasured with the reason; each codex home in CAPPY_CODEX_HOMES (or " +
		"CAPPY_CODEX_HOME) last, ordered the same way, measured " +
		"from its own rollouts with the age of the turn that stated it. Stored tokens no entry names are " +
		"listed as orphaned. Then this machine's burn. " +
		"This is chat's /quota; `cappy launch` is the other board, the one about " +
		"repositories, on the desk."
	cmd.Flags().BoolVar(&asJSON, "json", false, "write the board as one console result object")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return quota(cmd.Context(), cmd.OutOrStdout(), asJSON)
	}
	return cmd
}

func quota(ctx context.Context, stdout io.Writer, asJSON bool) error {
	readings, err := readQuota(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return quotaResultOf(readings.subscriptions, readings.orphaned, readings.burn).result().WriteJSON(stdout)
	}
	readings.render(theme.NewWriter(stdout), cliLines(ctx, stdout))
	return nil
}

// quotaReadings is one read of every block the board draws. The command and
// the launch's quota tab both take it from readQuota and draw it with render,
// so the verb and the tab cannot describe one reading two ways.
type quotaReadings struct {
	subscriptions []subscriptionQuota
	orphaned      []string
	burn          burnReading
}

func readQuota(ctx context.Context) (quotaReadings, error) {
	readings, err := readSubscriptions(ctx, subscriptionQuotaRows)
	if err != nil {
		return readings, err
	}
	readings.burn = burnRows(ctx, os.Getenv)
	return readings, nil
}

// heldQuota is readQuota over a burn and a rotation the caller already read.
func heldQuota(burn burnReading, rows func(context.Context) []subscriptionQuota) func(context.Context) (quotaReadings, error) {
	return func(ctx context.Context) (quotaReadings, error) {
		readings, err := readSubscriptions(ctx, rows)
		readings.burn = burn
		return readings, err
	}
}

// readSubscriptions is readQuota's every block but the burn, the rotation read
// by read.
func readSubscriptions(ctx context.Context, read func(context.Context) []subscriptionQuota) (quotaReadings, error) {
	if _, err := agentRunDirs(); err != nil {
		return quotaReadings{}, cli.NewExitError(exitDependencyUnavailable, err)
	}
	if _, err := config.LoadFromDataDir(); err != nil {
		return quotaReadings{}, err
	}
	rows := read(ctx)
	return quotaReadings{subscriptions: rows, orphaned: orphanedNames(ctx, rows)}, nil
}

func (q quotaReadings) render(out io.Writer, c theme.Components) {
	renderSubscriptions(out, c, q.subscriptions, q.orphaned)
	renderBurn(out, c, q.burn)
}

// boardQuota is the launch's quota tab: the command's own readings, drawn by
// its own rendering into what the tab places. The tab reads it only while it
// shows, because every read asks the usage endpoint once per account.
type boardQuota struct {
	read func(context.Context) (quotaReadings, error)
}

func (b boardQuota) QuotaBoard(ctx context.Context) (string, error) {
	readings, err := b.read(ctx)
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	readings.render(&out, cliLines(ctx, &out))
	return out.String(), nil
}

// subscriptionQuota is one rotation entry and what measured it — or why
// nothing did.
//
// The reason is carried rather than dropped because "nothing left" and
// "nothing read" must not render the same, and here the difference is
// load-bearing in both directions, because the rotation uses an unmeasured entry and skips an
// unavailable one.
type subscriptionQuota struct {
	Name    string
	Account string
	Quota   agentrundomain.Quota
	// Err is why the entry is unmeasured, nil where it was measured.
	Err error
	// Refused is why the entry takes no launch — no seat, a spend limit, a
	// spent window, excluded — and is zero where it is usable.
	Refused agentrundomain.Unavailable
	// Pin is where config.toml's [rotation] places a usable entry.
	Pin string
	// Age is how old the reading was when the rows were read.
	Age time.Duration
	// Stale is a reading that is not this process's own fresh one
	// (agentrundomain.Quota.Fresh), drawn with its age and Quota.Source.
	Stale bool
	// Agent is "codex" for the codex home, "" for a Claude account.
	Agent string
	// Owner is set on a stored token's row, room for its owner alone.
	Owner string
	// Holder is whose seat the row is (agentrundomain.Holders), empty where
	// nobody can tell.
	Holder string
}

// out is whether the rotation skips this entry.
func (r subscriptionQuota) out() bool { return r.Refused.Reason != "" }

// codexQuotas is this process's one codex quota reader, kept so a long-lived
// one — the watch, asked for the board every few seconds — reparses only the
// rollouts that moved; a short-lived command reads once either way.
var codexQuotas = agentrunadapter.NewCodexRollouts()

// subscriptionQuotaRows reads the rotation, measured, in the order a launch
// would take it: usable most headroom first, then the skipped.
//
// A var for agentService's reason: it is the seam a test replaces to reach
// the wave's reading of these rows without the usage endpoint.
var subscriptionQuotaRows = func(ctx context.Context) []subscriptionQuota {
	var marks agentrun.UnavailableStore
	if dirs, err := agentRunDirs(); err == nil {
		marks = unavailableStore(dirs.dataDir)
	}
	// A config.toml that cannot be read pins nothing here: every caller that
	// draws these rows has already refused it or launches through
	// agentService, which does.
	cfg, _ := config.LoadFromDataDir()
	now := time.Now()
	entries := agentrun.ReadRotation(ctx, os.Getenv, agentrunadapter.ClaudeProfile{}, ownerTokens(os.Getenv), claudeUsage(ctx), codexQuotas, marks, rotationPins(cfg), now)
	return rotationQuotaRows(agentrundomain.Holders(cfg.Rotation.Owners).Apply(entries), now)
}

// rotationPins is config.toml's [rotation] as the rotation reads it.
func rotationPins(cfg config.Config) agentrundomain.Pins {
	return agentrundomain.Pins{First: cfg.Rotation.First, Last: cfg.Rotation.Last, Exclude: cfg.Rotation.Exclude}
}

func rotationQuotaRows(entries []agentrundomain.Entry, now time.Time) []subscriptionQuota {
	usable, skipped := agentrundomain.Order(entries, now)
	rows := make([]subscriptionQuota, 0, len(entries))
	for _, e := range append(usable, skipped...) {
		row := subscriptionQuota{Name: e.Name, Account: e.Account, Quota: e.Quota, Pin: e.Pin, Age: now.Sub(e.Quota.ReadAt), Agent: e.Agent, Owner: e.Owner, Holder: e.Holder}
		row.Refused, _ = e.Unavailability(now)
		row.Stale = e.Measured() && !e.Quota.Fresh(now)
		if !e.Measured() {
			row.Err = errors.New(e.Unmeasured)
		}
		rows = append(rows, row)
	}
	return rows
}

// orphanedNames is the stored-token slots no entry names. A store that could
// not be opened is none: this is a board, and failing it over a directory that
// does not exist would cost the other blocks as well.
func orphanedNames(ctx context.Context, rows []subscriptionQuota) []string {
	store, err := secretstore.Default()
	if err != nil {
		return nil
	}
	names, err := store.Names(ctx)
	if err != nil {
		return nil
	}
	var orphaned []string
	for _, name := range names {
		if !slices.ContainsFunc(rows, func(r subscriptionQuota) bool { return r.Name == name }) {
			orphaned = append(orphaned, name)
		}
	}
	return orphaned
}

// ownerUnknown is the detail an entry with no holder carries: no desk's quota
// card draws it, so the operator is told here, where they read the rotation.
const ownerUnknown = "owner unknown: name it in [rotation.owners]"

// rotationLine is one entry as every surface words it: `cappy-worker account show` and
// the quota tab style it, chat sets it in a <pre>, and the words are chosen
// here once. Each line fits fifty columns for a real account's name, so a
// narrow terminal and a phone draw one entry the same way.
type rotationLine struct {
	Name string
	// Remaining and Read are the meter: Read false is a row of dots.
	Remaining float64
	Read      bool
	// State is the short answer beside the meter, naming the window it is
	// where measured, Warn where it is not room.
	State string
	Warn  bool
	// Detail is the indented lines under the name.
	Detail []string
}

func rotationLines(rows []subscriptionQuota) []rotationLine {
	lines := make([]rotationLine, 0, len(rows))
	for _, row := range rows {
		line := rotationLine{Name: row.Name, Read: row.Err == nil, Remaining: agentrundomain.Headroom(row.Quota)}
		// A codex home states no account, and its reading is its last turn's.
		first, stated := row.Account, " · fetched "
		if row.Agent != "" {
			first, stated = row.Agent, " · last turn "
		}
		ago := agentrundomain.Ago(row.Age) + " ago"
		switch {
		case row.Err == nil && row.Agent == "" && row.Stale && row.Quota.Source != "":
			first = strings.TrimPrefix(first+" · read "+ago+", from the "+row.Quota.Source, " · ")
		case row.Err == nil && row.Agent == "" && row.Stale:
			first = strings.TrimPrefix(first+" · read "+ago+", stale", " · ")
		case row.Err == nil:
			first = strings.TrimPrefix(first+stated+ago, " · ")
		}
		if first != "" {
			line.Detail = append(line.Detail, first)
		}
		switch {
		case row.out():
			line.State, line.Warn = row.Refused.Word(), true
			if row.Refused.Reason != agentrundomain.ReasonExcluded {
				line.Remaining = 0
			}
		case row.Err != nil:
			line.State, line.Warn = "unmeasured", true
			line.Detail = append(line.Detail, row.Err.Error())
		default:
			// The meter is the fuller window's, so the state names which.
			worst, _ := row.Quota.Constraining()
			line.State = fmt.Sprintf("%.0f%% left of %s", line.Remaining*100, windowName(worst))
		}
		if row.Err == nil {
			line.Detail = append(line.Detail, readingDetail(row)...)
		}
		switch {
		case row.Refused.Reason == agentrundomain.ReasonExcluded:
			line.Detail = append(line.Detail, "left out in config.toml")
		case row.out() && row.Refused.Until.IsZero():
			line.Detail = append(line.Detail, "until the limit changes")
		case row.out():
			line.Detail = append(line.Detail, "rests until "+row.Refused.Until.Local().Format("Mon 15:04"))
		case row.Pin != "":
			line.Detail = append(line.Detail, "pinned "+row.Pin+" in config.toml")
		}
		if row.Holder == "" {
			line.Detail = append(line.Detail, ownerUnknown)
		}
		lines = append(lines, line)
	}
	return lines
}

// readingDetail is a measured row's reading in words: how much of each window
// is used, when one refills, and the spend against its limit where there is one.
func readingDetail(row subscriptionQuota) []string {
	five, seven := chatWindows(row.Quota)
	detail := []string{fmt.Sprintf("used 5h %s, 7d %s", usedOf(five), usedOf(seven))}
	// A measured row's age is from its reading to now, so this is now.
	now := row.Quota.ReadAt.Add(row.Age)
	if five.ResetsAt.After(now) || seven.ResetsAt.After(now) {
		detail = append(detail, fmt.Sprintf("resets 5h in %s, 7d in %s", resetOf(five, now), resetOf(seven, now)))
	}
	if s := row.Quota.Spend; s.Limit > 0 {
		detail = append(detail, strings.TrimSpace(fmt.Sprintf("spend %.2f of %.2f %s", s.Used, s.Limit, s.Currency)))
	}
	return detail
}

// windowName is a window as the detail lines name it: 5h, 7d with the model
// a weekly one constrains, or the vendor's own key for one cappy cannot name.
func windowName(w agentrundomain.QuotaWindow) string {
	switch w.Kind {
	case agentrundomain.QuotaSession:
		return "5h"
	case agentrundomain.QuotaWeekly:
		return strings.TrimSpace("7d " + w.Model)
	}
	return w.Name
}

// resetOf is how long until a window refills, "-" where it stated no time.
func resetOf(r windowReading, now time.Time) string {
	if !r.Known || !r.ResetsAt.After(now) {
		return "-"
	}
	return agentrundomain.Ago(r.ResetsAt.Sub(now))
}

func usedOf(r windowReading) string {
	if !r.Known {
		return "-"
	}
	return fmt.Sprintf("%.0f%%", r.Used*100)
}

// renderSubscriptions draws the rotation block above the burn. An
// empty rotation says what a launch runs under instead, because an operator
// who configured nothing is not missing a reading.
func renderSubscriptions(out io.Writer, c theme.Components, rows []subscriptionQuota, orphaned []string) {
	cli.Writef(out, "%s\n", c.Heading("rotation"))
	if len(rows) == 0 {
		cli.Writef(out, "%s\n%s\n", c.Muted("no profile directory in "+agentrun.EnvClaudeCredentials),
			c.Muted("a launch runs under the ambient login"))
	}
	lines := rotationLines(rows)
	records := make([][]theme.Cell, len(lines))
	for i, line := range lines {
		state := theme.Cell{Text: line.State}
		if line.Warn {
			state.Tone = theme.CellWarning
		}
		records[i] = []theme.Cell{{Text: line.Name}, meterCell(c, line.Remaining, line.Read), state}
	}
	for i, record := range c.Records(records, false) {
		cli.Writef(out, "%s\n", record)
		for _, detail := range lines[i].Detail {
			cli.Writef(out, "%s\n", c.Muted("  "+detail))
		}
	}
	if len(orphaned) > 0 {
		cli.Writef(out, "%s\n", c.Tone(theme.StatusWarning, "orphaned stored tokens, read by nothing:"))
		for _, name := range orphaned {
			cli.Writef(out, "  %s\n", name)
		}
	}
	cli.Writef(out, "\n")
}

// meterCell is remaining quota as theme's one meter, in cappy-worker's seed,
// which a share nothing read draws as unread rather than as empty.
func meterCell(c theme.Components, remaining float64, read bool) theme.Cell {
	return theme.Cell{Text: theme.MeterText(remaining, read), View: c.Meter(remaining, read).View}
}

// quotaResultVersion versions the payload under the console envelope. The
// envelope versions itself; this is about the object below it. 2 made the
// subscriptions the rotation and removed the configured-only half; 3 removed
// the priced endpoint board's `endpoints`.
const quotaResultVersion = 3

// quotaResult is what `--json` writes: every block of the board, in one
// object, because a consumer reading half a board would have to guess at the
// rest.
//
// It is the terminal's own payload shape and not routing's or agentrun's:
// mapping into it here is what stops a display type from becoming a contract
// either of those contexts has to keep.
type quotaResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Subscriptions is the rotation, in the order a launch takes it.
	Subscriptions []quotaSubscription `json:"subscriptions"`
	// Orphaned is the stored-token slots no entry names.
	Orphaned []string `json:"orphaned"`
	// Burn is how fast this machine has been spending, counted out of the
	// agent CLI's own transcripts. Absent where nothing could be read — see
	// quotaBurn.
	Burn *quotaBurn `json:"burn,omitempty"`
	// CodexBurn is the codex home's, never summed into Burn; absent where
	// no codex home is configured or its rollouts could not be read.
	CodexBurn *quotaBurn `json:"codexBurn,omitempty"`
}

type quotaSubscription struct {
	Name    string `json:"name"`
	Account string `json:"account,omitempty"`
	// Agent is "codex" for the codex home, absent for a Claude account.
	Agent string `json:"agent,omitempty"`
	// Read is whether a reading stands behind the entry. It is a
	// field of its own rather than an absent Remaining, because the rotation's
	// rule turns on exactly this bit: an unmeasured entry is used.
	Read bool `json:"read"`
	// Stale is a reading that is not this worker's own fresh one, and
	// Source who took it, absent for this worker's own.
	Stale      bool          `json:"stale,omitempty"`
	Source     string        `json:"source,omitempty"`
	Unmeasured string        `json:"unmeasured,omitempty"`
	FetchedAt  string        `json:"fetchedAt,omitempty"`
	Remaining  float64       `json:"remaining"`
	Spent      bool          `json:"spent"`
	SpentUntil string        `json:"spentUntil,omitempty"`
	Windows    []quotaWindow `json:"windows,omitempty"`
	Spend      *quotaSpend   `json:"spend,omitempty"`
	// Unavailable is why the rotation skips the entry; Until is absent where
	// it lifts when somebody changes something rather than at a time.
	Unavailable *quotaUnavailable `json:"unavailable,omitempty"`
	// Pin is "first" or "last" where config.toml's [rotation] places it.
	Pin string `json:"pin,omitempty"`
}

type quotaSpend struct {
	Used     float64 `json:"used"`
	Limit    float64 `json:"limit"`
	Currency string  `json:"currency,omitempty"`
}

type quotaUnavailable struct {
	Reason string `json:"reason"`
	Until  string `json:"until,omitempty"`
}
type quotaWindow struct {
	Name        string  `json:"name"`
	Kind        string  `json:"kind"`
	Model       string  `json:"model,omitempty"`
	Utilization float64 `json:"utilization"`
	ResetsAt    string  `json:"resetsAt,omitempty"`
}

// quotaResultOf maps the board onto the payload. No list is ever nil: a
// consumer reading `subscriptions` for a cappy with no rotation must find an
// empty list rather than null.
func quotaResultOf(rows []subscriptionQuota, orphaned []string, burn burnReading) quotaResult {
	result := quotaResult{
		SchemaVersion: quotaResultVersion,
		Burn:          burnPayload(burn),
		CodexBurn:     codexBurnPayload(burn),
		Subscriptions: make([]quotaSubscription, 0, len(rows)),
		Orphaned:      append([]string{}, orphaned...),
	}
	for _, row := range rows {
		read := row.Err == nil && row.Quota.Known()
		sub := quotaSubscription{Name: row.Name, Account: row.Account, Agent: row.Agent, Read: read, Pin: row.Pin}
		if row.out() {
			sub.Unavailable = &quotaUnavailable{Reason: row.Refused.Reason, Until: stamp(row.Refused.Until)}
		}
		if row.Err != nil {
			sub.Unmeasured = row.Err.Error()
		}
		if read {
			sub.FetchedAt = row.Quota.ReadAt.UTC().Format(time.RFC3339)
			sub.Stale, sub.Source = row.Stale, row.Quota.Source
			sub.Remaining = agentrundomain.Headroom(row.Quota)
			sub.Spent = row.Quota.Spent()
			sub.SpentUntil = stamp(row.Quota.SpentUntil())
			for _, w := range row.Quota.Windows {
				sub.Windows = append(sub.Windows, quotaWindow{Name: w.Name, Kind: string(w.Kind), Model: w.Model, Utilization: w.Utilization, ResetsAt: stamp(w.ResetsAt)})
			}
			if s := row.Quota.Spend; s.Limit > 0 || s.Used > 0 {
				sub.Spend = &quotaSpend{Used: s.Used, Limit: s.Limit, Currency: s.Currency}
			}
		}
		result.Subscriptions = append(result.Subscriptions, sub)
	}
	return result
}

// stamp is a time as the payload writes one, absent where it is zero: a
// reset nobody stated is no time, not the year one.
func stamp(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// result wraps the payload in the console envelope.
//
// It is partial when an entry could not be measured: the board was drawn and
// every other row is true, which is what partial means — and an operator who
// cannot see one account's quota is looking at a board that is quietly less
// complete than it appears.
func (q quotaResult) result() console.Result {
	status := console.StatusOK
	unread := 0
	for _, sub := range q.Subscriptions {
		if !sub.Read {
			unread++
		}
	}
	if unread > 0 {
		status = console.StatusPartial
	}
	return console.Result{
		Operation: "account-show",
		Status:    status,
		Summary:   q.summary(unread),
		Data:      q,
	}
}

func (q quotaResult) summary(unread int) string {
	summary := fmt.Sprintf("%d rotation entries", len(q.Subscriptions))
	if unread > 0 {
		summary += fmt.Sprintf("; %d entries unmeasured", unread)
	}
	if len(q.Orphaned) > 0 {
		summary += fmt.Sprintf("; %d orphaned stored tokens", len(q.Orphaned))
	}
	return summary
}

// windowReading is one window of an entry's reading. Known false is no
// reading, which is never drawn as an empty window.
type windowReading struct {
	Known    bool
	Used     float64 // 0..1 of the window spent; above 1 is carried, not clamped
	ResetsAt time.Time
}

// chatWindows is the session window as the five-hour reading and the fullest
// weekly window — a per-model one included — as the seven-day one.
func chatWindows(q agentrundomain.Quota) (fiveHour, sevenDay windowReading) {
	for _, w := range q.Windows {
		reading := windowReading{Known: true, Used: w.Utilization, ResetsAt: w.ResetsAt}
		switch w.Kind {
		case agentrundomain.QuotaSession:
			fiveHour = reading
		case agentrundomain.QuotaWeekly:
			if !sevenDay.Known || w.Utilization > sevenDay.Used {
				sevenDay = reading
			}
		}
	}
	return fiveHour, sevenDay
}

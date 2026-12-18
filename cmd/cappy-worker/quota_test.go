package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

func readingOf(utilization float64, resets time.Time) agentrundomain.Quota {
	return agentrundomain.Quota{Windows: []agentrundomain.QuotaWindow{
		{Name: "five_hour", Kind: agentrundomain.QuotaSession, Utilization: utilization, ResetsAt: resets},
	}}
}

// An unmeasured entry and a spent one must not draw the same, because the
// rotation does the opposite thing with each: it uses the first and skips the
// second.
func TestNoReadingIsNotDrawnAsNoQuota(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	spent := readingOf(1, now.Add(time.Hour))
	spent.ReadAt = now
	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), rotationQuotaRows([]agentrundomain.Entry{
		{Name: "business", Account: "b@x", Quota: spent},
		{Name: "personal", Account: "p@x", Unmeasured: "no profile measured this account"},
	}, now), nil)

	unread, skipped := block(out.String(), "personal"), block(out.String(), "business")
	if !strings.Contains(skipped, "spent") || !strings.Contains(skipped, "rests until") {
		t.Errorf("the spent entry reads %q", skipped)
	}
	if !strings.Contains(unread, "unmeasured\n  p@x\n  no profile measured this account") || strings.Contains(unread, "%") {
		t.Errorf("the unmeasured entry reads %q; it must say why rather than show a number", unread)
	}
	if strings.Contains(skipped, "···") == strings.Contains(unread, "···") {
		t.Errorf("the two bars are drawn the same:\n%s\n%s", skipped, unread)
	}
}

func TestAnEntryThatCouldNotBeMeasuredMakesTheResultPartial(t *testing.T) {
	result := quotaResultOf([]subscriptionQuota{
		{Name: "business", Quota: readingOf(0.4, time.Time{})},
		{Name: "personal", Err: errors.New("agentrun: usage source not consulted: none wired")},
	}, nil, burnReading{}).result()

	if result.Operation != "account-show" {
		t.Errorf("operation = %q, want the catalogue name", result.Operation)
	}
	if result.Status != console.StatusPartial {
		t.Errorf("status = %q, want partial — a board missing an account is quietly incomplete", result.Status)
	}
	if !strings.Contains(result.Summary, "unmeasured") {
		t.Errorf("summary = %q, want it to name the gap", result.Summary)
	}

	var out bytes.Buffer
	if err := result.WriteJSON(&out); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	var envelope struct {
		Data struct {
			Subscriptions []struct {
				Name       string  `json:"name"`
				Read       bool    `json:"read"`
				Rem        float64 `json:"remaining"`
				Unmeasured string  `json:"unmeasured"`
			} `json:"subscriptions"`
			Orphaned []string `json:"orphaned"`
		} `json:"data"`
	}
	if err := json.Unmarshal(out.Bytes(), &envelope); err != nil {
		t.Fatalf("the envelope is not readable: %v\n%s", err, out.String())
	}
	if len(envelope.Data.Subscriptions) != 2 {
		t.Fatalf("payload = %+v, want both entries", envelope.Data)
	}
	if got := envelope.Data.Subscriptions[1]; got.Read || got.Rem != 0 || !strings.Contains(got.Unmeasured, "not consulted") {
		t.Errorf("the unmeasured entry is %+v; `read` is the bit a consumer decides on, and the reason travels", got)
	}
	if envelope.Data.Orphaned == nil {
		t.Error("a list is null; a consumer must find a list")
	}
}

func TestACleanBoardIsWhole(t *testing.T) {
	reading := readingOf(0.25, time.Date(2026, 9, 18, 14, 0, 0, 0, time.UTC))
	reading.ReadAt = time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)
	reading.Spend = agentrundomain.Spend{Used: 4.01, Limit: 125, Currency: "EUR"}
	result := quotaResultOf(
		[]subscriptionQuota{{Name: "business", Account: "b@x", Quota: reading}},
		nil,
		burnReading{},
	).result()

	if result.Status != console.StatusOK {
		t.Errorf("status = %q, want ok", result.Status)
	}
	payload, ok := result.Data.(quotaResult)
	if !ok {
		t.Fatalf("payload type = %T", result.Data)
	}
	got := payload.Subscriptions[0]
	if !got.Read || got.Remaining != 0.75 || got.Spent || got.FetchedAt != "2026-09-18T09:00:00Z" || got.Spend == nil || got.Spend.Limit != 125 {
		t.Errorf("subscription = %+v, want a reading with three quarters left, its spend and when it was fetched", got)
	}
}

// An operator who configured no rotation is not missing a reading: the block
// says what a launch runs under instead, and the result is whole.
func TestAnEmptyRotationSaysWhatALaunchRunsUnder(t *testing.T) {
	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), nil, nil)
	if !strings.Contains(out.String(), "ambient login") || strings.Contains(out.String(), "%") {
		t.Errorf("drew %q, want the ambient login named and no meter", out.String())
	}
	if got := quotaResultOf(nil, nil, burnReading{}).result(); got.Status != console.StatusOK {
		t.Errorf("status = %q, want ok", got.Status)
	}
}

// Stored tokens no entry names are listed as orphaned, never drawn as
// subscriptions.
func TestOrphanedTokensAreNotSubscriptions(t *testing.T) {
	var out bytes.Buffer
	rows := []subscriptionQuota{{Name: "mara", Account: "mara@acme.example", Err: errors.New("x")}}
	renderSubscriptions(&out, workerLines(), rows, []string{"fraser", "team-default-claude-max-5x"})
	drawn := ansi.Strip(out.String())
	if !strings.Contains(drawn, "orphaned stored tokens, read by nothing:\n  fraser\n  team-default-claude-max-5x\n") ||
		strings.Contains(block(drawn, "mara"), "fraser") {
		t.Fatalf("drew %q, want one entry and each orphaned slot named once", drawn)
	}
	result := quotaResultOf(rows, []string{"fraser"}, burnReading{})
	if len(result.Subscriptions) != 1 || len(result.Orphaned) != 1 {
		t.Fatalf("payload = %+v", result)
	}
}

// The launch's quota tab draws the same readings through its port, and fits
// the terminal it is read on.
func TestTheQuotaTabDrawsTheRotation(t *testing.T) {
	tab := boardQuota{read: func(context.Context) (quotaReadings, error) {
		return quotaReadings{
			subscriptions: []subscriptionQuota{{Name: "milo", Account: "milo@acme.example", Err: errors.New("no profile measured this account")}},
			burn:          burnReading{Err: errors.New("no transcripts")},
		}, nil
	}}
	for _, width := range []int{50, 60, 80} {
		m := tui.New(tui.NewRemote(func(context.Context) (tui.Snapshot, error) { return tui.Snapshot{}, nil }, 0), tui.WithSize(width, 40), tui.WithQuota(tab))
		for _, step := range []tea.Msg{tea.KeyPressMsg{Code: '6', Text: "6"}} {
			_, cmd := m.Update(step)
			if cmd != nil {
				m.Update(cmd())
			}
		}
		drawn := m.Render()
		if !strings.Contains(drawn, "milo") {
			t.Fatalf("the quota tab did not draw the board:\n%s", drawn)
		}
		for _, line := range strings.Split(strings.TrimRight(drawn, "\n"), "\n") {
			if got := ansi.StringWidth(line); got > width {
				t.Errorf("at %d columns a quota tab line is %d wide: %q", width, got, line)
			}
		}
	}
}

// The launch's quota tab is the command's own board, read through the same
// readings and drawn by the same rendering.
func TestTheQuotaTabIsWhatQuotaPrints(t *testing.T) {
	readings := quotaReadings{
		subscriptions: []subscriptionQuota{{Name: "business", Quota: readingOf(0.4, time.Time{})}},
		burn:          burnReading{Err: errors.New("no transcripts")},
	}
	var printed bytes.Buffer
	readings.render(&printed, workerLines())

	answered, err := boardQuota{read: func(context.Context) (quotaReadings, error) { return readings, nil }}.QuotaBoard(context.Background())
	if err != nil {
		t.Fatalf("QuotaBoard: %v", err)
	}
	if answered != printed.String() {
		t.Errorf("the tab answers\n%s\nwhere quota prints\n%s", answered, printed.String())
	}
	if !strings.Contains(answered, "spending is unknown") {
		t.Errorf("an unread burn is not said on the tab:\n%s", answered)
	}
}

// Seatless and spent are each their own answer on the board — neither a bar
// with room nor "unmeasured" — and each says until when. A spend cap alone is
// a bar with room: the spend pays only past a spent window.
func TestSkippedEntriesAreDrawnWithTheirReason(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	until := now.Add(agentrundomain.UnavailableRest)
	fresh := readingOf(0.2, time.Time{})
	fresh.ReadAt = now
	capped := fresh
	capped.Spend = agentrundomain.Spend{Used: 10.87, Limit: 10, Currency: "EUR"}
	rows := rotationQuotaRows([]agentrundomain.Entry{
		{
			Name: "business", Account: "b@x", Quota: fresh,
			Refused: agentrundomain.Unavailable{Name: "business", Reason: agentrundomain.ReasonNoSeat, Until: until},
		},
		{Name: "fraser", Account: "fraser@acme.example", Quota: capped},
	}, now)

	var out bytes.Buffer
	renderSubscriptions(&out, workerLines(), rows, nil)
	seatless, spendCapped := block(out.String(), "business"), block(out.String(), "fraser")
	want := "rests until " + until.Local().Format("Mon 15:04")
	if !strings.HasPrefix(seatless, "business  ░░░░░░░░░░  seatless") || !strings.Contains(seatless, want) || strings.Contains(seatless, "% left") {
		t.Errorf("the seatless entry reads %q, want %q and no bar's number", seatless, want)
	}
	if strings.Contains(spendCapped, "spend-capped") || !strings.Contains(spendCapped, "80% left") {
		t.Errorf("a spend cap with room in its window reads %q, want the room", spendCapped)
	}
	// The usable are drawn first: fraser, then business.
	payload := quotaResultOf(rows, nil, burnReading{}).Subscriptions
	if payload[1].Unavailable == nil || payload[1].Unavailable.Reason != "no seat" {
		t.Errorf("payload = %+v, want unavailable with its reason", payload[1])
	}
	if payload[0].Name != "fraser" || payload[0].Unavailable != nil {
		t.Errorf("payload = %+v, want a spend cap alone available", payload[0])
	}
}

// Every entry skipped reaches the wave as the quota floor, through the same
// mapping every reading takes, so the wave launches nothing.
func TestEveryEntrySkippedIsTheFloorsLaunchNothing(t *testing.T) {
	now := time.Now()
	capped := readingOf(1, now.Add(time.Hour))
	capped.ReadAt, capped.Spend = now, agentrundomain.Spend{Used: 11, Limit: 10}
	rows := rotationQuotaRows([]agentrundomain.Entry{
		{
			Name: "business", Unmeasured: "no profile measured this account",
			Refused: agentrundomain.Unavailable{Name: "business", Reason: agentrundomain.ReasonNoSeat, Until: now.Add(time.Hour)},
		},
		{Name: "fraser", Account: "fraser@acme.example", Quota: capped},
	}, now)
	orig := subscriptionQuotaRows
	subscriptionQuotaRows = func(context.Context) []subscriptionQuota { return rows }
	t.Cleanup(func() { subscriptionQuotaRows = orig })

	subs, err := storedSubscriptions{}.Subscriptions(context.Background())
	if err != nil || len(subs) != 2 {
		t.Fatalf("subscriptions = %+v, %v; want both", subs, err)
	}
	got := workloopdomain.Floored(workloopdomain.Capacity{Agents: 3, Reason: "burn"}, subs, workloopdomain.DefaultFloor)
	if got.Agents != 0 || !strings.Contains(got.Reason, "below the 10% floor") {
		t.Fatalf("capacity = %+v, want the floor launching nothing", got)
	}
}

// workerLines is what a test buffer is drawn with: cappy-worker's seed, no
// marks.
func workerLines() theme.Components {
	return theme.CLIAt("cappy-worker", theme.Appearance{}, theme.PlainWords(), theme.TerminalProfile())
}

// quota's help sends a reader to another board; every `cappy-worker <verb>` it
// names must be one cappy-worker has, as `cappy-worker launch` stopped being when the
// board moved to the desk.
func TestQuotaHelpNamesNoVerbWorkerLacks(t *testing.T) {
	root := newRootCmd()
	quotaCmd, _, err := root.Find([]string{"account", "show"})
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range regexp.MustCompile("`cappy-worker ([a-z-]+)").FindAllStringSubmatch(quotaCmd.Long, -1) {
		if found, _, err := root.Find([]string{m[1]}); err != nil || found == root {
			t.Errorf("quota --help names `cappy-worker %s`, a verb cappy-worker does not have", m[1])
		}
	}
}

// An entry's state names the window its meter draws, and that is whichever
// is fuller: the session window while it leads, the weekly once it overtakes
// it. Each window says how long until it refills; an unmeasured entry names
// no window and draws no number.
func TestTheStateNamesTheFullerWindowAndEachWindowItsReset(t *testing.T) {
	now := time.Date(2026, 9, 26, 9, 0, 0, 0, time.UTC)
	read := func(session, weekly float64) agentrundomain.Quota {
		return agentrundomain.Quota{ReadAt: now.Add(-2 * time.Minute), Windows: []agentrundomain.QuotaWindow{
			{Name: "five_hour", Kind: agentrundomain.QuotaSession, Utilization: session, ResetsAt: now.Add(90 * time.Minute)},
			{Name: "seven_day", Kind: agentrundomain.QuotaWeekly, Utilization: weekly, ResetsAt: now.Add(72 * time.Hour)},
		}}
	}
	lines := rotationLines(rotationQuotaRows([]agentrundomain.Entry{
		{Name: "session", Account: "s@x", Quota: read(0.6, 0.2)},
		{Name: "weekly", Account: "w@x", Quota: read(0.3, 0.9)},
		{Name: "unread", Unmeasured: "no token"},
	}, now))
	states := map[string]rotationLine{}
	for _, l := range lines {
		states[l.Name] = l
	}
	if got := states["session"].State; got != "40% left of 5h" {
		t.Errorf("session-led state = %q, want the 5h window's", got)
	}
	if got := states["weekly"].State; got != "10% left of 7d" {
		t.Errorf("weekly-led state = %q, want the 7d window's", got)
	}
	if !slices.Contains(states["session"].Detail, "resets 5h in 1h30m, 7d in 3d") {
		t.Errorf("details = %q, want each window's time to reset", states["session"].Detail)
	}
	if u := states["unread"]; u.Read || u.State != "unmeasured" || strings.Contains(strings.Join(u.Detail, "\n"), "resets") {
		t.Errorf("an unread entry reads %+v, want unmeasured and no window", u)
	}
}

// A reading that is not this process's own fresh one is drawn as what it is:
// its age and who took it, never as a fetch just made here.
func TestAStaleReadingSaysHowOldAndFromWhere(t *testing.T) {
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, time.UTC)
	desk := readingOf(0.3, now.Add(time.Hour))
	desk.ReadAt, desk.Source = now.Add(-2*time.Hour), agentrundomain.SourceDesk
	own := readingOf(0.3, now.Add(time.Hour))
	own.ReadAt = now.Add(-time.Hour)
	var out bytes.Buffer
	rows := rotationQuotaRows([]agentrundomain.Entry{
		{Name: "desk", Account: "d@x", Quota: desk},
		{Name: "own", Account: "o@x", Quota: own},
	}, now)
	renderSubscriptions(&out, workerLines(), rows, nil)
	if got := block(out.String(), "desk"); !strings.Contains(got, "d@x · read 2h ago, from the desk") {
		t.Errorf("the desk's reading reads %q", got)
	}
	if got := block(out.String(), "own"); !strings.Contains(got, "o@x · read 1h ago, stale") {
		t.Errorf("a stale own reading reads %q", got)
	}
	sub := quotaResultOf(rows, nil, burnReading{}).Subscriptions[0]
	if !sub.Read || !sub.Stale || sub.Source != agentrundomain.SourceDesk {
		t.Errorf("payload = %+v, want read, stale, from the desk", sub)
	}
}

// A time nobody stated is absent from the payload rather than the year one,
// and a stated one is written in UTC.
func TestThePayloadStampsOnlyAStatedTime(t *testing.T) {
	if got := stamp(time.Time{}); got != "" {
		t.Errorf("stamp(zero) = %q, want absent", got)
	}
	at := time.Date(2026, 10, 24, 12, 0, 0, 0, time.FixedZone("CEST", 2*3600))
	if got, want := stamp(at), "2026-10-24T10:00:00Z"; got != want {
		t.Errorf("stamp = %q, want %q", got, want)
	}
}

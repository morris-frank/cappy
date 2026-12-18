package app

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestTheCardsAreCorpusLoopBurnAndQuotaInOrder(t *testing.T) {
	d := Desk{
		Corpus:    CorpusReading{Read: true, Swept: time.Date(2026, 10, 15, 16, 2, 0, 0, time.Local), Sources: []CorpusSource{{"teams", "ok"}, {"slack", "failed"}}},
		Loop:      Loop{Read: true, Phase: "supervising", Running: 3, Cap: 5},
		Claude:    Claude{Caller: "mara", Burn: Burn{Known: true, Ratio: 1.4, Seen: []float64{1.1, 1.3, 1.4}}, Entries: []Entry{{Name: "work", Owner: "mara", Measured: true, FiveHour: Window{Known: true, Remaining: 0.2}}}},
		Questions: Questions{Open: []Question{{ID: "q1", Text: "which?"}}},
	}
	var got []string
	for _, c := range For(d).Page.Cards {
		got = append(got, c.Name+" "+c.Value+" "+c.Note+" "+string(c.Tone))
	}
	want := []string{"Corpus 16:02 1 failed warn", "Loop 3 / 5 running ok", "Burn 1.4× of pace warn", "Quota 20% 5h left warn"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("cards %q, want %q", got, want)
	}
	if burn := For(d).Page.Cards[2]; !reflect.DeepEqual(burn.Spark, []float64{1.1, 1.3, 1.4}) || burn.Seats != nil {
		t.Errorf("Burn's sparkline %v and seats %v, want the readings it took and no seats", burn.Spark, burn.Seats)
	}
}

// A card nobody read is a question mark, never zero: no sweep read, a loop
// nobody read, a burn absent, no seat of the caller's measured.
func TestAnUnreadCardIsAQuestionMark(t *testing.T) {
	for name, d := range map[string]Desk{
		"zero":       {},
		"refused":    {Corpus: CorpusReading{Read: true}, Loop: Loop{Unread: "Board unreadable"}, Claude: Claude{Unread: true}},
		"unmeasured": {Corpus: CorpusReading{Read: true}, Claude: Claude{Caller: "mara", Entries: []Entry{{Name: "work", Owner: "mara"}}}},
	} {
		for _, c := range For(d).Page.Cards {
			if c.Value != "?" || c.Tone != ToneNone {
				t.Errorf("%s: %s card = %q %s, want ? and no tone", name, c.Name, c.Value, c.Tone)
			}
		}
	}
}

// The Quota card is the signed-in dev's seats alone, Codex after: never a
// colleague's, and never an entry whose owner the worker does not know, which
// is nobody's card rather than everybody's. A window nobody measured is drawn
// unknown and an unmeasured seat has no meters. Its number is the most a seat
// has left of its five hours.
func TestTheQuotaCardIsTheCallersOwnSeats(t *testing.T) {
	d := Desk{Claude: Claude{Caller: "mara", Entries: []Entry{
		{Name: "home 1", Owner: "mara", Codex: true, Measured: true, FiveHour: Window{Known: true, Remaining: 0.9}},
		{Name: "home 2", Codex: true, Measured: true, FiveHour: Window{Known: true, Remaining: 1}},
		{Name: "julia", Owner: "julia", Measured: true, FiveHour: Window{Known: true, Remaining: 1}},
		{Name: "mine", Owner: "mara", Measured: true, FiveHour: Window{Known: true, Remaining: 0.36}},
		{Name: "work 2", Owner: "mara"},
		{Name: "work 3"},
	}}}
	quota := For(d).Page.Cards[3]
	want := []Seat{
		{Name: "mine", Mine: true, Meters: []Meter{{Label: "5h", Known: true, Remaining: 0.36}, {Label: "7d"}}},
		{Name: "work 2", Mine: true, Note: "unmeasured"},
		{Name: "home 1", Mine: true, Codex: true, Meters: []Meter{{Label: "5h", Known: true, Remaining: 0.9}, {Label: "7d"}}},
	}
	if !reflect.DeepEqual(quota.Seats, want) {
		t.Errorf("seats %+v, want %+v", quota.Seats, want)
	}
	if quota.Value != "90%" || quota.Note != "5h left" || quota.Tip != "the most any of your 3 seats has left of its five hours" || quota.Tone != ToneOK {
		t.Errorf("quota card %q %q %s, want the best seat's 5h", quota.Value, quota.Note, quota.Tone)
	}
	if got := For(Desk{Claude: Claude{Entries: d.Claude.Entries}}).Page.Cards[3].Seats; got != nil {
		t.Errorf("with no caller known, seats %+v, want none", got)
	}
	if got := For(Desk{Claude: Claude{Unread: true, Entries: d.Claude.Entries}}).Page.Cards[3].Seats; got != nil {
		t.Errorf("an unread rotation draws seats %+v, want none", got)
	}
}

// A question is answered in place: typed words and each option post the one
// answer action, Dismiss its own, Open session the session's focus.
func TestAQuestionIsAnsweredInPlace(t *testing.T) {
	var answered, dismissed, focused []string
	d := Desk{Questions: Questions{
		Open:    []Question{{ID: "q1", Text: "Ship it?", Lane: "lane 4", Age: "6m", Session: "s1", Options: []string{"Yes", "No"}, Judged: true}},
		Answer:  func(_ context.Context, id, words string) { answered = append(answered, id+"="+words) },
		Dismiss: func(_ context.Context, id string) { dismissed = append(dismissed, id) },
		Focus:   func(_ context.Context, s string) { focused = append(focused, s) },
	}}
	bar := For(d)
	q := bar.Page.Questions.Open[0]
	if q.Meta != "lane 4 · 6m · cappy's reading" || len(q.Options) != 2 || q.Dismiss == nil || q.Dismiss.Confirm == nil || q.Options[0].Confirm == nil {
		t.Fatalf("question %+v", q)
	}
	ctx := t.Context()
	bar.Actions.Run(ctx, q.Answer, "  menu for actions ")
	bar.Actions.Run(ctx, q.Answer, "   ")
	bar.Actions.Run(ctx, q.Options[1].Action, q.Options[1].Words)
	bar.Actions.Run(ctx, q.Dismiss.Action, "")
	bar.Actions.Run(ctx, q.Open, "")
	if want := []string{"q1=menu for actions", "q1=No"}; !reflect.DeepEqual(answered, want) {
		t.Errorf("answered %q, want %q (blank words answer nothing)", answered, want)
	}
	if !reflect.DeepEqual(dismissed, []string{"q1"}) || !reflect.DeepEqual(focused, []string{"s1"}) {
		t.Errorf("dismissed %q, focused %q", dismissed, focused)
	}
}

func TestUnreadQuestionsAreNotNone(t *testing.T) {
	v := For(Desk{Questions: Questions{Unread: "Questions unreadable"}}).Page.Questions
	if v.Unread != "Questions unreadable" || len(v.Open) != 0 {
		t.Errorf("questions %+v", v)
	}
}

// The capture bar saves a line as a task, several as one task each, shared
// as one shared task, and blank words as nothing; Research starts its
// question.
func TestTheCaptureBarSavesWhatIsTyped(t *testing.T) {
	var saved []string
	d := Desk{
		Typed: Typed{
			Task: func(_ context.Context, w string, shared bool) {
				saved = append(saved, map[bool]string{false: "task:", true: "shared:"}[shared]+w)
			},
			Tasks: func(_ context.Context, lines []string) { saved = append(saved, "tasks:"+strings.Join(lines, "|")) },
		},
		Research: Research{Start: func(_ context.Context, q string) { saved = append(saved, "research:"+q) }},
	}
	bar := For(d)
	var ids []string
	for _, m := range bar.Page.Capture {
		ids = append(ids, m.ID)
	}
	if want := []string{"task", "shared", "research"}; !reflect.DeepEqual(ids, want) {
		t.Fatalf("modes %q, want %q", ids, want)
	}
	ctx := t.Context()
	bar.Actions.Run(ctx, "capture.task", " write the summary ")
	bar.Actions.Run(ctx, "capture.task", "one\n\n two \n")
	bar.Actions.Run(ctx, "capture.task", "  \n ")
	bar.Actions.Run(ctx, "capture.shared", "ask the team")
	bar.Actions.Run(ctx, "capture.research", "what is pH?")
	want := []string{"task:write the summary", "tasks:one|two", "shared:ask the team", "research:what is pH?"}
	if !reflect.DeepEqual(saved, want) {
		t.Errorf("saved %q, want %q", saved, want)
	}
}

// A hotkey opens the popover on its capture mode, a cleared one on none.
func TestAHotkeyNamesItsCaptureMode(t *testing.T) {
	task := Key{Char: 'T', Control: true, Option: true, Command: true}
	bar := For(Desk{Typed: Typed{Task: func(context.Context, string, bool) {}, TaskKey: task}})
	if want := map[Key]string{task: "task"}; !reflect.DeepEqual(bar.Hotkeys, want) {
		t.Errorf("hotkeys %v, want %v", bar.Hotkeys, want)
	}
	if got := bar.Page.Capture[0].Key; got != "⌃⌥⌘T" {
		t.Errorf("task mode's key %q", got)
	}
}

// A control from a page since redrawn presses nothing.
func TestAStaleActionRunsNothing(t *testing.T) {
	if (Actions{}).Run(t.Context(), "lane.open/gone", "") {
		t.Error("a missing action ran")
	}
}

// The gear's view: local sources as icons, each pressing where it is
// changed, one row of three tiles — the agent, the vault and cappy, each with
// its version — the upgrade asking first and Quit; no worker switch, since
// the hosted worker is assumed. The terminal is the header's.
func TestTheSettingsViewHoldsTheDesksOwnControls(t *testing.T) {
	var pressed []string
	press := func(name string) func(context.Context) {
		return func(context.Context) { pressed = append(pressed, name) }
	}
	d := Desk{
		Settings: Settings{
			Sources:    []Setting{{Name: "teams", On: true}, {Name: "slack"}},
			Components: []Setting{{Name: "claude-code", On: true, Version: "2.1.337", Open: press("claude")}, {Name: "team-vault"}},
			EditConfig: press("config"), RunSetup: press("setup"),
		},
		Vault:   VaultReading{Kept: true, Synced: time.Date(2026, 12, 5, 19, 29, 0, 0, time.Local)},
		Upgrade: press("upgrade"), Version: "3.117.0", Opens: Opens{Board: press("board")}, Quit: press("quit"),
	}
	bar := For(d)
	s := bar.Page.Settings
	if s.Sources[0].State != "ok" || s.Sources[1].State != "off" || s.Upgrade == nil || s.Upgrade.Confirm == nil {
		t.Fatalf("settings %+v", s)
	}
	var tiles []string
	for _, c := range s.Components {
		tiles = append(tiles, c.Label+" "+c.Version+" "+c.State)
	}
	if want := []string{"Claude Code 2.1.337 ok", "Vault synced 19:29 broken", "Cappy 3.117.0 ok"}; !reflect.DeepEqual(tiles, want) {
		t.Errorf("tiles %q, want %q", tiles, want)
	}
	for _, id := range []string{s.Sources[1].Action, s.Components[0].Action, s.Components[1].Action, s.Upgrade.Action, bar.Page.Terminal, s.Quit} {
		bar.Actions.Run(t.Context(), id, "")
	}
	want := []string{"config", "claude", "setup", "upgrade", "board", "quit"}
	if !reflect.DeepEqual(pressed, want) {
		t.Errorf("pressed %q, want %q", pressed, want)
	}
	if got := For(Desk{Settings: Settings{Components: []Setting{{Name: "claude-code", On: true}}}}).Page.Settings.Components[0].Version; got != "?" {
		t.Errorf("an unread agent version = %q, want ?", got)
	}
	if got := For(Desk{Settings: Settings{SourcesUnread: "config.toml unreadable", Sources: []Setting{{Name: "teams"}}}}).Page.Settings; len(got.Sources) != 0 || got.SourcesUnread == "" {
		t.Errorf("unread sources %+v, want the reason and no tile", got)
	}
}

// What no longer fits is reached from the top row — the terminal icon's
// launch board (and from it PLAN), the corpus icon's page — and the week's
// meetings; there is no footer of links.
func TestWhatDoesNotFitIsReachedFromTheTopRow(t *testing.T) {
	var opened []string
	open := func(n string) func(context.Context) { return func(context.Context) { opened = append(opened, n) } }
	bar := For(Desk{
		Opens: Opens{Board: open("board")}, Corpus: CorpusReading{Open: open("corpus")},
		Content: Content{Today: []Meeting{{When: "09:30", Title: "Stand-up", Attendees: []string{"a", "b", "c", "d"}, Note: open("note")}}, Week: []Meeting{{}, {}}, Search: open("search")},
	})
	p := bar.Page
	if p.Corpus.Icon != "database" || p.Corpus.Note == "" {
		t.Errorf("corpus icon %+v, want the database glyph and a tooltip", p.Corpus)
	}
	m := p.Meetings
	for _, id := range []string{p.Terminal, p.Corpus.Action, m.Today[0].Action, m.Week.Action} {
		bar.Actions.Run(t.Context(), id, "")
	}
	if want := []string{"board", "corpus", "note", "search"}; !reflect.DeepEqual(opened, want) {
		t.Errorf("opened %q, want %q", opened, want)
	}
	if m.Today[0].Meta != "a, b, c, +1" || m.Week.Label != "This week · 2 earlier" {
		t.Errorf("meetings %+v", m)
	}
	raw, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"links"`) {
		t.Errorf("page %s still carries a footer of links", raw)
	}
}

// A corpus page that cannot open here draws its icon faint, saying why.
func TestTheCorpusIconIsFaintWhenItCannotOpen(t *testing.T) {
	c := For(Desk{Corpus: CorpusReading{OpenWhy: "no corpus page configured"}}).Page.Corpus
	if c.Action != "" || c.Note != "no corpus page configured" {
		t.Errorf("corpus icon %+v, want it disabled and said why", c)
	}
}

// The header says nothing while the worker answers: only one not answering
// is said, "offline", and one nobody read yet is said unknown, never offline.
func TestTheHeaderSaysOfflineOnlyWhenTheWorkerIsNotAnswering(t *testing.T) {
	for _, tc := range []struct {
		d    Desk
		want Status
	}{
		{Desk{Worker: "hosted"}, Status{Text: "unknown", State: "unknown", Detail: "hosted not read yet"}},
		{Desk{Worker: "hosted", Reach: WorkerReading{Read: true}}, Status{}},
		{Desk{Worker: "hosted", Reach: WorkerReading{Read: true, Err: errors.New("dial")}}, Status{Text: "offline", State: "bad", Detail: "hosted not answering: dial"}},
	} {
		if got := For(tc.d).Page.Status; got != tc.want {
			t.Errorf("status %+v, want %+v", got, tc.want)
		}
	}
}

// The loop's switches carry their icons, pause and zap.
func TestThePaceSwitchesCarryIcons(t *testing.T) {
	pace := For(Desk{Loop: Loop{Read: true, Phase: "idle", Pace: Pace{Read: true}}}).Page.Loop.Pace
	if len(pace) != 2 || pace[0].Icon != "player-pause" || pace[1].Icon != "bolt" {
		t.Errorf("pace %+v, want Hold with pause and Boost with zap", pace)
	}
}

func TestTheIconMovesWithTheDesk(t *testing.T) {
	ok := WorkerReading{Read: true}
	for _, tc := range []struct {
		d    Desk
		want Mood
	}{
		{Desk{}, Away},
		{Desk{Reach: ok}, Blinking},
		{Desk{Reach: ok, Questions: Questions{Open: []Question{{}}}}, Asking},
		{Desk{Reach: ok, Vault: VaultReading{Kept: true, Err: errors.New("x")}}, Away},
	} {
		if got := For(tc.d).Mood; got != tc.want {
			t.Errorf("mood %v, want %v", got, tc.want)
		}
	}
}

// The loop is its phase, its switches asking first, its digest said as an
// inference, and its lanes each opening its session.
func TestTheLoopIsItsPhaseSwitchesAndLanes(t *testing.T) {
	var did []string
	d := Desk{Loop: Loop{
		Read: true, Phase: "supervising", Running: 2, Cap: 4, Idle: "held", Detail: "operator", Next: time.Date(2026, 10, 16, 14, 30, 0, 0, time.Local),
		Summary: "merged  the\nloop", Composed: "14:02",
		Lanes: []Lane{{Title: "Ml feat/x", State: "running", Age: "12m", Open: func(context.Context) { did = append(did, "lane") }}, {Title: "Ab feat/y", State: "waiting"}},
		Pace: Pace{Read: true, Held: true, Set: func(_ context.Context, c PaceChange) {
			did = append(did, map[PaceChange]string{PaceLift: "lift", PaceBoost: "boost"}[c])
		}},
	}}
	bar := For(d)
	l := bar.Page.Loop
	if l.Title != "Running · 2 of 4 lanes" || l.Detail != "held: operator · next pass 14:30" || l.Summary != "merged the loop" || l.SummaryNote != "inferred · composed 14:02" {
		t.Fatalf("loop %+v", l)
	}
	if len(l.Lanes) != 2 || l.Lanes[1].Action != "" || !l.Pace[0].On || l.Pace[0].Confirm == nil || l.Pace[1].Confirm == nil {
		t.Fatalf("lanes %+v pace %+v", l.Lanes, l.Pace)
	}
	for _, id := range []string{l.Lanes[0].Action, l.Pace[0].Action, l.Pace[1].Action} {
		bar.Actions.Run(t.Context(), id, "")
	}
	if want := []string{"lane", "lift", "boost"}; !reflect.DeepEqual(did, want) {
		t.Errorf("pressed %q, want %q", did, want)
	}
}

func TestTasksAreCountsOverTheOpenOnes(t *testing.T) {
	v := For(Desk{Tasks: Tasks{Read: true, Saved: 2, Running: 1, Open: []OpenTask{{Title: "a", Running: true}, {Title: "b", OpenWhy: "on the worker"}}}}).Page.Tasks
	if v.Counts != "2 saved · 1 running · 0 done" || len(v.Open) != 2 || v.Open[1].Action != "" || v.Open[1].Why == "" {
		t.Errorf("tasks %+v", v)
	}
	if v := For(Desk{Tasks: Tasks{Unread: "Board unreadable"}}).Page.Tasks; v.Counts != "Tasks unknown" || v.Unread == "" {
		t.Errorf("unread tasks %+v", v)
	}
}

// The page crosses to the web view as JSON: every list is a list, so the
// page never meets null where it iterates.
func TestThePageIsJSONWithListsNeverNull(t *testing.T) {
	b, err := json.Marshal(For(Desk{}).Page)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{`"open":null`, `"lanes":null`, `"today":null`, `"sources":null`, `"components":null`} {
		if strings.Contains(string(b), key) {
			t.Errorf("page has %s: %s", key, b)
		}
	}
}

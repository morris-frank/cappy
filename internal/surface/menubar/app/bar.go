// Package app is Cappy.app's menu bar item as values: what the desk is doing,
// the icon that moves with it, and the popover's one page, a JSON projection
// of the desk beside the actions its controls press.
//
// The page is one surface, no tabs and no submenus (the operator's decision,
// 2026-12-05), drawn top to bottom in Page's order: a word only while the
// worker is not answering, the terminal, corpus and gear icons, four headline
// cards — Corpus, Loop, Burn, Quota — the open questions answered in place
// (the icon's mood says one waits; their card went in round two, 2026-12-05),
// the loop's lanes, the open tasks in a frame of their own that scrolls,
// today's meetings and one line for the week, and the capture bar. The gear
// swaps it for Settings. What no longer fits — PLAN's lane table, upcoming,
// history, the week's meetings, the hosted sweep's source tiles — is reached
// through the terminal icon's launch board or the corpus icon's page, never
// squeezed in; there is no footer of links. A reading nobody took is drawn
// unknown, never zero.
//
// A control names an action by id, and For's Actions maps each id to the Go
// press it runs: a path a desk key or pad already presses (shortcut.go),
// opening a link, PLAN, a task's file or a meeting, writing nothing, focusing
// a question's session as `cappy session focus` does, saving typed words as tasks (capture.go), starting a
// research question (research.go), or one of the active worker's API rows —
// backlog-add, loop-set-pace, question-answer, question-dismiss — through the
// worker client cappy's other operations use. A control that asks first
// carries its Confirmation, which the page asks inline before it posts the
// action: no dialog. **No action starts an agent** save Research, whose
// Start is its confirmation, and an answer, which resumes the session that
// asked (questions.go).
//
// It is a surface with no catalogue row of its own, as the notification
// surface is: a press is the row's binding on the API, not the page's. Its
// Quit is the one press that is none of these, ending the desk itself
// (cmd/cappy's deskQuit).
package app

import (
	"context"
	"fmt"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// State is what the desk is doing, as its title says it.
type State int

const (
	// Idle is a desk serving and holding nothing.
	Idle State = iota
)

// Desk is everything the popover is drawn from.
type Desk struct {
	State State
	// Worker is the active worker as a message names it.
	Worker string
	Reach  WorkerReading
	Vault  VaultReading
	Glyphs theme.Glyphs
	// Loop is the work loop as the board row says it; the zero value draws
	// no lanes.
	Loop Loop
	// Questions is the open questions (questions.go).
	Questions Questions
	// Tasks is the saved-task counts and the open tasks (tasks.go).
	Tasks Tasks
	// Claude is the rotation and the burn, the Burn card (claude.go).
	Claude Claude
	// Corpus is the Corpus card's reading (corpus.go).
	Corpus CorpusReading
	// Typed are the capture bar's task modes; the zero value draws none.
	Typed Typed
	// Research is the capture bar's Research mode; the zero value draws none.
	Research Research
	// Opens are the Open entries; the zero value draws none.
	Opens Opens
	// Settings are the settings' local sources and components (settings.go).
	Settings Settings
	// Content is today's meetings and the week's line (content.go).
	Content Content
	// Upgrade upgrades the desk now, as `cappy upgrade` does, after asking;
	// nil draws no Upgrade button.
	Upgrade func(context.Context)
	// UpdateFailed is why the desk's last self-upgrade failed, said in the
	// settings and never a dialog; empty says nothing.
	UpdateFailed string
	// Version is the running cappy's, as --version says it.
	Version string
	// Mascot is the icon's drawing; one with no Frames draws the Title in
	// its place.
	Mascot Mascot
	// Drop narrates a file dropped on the icon or the popover, writing its
	// audio beside it (cmd/cappy's explain), and reports each step for the
	// popover to say; nil takes no drop.
	Drop func(ctx context.Context, path string, report func(Dropped))
	// Quit ends the desk; nil draws no Quit.
	Quit func(context.Context)
}

// Bar is the item as AppKit draws it: Mascot, moving as Mood says, with Title
// its tooltip, or Title alone where the Mascot has no Frames, and Page the
// popover's, whose controls press Actions. Hotkeys are the stored global
// chords, each the capture mode it opens the popover on. Drop is Desk's.
type Bar struct {
	Title   string
	Mascot  Mascot
	Mood    Mood
	Page    Page
	Actions Actions
	Hotkeys map[Key]string
	Drop    func(ctx context.Context, path string, report func(Dropped))
}

// Dropped is how a drop stands, Name the file's: DropNarrating only once the
// file is accepted, so the popover never promises audio for a file refused,
// then DropDone with the audio's Path, or DropRefused or DropFailed with
// Reason.
type Dropped struct {
	Name   string    `json:"name"`
	State  DropState `json:"state"`
	Reason string    `json:"reason,omitempty"`
	Path   string    `json:"path,omitempty"`
}

// DropState is a Dropped's step.
type DropState string

const (
	DropNarrating DropState = "narrating"
	DropDone      DropState = "done"
	DropRefused   DropState = "refused"
	DropFailed    DropState = "failed"
)

// Mascot is the icon in colour: Frames are rows of palette letters, '.'
// clear; Blinking steps through Sequence's frames at FPS, Asking holds frame
// Asking, and Away frame 0, faint. Light and Dark are each letter's colour,
// "#RRGGBB", on a light and on a dark menu bar.
type Mascot struct {
	Frames      [][]string
	Sequence    []int
	FPS, Asking int
	Light, Dark map[byte]string
}

// Mood is how the icon moves, the bar's one signal now that it draws no
// readings: Blinking blinks now and then, Asking holds a lid half down while a
// question waits, and Away holds still and faint while the desk is not ok.
type Mood int

const (
	Blinking Mood = iota
	Asking
	Away
)

// Action is one control's press: words are what the control carries — typed
// text, a chosen option, a worker's name — empty where it carries none.
type Action func(ctx context.Context, words string)

// Actions are the page's presses by id. A press with an id the page no longer
// draws runs nothing: a control from a page since redrawn is stale.
type Actions map[string]Action

// add registers f under id and returns id, or registers nothing and returns
// "" where f is nil, so a control with no press is drawn disabled.
func (a Actions) add(id string, f Action) string {
	if f == nil {
		return ""
	}
	a[id] = f
	return id
}

// press is add for a press that takes no words.
func (a Actions) press(id string, f func(context.Context)) string {
	if f == nil {
		return ""
	}
	return a.add(id, func(ctx context.Context, _ string) { f(ctx) })
}

// Run presses id with words, reporting whether any action has that id.
func (a Actions) Run(ctx context.Context, id, words string) bool {
	f, ok := a[id]
	if ok {
		f(ctx, words)
	}
	return ok
}

// Page is the popover's one page, top to bottom.
type Page struct {
	Status    Status        `json:"status"`
	Terminal  string        `json:"terminal,omitempty"`
	Corpus    Button        `json:"corpus"`
	Cards     []Card        `json:"cards"`
	Questions QuestionsView `json:"questions"`
	Loop      LoopView      `json:"loop"`
	Tasks     TasksView     `json:"tasks"`
	Meetings  MeetingsView  `json:"meetings"`
	Capture   []CaptureMode `json:"capture"`
	Settings  SettingsView  `json:"settings"`
}

// Status is the header's word on the worker: empty while it answers, else
// Text in State's colour, "bad" or "unknown", Detail its tooltip.
type Status struct {
	Text   string `json:"text,omitempty"`
	State  string `json:"state,omitempty"`
	Detail string `json:"detail,omitempty"`
}

// Button is one press: Icon names the page's glyph drawn before Label,
// Words are what it posts, On a toggle's state, and Confirm the question the
// page asks inline first, nil asking nothing. An empty Action draws it
// disabled, Note why.
type Button struct {
	Label   string        `json:"label"`
	Icon    string        `json:"icon,omitempty"`
	Action  string        `json:"action,omitempty"`
	Words   string        `json:"words,omitempty"`
	Toggle  bool          `json:"toggle,omitempty"`
	On      bool          `json:"on,omitempty"`
	Note    string        `json:"note,omitempty"`
	Confirm *Confirmation `json:"confirm,omitempty"`
}

// Confirmation is the question a control asks before its press, answered by
// Answer or declined.
type Confirmation struct {
	Question string `json:"question"`
	Detail   string `json:"detail"`
	Answer   string `json:"answer"`
}

// Link is a line pressing out to where the rest lives, as the week's meetings
// do to the corpus page.
type Link struct {
	Label  string `json:"label"`
	Note   string `json:"note,omitempty"`
	Action string `json:"action,omitempty"`
}

// For is the bar for d.
func For(d Desk) Bar {
	a := Actions{}
	title := "Cappy " + mark(d.Glyphs, d.Reach, d.Vault)
	if readings := d.readings(); readings != "" {
		title += " · " + readings
	}
	page := Page{
		Status:    d.status(),
		Terminal:  a.press("board.open", d.Opens.Board),
		Corpus:    d.corpusIcon(a),
		Cards:     d.cards(a),
		Questions: d.Questions.view(a),
		Loop:      d.Loop.view(a),
		Tasks:     d.Tasks.view(a),
		Meetings:  d.Content.view(a),
		Capture:   append(append([]CaptureMode{}, d.Typed.modes(a)...), d.Research.modes(a)...),
		Settings:  d.settings(a),
	}
	return Bar{Title: title, Mascot: d.Mascot, Mood: d.mood(), Page: page, Actions: a, Hotkeys: d.Typed.hotkeys(), Drop: d.Drop}
}

// corpusIcon is the top row's way to the corpus page, beside the terminal's
// way to the launch board (and from it, PLAN): faint while it cannot open
// here, its Note why.
func (d Desk) corpusIcon(a Actions) Button {
	b := Button{Label: "Corpus", Icon: "database", Note: "the corpus page: sweep, sources, search", Action: a.press("corpus.open", d.Corpus.Open)}
	if b.Action == "" {
		b.Note = d.Corpus.OpenWhy
	}
	return b
}

// readings is the tooltip's tail, "5l 2.2×": the running lanes while the
// loop supervises, then the burn, each only when read.
func (d Desk) readings() string {
	var out []string
	if d.Loop.Read && d.Loop.Phase == "supervising" {
		out = append(out, fmt.Sprintf("%dl", d.Loop.Running))
	}
	if ratio, ok := d.burn(); ok {
		out = append(out, ratio)
	}
	return strings.Join(out, " ")
}

// keyLabel is k as a menu spells it, "⌃⌥⌘T"; the zero Key is "".
func keyLabel(k Key) string {
	if k.Char == 0 {
		return ""
	}
	var b strings.Builder
	for _, m := range []struct {
		on    bool
		glyph string
	}{{k.Control, "⌃"}, {k.Option, "⌥"}, {k.Shift, "⇧"}, {k.Command, "⌘"}} {
		if m.on {
			b.WriteString(m.glyph)
		}
	}
	b.WriteString(strings.ToUpper(string(k.Char)))
	return b.String()
}

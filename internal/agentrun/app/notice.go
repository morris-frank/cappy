package app

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Notice is one informative message about an agent run, in the one shape
// every surface renders it in: an icon for where the run has got to, a title,
// the scope it runs in, the words quoted, and how to pick the session up.
//
// The rules live here and not at a surface, because a surface is an entry
// point to one toolbox: the worker's API streams a Notice, and a macOS
// notification renders the same value as a title, subtitle and body. A
// second copy of which icon means "submitted" would be two answers to one
// question.
type Notice struct {
	Status NoticeStatus
	Title  string
	// Scope is where the run happens, as ScopeOf formats it.
	Scope string
	// Body is quoted verbatim: the request, or what the agent said.
	Body string
	// Resume is the footer. Its zero value draws none.
	Resume Resume
	// Question is what a concluded session asked the operator, read from
	// its output by ParseQuestion; its zero value asks nothing, and the
	// Notice is then drawn exactly as it was before questions existed.
	Question Question
	// QuestionInferred says Question is a model's reading of an unmarked
	// ending, never the agent's own marker, and a surface draws it as such.
	QuestionInferred bool
}

// NoticeStatus is where a run has got to, and each one is a message something
// in cappy sends. A status nothing sends is not added here.
type NoticeStatus string

const (
	// NoticeReceived: a request arrived and is being composed.
	NoticeReceived NoticeStatus = "received"
	// NoticeRewritten: the request is being composed from a rewrite of it.
	NoticeRewritten NoticeStatus = "rewritten"
	// NoticeSubmitted: the request was handed to an agent.
	NoticeSubmitted NoticeStatus = "submitted"
	// NoticeRunning is a mid-flight update: an agent is on it and cappy is
	// not watching it finish.
	NoticeRunning NoticeStatus = "running"
	// NoticeSaved: the request was written into the task library instead.
	NoticeSaved NoticeStatus = "saved"
	// NoticeDiscarded: nothing was queued, saved or launched.
	NoticeDiscarded NoticeStatus = "discarded"
	// NoticeRefused: nothing launched, and the body says why.
	NoticeRefused NoticeStatus = "refused"
	// NoticeConcluded and NoticeFailed: the session ended, cleanly or not.
	NoticeConcluded NoticeStatus = "concluded"
	NoticeFailed    NoticeStatus = "failed"
	// NoticeWave is the work loop's NOTIFY, the integrator's plain lines as
	// Body, which a surface lays out its own way: Slack ranks the lanes
	// waiting on the operator first, questions on top (slack/app's
	// RenderWave), and every other surface draws the words as they are.
	NoticeWave NoticeStatus = "wave"
	// NoticeHold: the operator held the loop, or lifted their hold.
	NoticeHold NoticeStatus = "hold"
)

// WaveNotice is NOTIFY's words as the Notice every surface is sent.
func WaveNotice(notify string) Notice {
	return Notice{Status: NoticeWave, Title: "Wave", Body: notify}
}

// HoldNotice is the operator's loop hold as the Notice every surface is
// sent: its length and why, or, at no length, that it was lifted.
func HoldNotice(held time.Duration, why string) Notice {
	if held <= 0 {
		return Notice{Status: NoticeHold, Title: "Loop hold lifted"}
	}
	body := fmt.Sprintf("held for %dm", (held+time.Minute-1)/time.Minute)
	if why != "" {
		body += ": " + why
	}
	return Notice{Status: NoticeHold, Title: "Loop held", Body: body}
}

// Notifier is a surface cappy pushes a Notice to: the desktop's notification
// centre, chat and the worker's event stream each
// implement it, and the composition root decides which hear what, so no
// surface imports another. A failure is the caller's to report and never
// undoes what the notice was about: a status message is not the work.
type Notifier interface {
	Notify(ctx context.Context, n Notice) error
}

// Notifiers tells every surface in it, skipping a nil one, and returns every
// failure together: one surface that cannot draw a Notice costs the others
// nothing.
type Notifiers []Notifier

func (s Notifiers) Notify(ctx context.Context, n Notice) error {
	var errs []error
	for _, surface := range s {
		if surface != nil {
			if err := surface.Notify(ctx, n); err != nil {
				errs = append(errs, err)
			}
		}
	}
	return errors.Join(errs...)
}

var noticeIcons = map[NoticeStatus]string{
	NoticeReceived:  "📥",
	NoticeRewritten: "✨",
	NoticeSubmitted: "🚀",
	NoticeRunning:   "⏳",
	NoticeSaved:     "💾",
	NoticeDiscarded: "🐸",
	NoticeRefused:   "⛔",
	NoticeConcluded: "🎉",
	NoticeFailed:    "💔",
	NoticeWave:      "🌊",
	NoticeHold:      "⏸️",
}

// Icon is the status's title icon. A status with none draws a bullet rather
// than nothing, so a title never starts where an icon should be.
func (s NoticeStatus) Icon() string {
	if icon, ok := noticeIcons[s]; ok {
		return icon
	}
	return "•"
}

// Heading is the icon and the title, the line every rendering starts with.
func (n Notice) Heading() string { return n.Status.Icon() + " " + n.Title }

// ScopeOf names dir as the repository's path under the workspace root, e.g.
// "morris-frank/cappy" — the name the workspace board already gives it. The root
// itself is "workspace root" in words, and a directory outside the root is
// its own path, because a shortened name for it would be one cappy made up.
func ScopeOf(root, dir string) string {
	if dir == "" {
		return ""
	}
	if root != "" {
		if rel, err := filepath.Rel(root, dir); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if rel == "." {
				return "workspace root"
			}
			return filepath.ToSlash(rel)
		}
	}
	return filepath.Clean(dir)
}

// Resume is how a person picks a session up in a terminal: where it ran and,
// when the agent was handed one, the session id it resumes by.
//
// Session is known only because cappy chose it and handed it to the agent at
// launch, or because the launch's own stdout named it before the agent's
// first turn (SessionRequest.OnResume); nothing here reads an id back from a
// transcript, so a footer is never an inference about which one is this run's.
type Resume struct {
	Dir     string
	Session string
	// Argv reopens the session, e.g. {"claude", "-r", "<id>"}.
	Argv []string
	// Env is the subscription the session ran under. Resuming under another
	// config directory finds no such session, so it is part of the command.
	Env []string
	// Credential names that subscription, which is what a later launch asks
	// for to resume the session under the same config directory.
	Credential string
	// Resumed is true when this launch reopened SessionRequest.ResumeSession
	// rather than starting a fresh session.
	Resumed bool
	// FellThrough says why this session is not where it would have been: a
	// resume's subscription refused, so a fresh session on the next slot.
	FellThrough string
}

// Command is the one line to copy: `cd <dir> && claude -r <session>`, or
// `cd <dir>` alone where no session is known. Empty when there is no dir.
func (r Resume) Command() string {
	if r.Dir == "" {
		return ""
	}
	line := "cd " + shellQuote(r.Dir)
	if r.Session == "" || len(r.Argv) == 0 {
		return line
	}
	words := make([]string, 0, len(r.Env)+len(r.Argv))
	for _, kv := range r.Env {
		key, value, _ := strings.Cut(kv, "=")
		words = append(words, key+"="+shellQuote(value))
	}
	for _, arg := range r.Argv {
		words = append(words, shellQuote(arg))
	}
	return line + " && " + strings.Join(words, " ")
}

var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_@%+=:,./-]+$`)

// shellQuote quotes s for a POSIX shell only when it needs it, so the common
// line stays the one a person would have typed.
func shellQuote(s string) string {
	if s != "" && shellSafe.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

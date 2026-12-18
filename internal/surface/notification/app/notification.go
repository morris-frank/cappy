// Package app draws agentrun's Notice as a desktop notification: a title, a
// subtitle and a body, which is the whole of what a notification centre shows.
//
// It is a surface with no operation of its own and no catalogue row. Nothing
// is asked of cappy through it — a notification is read, not answered — so it
// offers no verb, and a row would claim an entry point that does not exist.
// What it draws is a run's: every Notice the worker's API streams reaches
// this one through `cappy watch`, and every wave NOTIFY the loop's chain
// sends reaches it through the chain, each as agentrun's Notifier port joined
// at its composition root, because surfaces meet there or at the catalogue
// and never at each other.
package app

import (
	"context"
	"strings"
	"unicode/utf8"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
)

// Card is one notification as the notification centre takes it.
type Card struct {
	Title    string
	Subtitle string
	Body     string
	// Reveal is a file a click on the card shows in Finder; empty, a click
	// does what the poster does by default. Only the native poster honours it.
	Reveal string
}

// Poster puts one card on this desk's notification centre.
type Poster interface {
	Post(ctx context.Context, c Card) error
}

// bodyWindow is how much of a Notice's body a card carries, in runes. A
// notification centre shows a few lines and folds the rest away, and an
// agent's whole output is chat's to carry, not a banner's.
const bodyWindow = 280

// Notifier is this surface as agentrun's Notifier port: each Notice posted
// as the card Render lays out.
type Notifier struct{ Poster Poster }

func (s Notifier) Notify(ctx context.Context, n agentrun.Notice) error {
	return s.Poster.Post(ctx, Render(n))
}

// Render lays a Notice out as a card: the heading as the title, the scope as
// the subtitle, and the body with the resume line under it. Which icon, which
// scope and which command are the Notice's; this is only where each one sits.
// A wave is RenderWave's.
func Render(n agentrun.Notice) Card {
	if n.Status == agentrun.NoticeWave {
		return RenderWave(n.Body)
	}
	body := clamp(strings.TrimSpace(n.Body))
	if line := n.Resume.Command(); line != "" {
		body = strings.TrimPrefix(body+"\n"+line, "\n")
	}
	return Card{Title: n.Heading(), Subtitle: n.Scope, Body: body}
}

// RenderWave lays the integrator's NOTIFY out as a card: its plain lines are
// the body, cut like any other, and the title says it is the wave's. Which
// lanes wait on the operator is chat's to rank; a banner only says to look.
// PLAN's labels are taken out, as chat's are.
func RenderWave(notify string) Card {
	return Card{Title: "🌊 Wave", Body: clamp(strings.TrimSpace(workloop.PlainWords(notify)))}
}

func clamp(body string) string {
	if utf8.RuneCountInString(body) > bodyWindow {
		return string([]rune(body)[:bodyWindow-1]) + "…"
	}
	return body
}

package app

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	workloop "github.com/morris-frank/cappy/internal/workloop/app"
)

// The state emoji a wave's lane and count are drawn with.
const (
	stateDone    = "✅"
	statePending = "🟡"
	stateFailed  = "🔴"
)

// waveStates are the state words a NOTIFY line may end its lane on, longest
// first so "half done" is never read as "done", each with the emoji it is
// drawn with. Done is merged; every other state waits on the operator.
var waveStates = []struct{ Word, Emoji string }{
	{"backend done", statePending},
	{"half done", statePending},
	{"blocked", stateFailed},
	{"done", stateDone},
}

type waveLane struct{ Name, State, Emoji, Question string }

// parseWaveLine reads one `<lane> - <state>[; <question>]` line. The separator
// may be a hyphen, en or em dash, and the question may follow any
// punctuation, because the integrator is a model and NOTIFY has held each.
func parseWaveLine(line string) (waveLane, bool) {
	for _, sep := range []string{" - ", " — ", " – "} {
		for at := 0; ; {
			i := strings.Index(line[at:], sep)
			if i < 0 {
				break
			}
			name, rest := strings.TrimSpace(line[:at+i]), line[at+i+len(sep):]
			at += i + len(sep)
			for _, s := range waveStates {
				tail, ok := strings.CutPrefix(rest, s.Word)
				if !ok || name == "" || (tail != "" && !strings.ContainsAny(tail[:1], " ;.,:")) {
					continue
				}
				question := strings.TrimSpace(strings.TrimLeft(tail, " ;.,:—–-"))
				return waveLane{Name: name, State: s.Word, Emoji: s.Emoji, Question: question}, true
			}
		}
	}
	return waveLane{}, false
}

// RenderWave turns NOTIFY's plain lines into the wave's Slack message, in
// mrkdwn: the title, then each lane waiting on the operator — blocked before
// half done — as its question in bold over its state line, then any line that
// is no lane as escaped text, then the done lanes quoted under one count. A
// done lane that asks something is drawn with the waiting ones, so no
// question is quoted away. The integrator never writes markup; every one of
// its words is escaped here, and PLAN's labels taken out (PlainWords).
func RenderWave(notify string) string {
	notify = workloop.PlainWords(notify)
	var blocked, pending, asked, merged []waveLane
	var loose []string
	for line := range strings.Lines(notify) {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		lane, ok := parseWaveLine(line)
		switch {
		case !ok:
			loose = append(loose, escape(line))
		case lane.Emoji == stateFailed:
			blocked = append(blocked, lane)
		case lane.Emoji == statePending:
			pending = append(pending, lane)
		case lane.Question != "":
			asked = append(asked, lane)
		default:
			merged = append(merged, lane)
		}
	}

	title := "🌊 *Wave*"
	switch lanes := len(blocked) + len(pending) + len(asked) + len(merged); lanes {
	case 0:
	case 1:
		title += " · 1 lane"
	default:
		title += " · " + strconv.Itoa(lanes) + " lanes"
	}
	if counts := waveCounts(len(asked)+len(merged), len(pending), len(blocked)); counts != "" {
		title += " · " + counts
	}
	parts := []string{title}
	for _, group := range [][]waveLane{blocked, pending, asked} {
		for _, lane := range group {
			state := lane.Emoji + " " + escape(lane.Name) + " · " + lane.State
			if lane.Question != "" {
				state = "❓ *" + escape(lane.Question) + "*\n" + state
			}
			parts = append(parts, state)
		}
	}
	if len(loose) > 0 {
		parts = append(parts, strings.Join(loose, "\n"))
	}
	if len(merged) > 0 {
		quoted := []string{"> " + stateDone + " " + strconv.Itoa(len(merged)) + " merged"}
		for _, lane := range merged {
			quoted = append(quoted, "> "+escape(lane.Name))
		}
		parts = append(parts, strings.Join(quoted, "\n"))
	}
	return fitText(strings.Join(parts, "\n\n"))
}

// waveCounts is "7 ✅ 1 🟡 1 🔴", each zero left out.
func waveCounts(done, pending, failed int) string {
	var parts []string
	for _, t := range []struct {
		n     int
		state string
	}{{done, stateDone}, {pending, statePending}, {failed, stateFailed}} {
		if t.n != 0 {
			parts = append(parts, strconv.Itoa(t.n)+" "+t.state)
		}
	}
	return strings.Join(parts, " ")
}

// maxTextRunes is where a wave is cut: Slack truncates a message's text past
// 40,000 characters and advises 4,000, and a wave longer than that is one
// nobody reads to its end anyway.
const maxTextRunes = 4000

// fitText is text whole under maxTextRunes, else cut at the last line break
// under it with a line saying how much was left out. mrkdwn's bold never
// spans a line here, so a cut at a line break leaves none open.
func fitText(text string) string {
	total := utf8.RuneCountInString(text)
	if total <= maxTextRunes {
		return text
	}
	const reserve = 64
	head := string([]rune(text)[:maxTextRunes-reserve])
	if nl := strings.LastIndexByte(head, '\n'); nl > 0 {
		head = head[:nl]
	}
	return fmt.Sprintf("%s\n_… %d more characters not shown_", head, total-utf8.RuneCountInString(head))
}

// Poster is chat.postMessage to a channel, not into a thread: the one call a
// wave needs, the same Web API method Reply spends.
type Poster interface {
	Post(ctx context.Context, channel, text string) error
}

// WaveNotifier is Slack as agentrun's Notifier port for a wave, posted once
// to Channel as RenderWave draws it. Every other Notice is not Slack's.
type WaveNotifier struct {
	Slack   Poster
	Channel string
}

func (w WaveNotifier) Notify(ctx context.Context, n agentrun.Notice) error {
	if n.Status != agentrun.NoticeWave {
		return nil
	}
	return w.Slack.Post(ctx, w.Channel, RenderWave(n.Body))
}

package app

import (
	"fmt"
	"strconv"
	"strings"
)

// The headline cards: Corpus, Loop, Burn, Quota, each its section's reading
// and never a second one, styled as the operator's usage page's cards — a
// label, a big number, and for Burn its pace sparkline filling the card's
// lower part, for Quota the dev's own seats as thin 5h/7d bars. A card nobody
// read is "?", never zero. Each card's Tone colours it from the same
// reading, so it says nothing the words do not.

// Card is one headline card. Spark is the readings the sparkline draws,
// oldest first, none drawing none; Seats are the Quota card's seats.
type Card struct {
	Name   string    `json:"name"`
	Value  string    `json:"value"`
	Note   string    `json:"note,omitempty"`
	Tip    string    `json:"tip,omitempty"`
	Tone   Tone      `json:"tone"`
	Spark  []float64 `json:"spark,omitempty"`
	Seats  []Seat    `json:"seats,omitempty"`
	Action string    `json:"action,omitempty"`
}

// Tone is a card's colour: none for a reading nobody took, then calm, ok,
// warning and bad.
type Tone string

const (
	ToneNone Tone = "none"
	ToneCalm Tone = "calm"
	ToneOK   Tone = "ok"
	ToneWarn Tone = "warn"
	ToneBad  Tone = "bad"
)

func (d Desk) cards(a Actions) []Card {
	corpus := Card{Name: "Corpus", Value: "?", Tone: ToneNone, Action: a.press("corpus.open", d.Corpus.Open), Tip: d.Corpus.OpenWhy}
	if c := d.Corpus; c.Read && !c.Swept.IsZero() {
		corpus.Value = c.Swept.Format("15:04")
		failed := 0
		for _, s := range c.Sources {
			if s.State == "failed" {
				failed++
			}
		}
		corpus.Note, corpus.Tone = "swept", ToneOK
		if failed > 0 {
			corpus.Note, corpus.Tone = fmt.Sprintf("%d failed", failed), ToneWarn
		}
	}
	loop := Card{Name: "Loop", Value: "?", Tone: ToneNone}
	if l := d.Loop; l.Read {
		switch l.Phase {
		case "supervising":
			loop.Value, loop.Note, loop.Tone = fmt.Sprint(l.Running), "running", ToneOK
			if l.Cap > 0 {
				loop.Value = fmt.Sprintf("%d / %d", l.Running, l.Cap)
			}
		case "working", "planning", "integrating", "sleeping", "idle":
			loop.Value, loop.Tone = strings.ToUpper(l.Phase[:1])+l.Phase[1:], ToneOK
			if l.Phase == "sleeping" || l.Phase == "idle" {
				loop.Tone = ToneCalm
			}
		}
		if !l.Next.IsZero() {
			loop.Note = strings.TrimPrefix(loop.Note+" · next "+l.Next.Local().Format("15:04"), " · ")
		}
	}
	return []Card{corpus, loop, d.burnCard(), d.quotaCard()}
}

// quotaCard is the dev's own seats: the most any measured one has left of its
// five hours as the number, since the rotation spends the roomiest, and each
// seat's 5h and 7d bars beneath. Ok from a quarter left, a warning above
// nothing, bad at nothing; "?" where no seat's five hours were measured.
func (d Desk) quotaCard() Card {
	q := Card{Name: "Quota", Value: "?", Tone: ToneNone, Seats: d.Claude.seats()}
	if d.Claude.Unread {
		q.Note = "rotation unread"
		return q
	}
	best, known := 0.0, false
	for _, s := range q.Seats {
		if len(s.Meters) > 0 && s.Meters[0].Known {
			best, known = max(best, s.Meters[0].Remaining), true
		}
	}
	if !known {
		return q
	}
	seats := strconv.Itoa(len(q.Seats)) + " seats"
	if len(q.Seats) == 1 {
		seats = "1 seat"
	}
	q.Value, q.Note, q.Tip, q.Tone = fmt.Sprintf("%.0f%%", best*100), "5h left", "the most any of your "+seats+" has left of its five hours", ToneBad
	switch {
	case best >= 0.25:
		q.Tone = ToneOK
	case best > 0.05:
		q.Tone = ToneWarn
	}
	return q
}

// burnCard is this machine's pace as a multiple and its readings as the
// sparkline. Ok at or under pace, a warning to half again over it, bad
// beyond.
func (d Desk) burnCard() Card {
	burn := Card{Name: "Burn", Value: "?", Tone: ToneNone}
	if d.Claude.Unread {
		burn.Note = "rotation unread"
	}
	if ratio, ok := d.burn(); ok {
		burn.Value, burn.Note, burn.Tone = ratio, "of pace", ToneBad
		switch b := d.Claude.Burn; {
		case b.Ratio <= 1:
			burn.Tone = ToneOK
		case b.Ratio <= 1.5:
			burn.Tone = ToneWarn
		}
		if len(d.Claude.Burn.Seen) >= 2 {
			burn.Spark = d.Claude.Burn.Seen
		}
	}
	return burn
}

// burn is the burn's ratio as the card and the tooltip both spell it, and
// whether anybody read it.
func (d Desk) burn() (string, bool) {
	if d.Claude.Unread || !d.Claude.Burn.Known {
		return "", false
	}
	return fmt.Sprintf("%.1f×", d.Claude.Burn.Ratio), true
}

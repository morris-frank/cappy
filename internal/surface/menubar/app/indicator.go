package app

import (
	"fmt"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The indicator: the tooltip's one mark, the header's word on the worker and
// the vault tile's line, in `cappy launch`'s words — the worker button's
// and the vault's status badge — so the desk has one spelling. Each reading
// has an unknown, and unknown is drawn, never as answering.

// WorkerReading is the desk's event stream's last word on the active worker.
// The zero value is unknown: the stream has neither connected nor failed.
type WorkerReading struct {
	Read bool
	// Err is why the stream failed; nil on a Read stream is one connected.
	Err error
}

// VaultReading is the team vault as the desk keeps it. The zero value is
// off: CAPPY_VAULT_URL unset.
type VaultReading struct {
	Kept bool
	// Synced is the last sync; zero is the first still pending.
	Synced time.Time
	// Err is why the last sync, or keeping the vault at all, failed.
	Err error
	// Copies are the conflict copies still in the checkout.
	Copies []string
}

// status is the header's word: nothing while the worker answers, "offline"
// with why while it does not, and unknown while nobody read it — never
// offline, since a stream not yet connected has not failed.
func (d Desk) status() Status {
	name := d.Worker
	if name == "" {
		name = "the worker"
	}
	switch {
	case !d.Reach.Read:
		return Status{Text: "unknown", State: "unknown", Detail: name + " not read yet"}
	case d.Reach.Err != nil:
		return Status{Text: "offline", State: "bad", Detail: name + " not answering: " + d.Reach.Err.Error()}
	}
	return Status{}
}

// vaultLine is the vault tile's word: a conflict named as the board names it
// first, because it waits on the dev, then a failure, its error the
// subtitle, then its last sync.
func vaultLine(v VaultReading) (word, subtitle string) {
	switch {
	case !v.Kept:
		return "off", ""
	case len(v.Copies) == 1:
		return "conflict", v.Copies[0]
	case len(v.Copies) > 1:
		return fmt.Sprintf("%d conflicts", len(v.Copies)), ""
	case v.Err != nil:
		return "failed", v.Err.Error()
	case v.Synced.IsZero():
		return "pending", ""
	}
	return "synced " + v.Synced.Format("15:04"), ""
}

// mark is the title's one glyph, status's word.
func mark(g theme.Glyphs, w WorkerReading, v VaultReading) string {
	return g.StatusMark(status(w, v))
}

// status is the worst of the two readings, unknown before the worker is read
// whatever the vault says.
func status(w WorkerReading, v VaultReading) string {
	word := "ok"
	switch {
	case !w.Read:
		word = "unknown"
	case w.Err != nil, v.Kept && v.Err != nil:
		word = "failed"
	case v.Kept && len(v.Copies) > 0:
		word = "changes"
	}
	return word
}

// mood is the icon's: Away while the worker is unread or failing or the vault
// failed, else Asking while a question is open, else Blinking.
func (d Desk) mood() Mood {
	switch st := status(d.Reach, d.Vault); {
	case st == "unknown" || st == "failed":
		return Away
	case len(d.Questions.Open) > 0:
		return Asking
	}
	return Blinking
}

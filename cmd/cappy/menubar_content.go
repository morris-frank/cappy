package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/okf"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// deskContent is what the popover's meetings read: the notes `cappy capture
// render` wrote into the vault root's meetings/, today's and earlier this
// week's, newest first, and what hosted custody holds of each, read through
// serve as the dev. A press opens through open and writes nothing else; a
// root nobody named draws no meetings, and a failure is a log line.
type deskContent struct {
	root func() string
	now  func() time.Time
	open func(ctx context.Context, target string) error
	// corpus is the corpus page's address, `cappy-corpus serve`'s `/`.
	corpus string
	// meeting is the document a note was rendered from, by its marioRender,
	// and false where serve answers none.
	meeting func(ctx context.Context, hash string) (meetingdomain.Meeting, bool)
	// transcript is the corpus page of a capture of these bytes, or "".
	transcript func(ctx context.Context, contentHash string) (string, error)
}

func (c deskContent) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		if root := c.root(); root != "" {
			d.Content = c.read(filepath.Join(root, "meetings"))
		}
		return d
	}
}

func (c deskContent) read(dir string) menubar.Content {
	ctx := context.Background()
	content := menubar.Content{Today: []menubar.Meeting{}, Week: []menubar.Meeting{}}
	if c.corpus != "" {
		content.Search = func(ctx context.Context) { c.press(ctx, "search the corpus page", c.open(ctx, c.corpus+"/")) }
	}
	entries, err := os.ReadDir(dir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		content.Unread = "No meetings rendered"
		return content
	case err != nil:
		content.Unread = "Meetings unreadable"
		return content
	}
	now := c.now()
	today, monday := now.Format(time.DateOnly), weekStart(now).Format(time.DateOnly)
	var names []string
	for _, e := range entries {
		// A note's name begins with its date, so a day before this week's
		// Monday, a day's slack for zones either side, is never read.
		if name := e.Name(); !e.IsDir() && strings.HasSuffix(name, ".md") && name >= weekStart(now).AddDate(0, 0, -1).Format(time.DateOnly) {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	slices.Reverse(names)
	for _, name := range names {
		path := filepath.Join(dir, name)
		data, err := os.ReadFile(path) //nolint:gosec // a note in the dev's own vault root
		if err != nil {
			continue
		}
		m, day := c.meetingRow(ctx, path, string(data), now.Location())
		switch {
		case day == today:
			content.Today = append(content.Today, m)
		case day >= monday && day < today:
			content.Week = append(content.Week, m)
		}
	}
	return content
}

// meetingRow is one note's row and the local day it happened on.
func (c deskContent) meetingRow(ctx context.Context, path, note string, zone *time.Location) (menubar.Meeting, string) {
	day := okf.Value(note, "date")
	m := menubar.Meeting{Title: okf.Value(note, "title"), Attendees: frontmatterList(note, "participants"), Held: []string{"note"}}
	// A note at date precision has no time to draw; its day is the menu's
	// header, so a row draws none.
	if at, err := time.Parse(time.RFC3339, okf.Value(note, "occurredAt")); err == nil {
		at = at.In(zone)
		day, m.When = at.Format(time.DateOnly), at.Format("15:04")
	}
	if on, err := time.ParseInLocation(time.DateOnly, day, zone); err == nil {
		m.Day = on
	}
	if m.Title == "" {
		m.Title = strings.TrimSuffix(filepath.Base(path), ".md")
	}
	m.Note = func(ctx context.Context) { c.press(ctx, "open a meeting note", c.open(ctx, path)) }
	hash := okf.Value(note, "marioRender")
	if hash != "" && c.corpus != "" {
		link := c.corpus + "/show?" + url.Values{"locator": {hash}}.Encode()
		m.Page = func(ctx context.Context) { c.press(ctx, "open a meeting's corpus page", c.open(ctx, link)) }
	}
	if hash == "" {
		return m, day // a note naming no document asks serve nothing
	}
	if meeting, ok := c.meeting(ctx, hash); ok {
		switch meeting.Availability().Transcript {
		case meetingdomain.HeldPresent:
			m.Held = append(m.Held, "transcript")
			if part, ok := meeting.CanonicalPart(meetingdomain.KindTranscript); ok {
				m.Transcript = func(ctx context.Context) {
					c.press(ctx, "open a meeting's transcript", c.openTranscript(ctx, part.ContentHash))
				}
			}
		case meetingdomain.HeldExpected:
			m.Held = append(m.Held, "transcript pending")
		}
	}
	return m, day
}

// openTranscript looks for the capture only when pressed: custody is scanned
// whole, too much to do every time the menu is drawn.
func (c deskContent) openTranscript(ctx context.Context, contentHash string) error {
	path, err := c.transcript(ctx, contentHash)
	if err != nil {
		return err
	}
	if path == "" {
		return fmt.Errorf("transcript %s is not one serve answers you", contentHash)
	}
	return c.open(ctx, path)
}

func (deskContent) press(ctx context.Context, what string, err error) {
	if err != nil {
		slog.WarnContext(ctx, "desk: "+what, "err", err)
	}
}

// weekStart is the Monday of t's week, at midnight.
func weekStart(t time.Time) time.Time {
	y, mo, d := t.Date()
	return time.Date(y, mo, d-(int(t.Weekday())+6)%7, 0, 0, 0, 0, t.Location())
}

// frontmatterList reads a list the note renderer wrote, `key:` then one
// `  - "value"` per line; okf.Value reads scalars alone.
func frontmatterList(note, key string) []string {
	var out []string
	in := false
	for _, line := range strings.Split(note, "\n") {
		switch {
		case line == key+":":
			in = true
		case in && strings.HasPrefix(line, "  - "):
			out = append(out, strings.Trim(strings.TrimPrefix(line, "  - "), `"`))
		case in:
			return out
		}
	}
	return out
}

// newDeskContent reads meeting documents and custody through serve, at
// corpusPage, as the dev, with corpus-status's token source; nothing on this
// machine.
func newDeskContent(opens deskOpens) deskContent {
	c := deskContent{
		root: func() string { return strings.TrimSpace(os.Getenv(envVaultDir)) },
		now:  time.Now,
		open: opens.browse,
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		cfg = config.Config{}
	}
	c.corpus = corpusPage(cfg.Fetch, os.Getenv)
	remote := func(ctx context.Context) (corpusCustody, error) { return corpusSource(ctx, cfg.Fetch, os.Getenv) }
	c.meeting = documentReader(time.Now, func(ctx context.Context, hash string) ([]byte, error) {
		r, err := remote(ctx)
		if err != nil {
			return nil, err
		}
		return r.document(ctx, hash)
	})
	c.transcript = func(ctx context.Context, contentHash string) (string, error) {
		r, err := remote(ctx)
		if err != nil {
			return "", err
		}
		return transcriptPage(ctx, r, c.corpus, contentHash)
	}
	return c
}

// documentReader decodes each document once: one is addressed by its bytes,
// so what it says never changes. One not answered is asked again after
// documentRetry, as a sweep may have brought it, not at every menu draw.
func documentReader(now func() time.Time, read func(ctx context.Context, hash string) ([]byte, error)) func(context.Context, string) (meetingdomain.Meeting, bool) {
	var mu sync.Mutex
	held := map[string]meetingdomain.Meeting{}
	missed := map[string]time.Time{}
	return func(ctx context.Context, hash string) (meetingdomain.Meeting, bool) {
		mu.Lock()
		defer mu.Unlock()
		if m, ok := held[hash]; ok {
			return m, true
		}
		if at, ok := missed[hash]; ok && now().Sub(at) < documentRetry {
			return meetingdomain.Meeting{}, false
		}
		data, err := read(ctx, hash)
		if err != nil {
			missed[hash] = now()
			return meetingdomain.Meeting{}, false
		}
		stored, err := contract.Decode(hash, data)
		if err != nil {
			missed[hash] = now()
			return meetingdomain.Meeting{}, false
		}
		delete(missed, hash)
		held[hash] = stored.Meeting
		return stored.Meeting, true
	}
}

// documentRetry is how long a document serve did not answer is not asked
// for again.
const documentRetry = 10 * time.Minute

// transcriptPage is the corpus page's view of a capture of contentHash the dev
// may read, found in serve's capture listing, or "".
func transcriptPage(ctx context.Context, remote corpusCustody, corpus, contentHash string) (string, error) {
	var held holdings
	if err := remote.hosted.Read(ctx, corpusPrefix+"/custody", nil, &held); err != nil {
		return "", err
	}
	for _, capture := range held.Captures {
		if capture.ContentHash == contentHash {
			return corpus + "/view?" + url.Values{"key": {capture.Key}}.Encode(), nil
		}
	}
	return "", nil
}

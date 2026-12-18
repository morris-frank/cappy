package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
	"github.com/morris-frank/cappy/internal/surface/notification/adapter/usernotifications"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

// deskExplain is the menu bar's drop-to-explain: a text or Markdown file
// dropped on the icon, or on the popover's drop zone, is posted to the
// worker's `speech-narrate`, its audio written beside it as `cappy speech
// narrate <file>` writes it, and a notification says so, a click on it
// showing the audio in Finder. **Nothing plays**: the operator opens the file.
//
// Whatever it ends in is one card and one log record, and never the text.
type deskExplain struct {
	w *worker
	// cards is the desk's notification centre; nil where it has none, and the
	// log alone then says how a drop ended.
	cards notificationapp.Poster
	// downloads and client are where a web drop is fetched to and with;
	// empty and nil are ~/Downloads and an httpx client.
	downloads string
	client    *http.Client
}

func newDeskExplain(ctx context.Context, w *worker) deskExplain {
	poster, err := usernotifications.New()
	if err != nil {
		slog.InfoContext(ctx, "board: a dropped file's outcome is logged only", "err", err)
		poster = nil
	}
	return deskExplain{w: w, cards: poster}
}

// explainable is what a drop may be: text or Markdown by its name, and text by
// its first bytes, so a binary file named .md is refused too. Anything wider
// is a decision about what narrate reads, not a looser check here.
var explainable = map[string]bool{".md": true, ".markdown": true, ".txt": true, "": true}

// errNotText refuses a drop explainable does not admit.
var errNotText = errors.New("only text and Markdown files can be explained")

// File explains path, telling report each step as the popover says it:
// narrating only once read admits the file, then done or why not. The
// popover's drop zone calls it as the icon's drop does.
func (d deskExplain) File(ctx context.Context, path string, report func(menubar.Dropped)) error {
	name := filepath.Base(path)
	raw, err := d.read(path)
	if err != nil {
		slog.InfoContext(ctx, "board: a dropped file was refused", "ext", filepath.Ext(path), "err", err)
		report(menubar.Dropped{Name: name, State: menubar.DropRefused, Reason: err.Error()})
		d.card(ctx, notificationapp.Card{Title: name + " not explained", Body: err.Error()})
		return err
	}
	report(menubar.Dropped{Name: name, State: menubar.DropNarrating})
	out, err := d.narrate(ctx, path, raw)
	if err != nil {
		slog.ErrorContext(ctx, "board: the explanation failed", "chars", len([]rune(raw)), "err", err)
		const why = "The worker could not narrate it; cappy's log says why."
		report(menubar.Dropped{Name: name, State: menubar.DropFailed, Reason: why})
		d.card(ctx, notificationapp.Card{Title: name + " not explained", Body: why})
		return err
	}
	slog.InfoContext(ctx, "board: explained a dropped file", "audio", out)
	report(menubar.Dropped{Name: name, State: menubar.DropDone, Path: out})
	d.card(ctx, notificationapp.Card{Title: "Explained " + name, Body: filepath.Base(out) + " is beside it.", Reveal: out})
	return nil
}

func (d deskExplain) read(path string) (string, error) {
	if !explainable[strings.ToLower(filepath.Ext(path))] {
		return "", errNotText
	}
	raw, err := os.ReadFile(path) //nolint:gosec // the file the operator dropped
	if err != nil {
		return "", err
	}
	if !strings.HasPrefix(http.DetectContentType(raw), "text/plain") {
		return "", errNotText
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", errors.New("the file is empty")
	}
	return string(raw), nil
}

// narrate is the worker's audio for raw written beside path, named as
// spokenCmd names it.
func (d deskExplain) narrate(ctx context.Context, path, raw string) (string, error) {
	op, err := launchpadapp.ExplainDrop.Operation()
	if err != nil {
		return "", err
	}
	s, err := askSpoken(ctx, d.w, op, raw)
	if err != nil {
		return "", err
	}
	out := strings.TrimSuffix(path, filepath.Ext(path)) + "." + s.Format
	if err := atomicfile.Replace(out, s.Audio, 0o600); err != nil {
		return "", fmt.Errorf("write %s: %w", out, err)
	}
	return out, nil
}

func (d deskExplain) card(ctx context.Context, c notificationapp.Card) {
	if d.cards == nil {
		return
	}
	if err := d.cards.Post(ctx, c); err != nil {
		slog.WarnContext(ctx, "board: the explanation's notification could not be posted", "err", err)
	}
}

// with is desk's popover taking a drop as File: a path as itself, and a web
// drop's URL, which has no path, fetched into ~/Downloads under its own name
// first, so its audio lands there beside it.
func (d deskExplain) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		m := desk()
		m.Drop = func(ctx context.Context, target string, report func(menubar.Dropped)) {
			file, err := d.local(ctx, target)
			if err != nil {
				slog.WarnContext(ctx, "board: a web drop could not be fetched", "err", httpx.RedactErr(err))
				report(menubar.Dropped{Name: path.Base(target), State: menubar.DropFailed, Reason: "Cappy could not download it."})
				d.card(ctx, notificationapp.Card{Title: "Drop not explained", Body: "Cappy could not download it."})
				return
			}
			_ = d.File(ctx, file, report)
		}
		return m
	}
}

// local is target as a file: a path is itself, and an http(s) URL its body
// written to downloads under the URL's last segment.
func (d deskExplain) local(ctx context.Context, target string) (string, error) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return target, nil
	}
	name := path.Base(u.Path)
	if name == "/" || name == "." {
		name = "dropped.txt"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return "", err
	}
	client := d.client
	if client == nil {
		client = httpx.New(httpx.WithTimeout(time.Minute))
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("download: %s", resp.Status)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxWebDrop))
	if err != nil {
		return "", err
	}
	dir := d.downloads
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, "Downloads")
	}
	out := filepath.Join(dir, name)
	return out, atomicfile.Replace(out, body, 0o600)
}

// maxWebDrop bounds a web drop's download: narrate reads text, and no text
// worth hearing is larger.
const maxWebDrop = 8 << 20

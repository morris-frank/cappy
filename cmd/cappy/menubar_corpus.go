package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/platform/config"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// corpusEvery is how often the menu's Corpus section asks serve; the sweep it
// reports runs hourly at most.
const corpusEvery = time.Minute

// corpusStatus is serve's corpus-status answer, decoded into the desk's own
// values for corpusPrefix's reason. Swept false, or a null SweptAt, is
// unknown, never zero; the row's meeting count is not read.
type corpusStatus struct {
	Swept   bool       `json:"swept"`
	SweptAt *time.Time `json:"sweptAt"`
	Sources []struct {
		Source string `json:"source"`
		State  string `json:"state"`
	} `json:"sources"`
}

// deskCorpus is the menu's Corpus section: serve's corpus-status row, read as
// the dev as `cappy capture render` reads serve. A refused or failed read is unknown again, never the last reading.
// Its strip card opens page, the corpus page at corpusPage, in the browser;
// it writes nothing, so no address is no press.
type deskCorpus struct {
	read func(ctx context.Context) (corpusStatus, error)
	open func(ctx context.Context, page string) error
	page string

	mu   sync.Mutex
	held menubar.CorpusReading
}

func newDeskCorpus(getenv func(string) string, browse func(ctx context.Context, url string) error) *deskCorpus {
	page := ""
	if cfg, err := config.LoadFromDataDir(); err == nil {
		page = corpusPage(cfg.Fetch, getenv)
	}
	return &deskCorpus{read: func(ctx context.Context) (corpusStatus, error) {
		var status corpusStatus
		cfg, err := config.LoadFromDataDir()
		if err != nil {
			return status, err
		}
		remote, err := corpusSource(ctx, cfg.Fetch, getenv)
		if err != nil {
			return status, err
		}
		return status, remote.hosted.Read(ctx, corpusPrefix+"/status", nil, &status)
	}, open: browse, page: page}
}

func (c *deskCorpus) with(desk func() menubar.Desk) func() menubar.Desk {
	return func() menubar.Desk {
		d := desk()
		c.mu.Lock()
		d.Corpus = c.held
		c.mu.Unlock()
		if c.page == "" {
			d.Corpus.OpenWhy = "No corpus address"
			return d
		}
		d.Corpus.Open = func(ctx context.Context) {
			if err := c.open(ctx, c.page+"/"); err != nil {
				slog.WarnContext(ctx, "desk: open the corpus page", "err", err)
			}
		}
		return d
	}
}

func (c *deskCorpus) refresh(ctx context.Context) {
	status, err := c.read(ctx)
	var reading menubar.CorpusReading
	if err == nil {
		reading = menubar.CorpusReading{Read: true}
		if status.Swept && status.SweptAt != nil {
			reading.Swept = status.SweptAt.Local()
		}
		for _, s := range status.Sources {
			reading.Sources = append(reading.Sources, menubar.CorpusSource{Name: s.Source, State: s.State})
		}
	}
	c.mu.Lock()
	c.held = reading
	c.mu.Unlock()
}

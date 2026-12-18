package main

import (
	"cmp"
	"context"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/favicon"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// newIconReader is the one door a site's icon is read through, a variable,
// as newLinkFetcher is, so tests can reach a loopback server the real dialer
// refuses.
var newIconReader = func() *favicon.Client { return favicon.New() }

// iconReaders is how many sites a pass asks for an icon at once.
const iconReaders = 8

// feedSites are the sites a feeds pass's documents named: every publisher's
// host, and, per entry's locator, the publisher's where the feed named one
// its link is not on — Google News's <source url> beside a news.google.com
// link. Every entry a document carries is counted, not only the new ones, so
// a pass is also the backfill for what was captured before icons were read.
// Titles are each feed's own title, per name, where its document gave one
// that names it: a Google News search titles itself by its query, which
// reads worse than the name config.toml gave it. Sites are each feed's own
// host, per name, the site its publication badge draws the icon of.
type feedSites struct {
	hosts      map[string]bool
	publishers map[string]string
	titles     map[string]string
	sites      map[string]string
}

func newFeedSites() feedSites {
	return feedSites{hosts: map[string]bool{}, publishers: map[string]string{}, titles: map[string]string{}, sites: map[string]string{}}
}

func (s feedSites) add(name, feedURL string, doc feed.Document) {
	if site := favicon.Host(feedURL); site != "" {
		s.hosts[site], s.sites[name] = true, site
	}
	if doc.Title != "" && favicon.Host(feedURL) != "news.google.com" {
		s.titles[name] = doc.Title
	}
	for _, e := range doc.Entries {
		linked := favicon.Host(e.Link)
		host := cmp.Or(favicon.Host(e.Source), linked)
		if host == "" {
			continue
		}
		s.hosts[host] = true
		if host != linked {
			s.publishers[feedLocator(name, e.GUID)] = host
		}
	}
}

func feedLocator(name, guid string) string { return "feeds/" + name + "/" + guid }

// recordFeedIcons reads the icon of each of sites' hosts that is due and
// records which are held. An icon is the page's ornament, never custody: a
// site that answers none, or a write that fails, is logged and costs the
// pass nothing.
func recordFeedIcons(ctx context.Context, data objectstore.Store, sites feedSites, now time.Time) {
	icons, reader := favicon.NewWriter(data), newIconReader()
	checked := map[string]bool{}
	var mu sync.Mutex
	hosts := make(chan string)
	var wg sync.WaitGroup
	for range iconReaders {
		wg.Go(func() {
			for host := range hosts {
				held, err := refreshIcon(ctx, icons, reader, host, now)
				if err != nil {
					slog.WarnContext(ctx, "feeds: a site's icon was not recorded", "host", host, "err", err)
					continue
				}
				mu.Lock()
				checked[host] = held
				mu.Unlock()
			}
		})
	}
	for _, host := range slices.Sorted(maps.Keys(sites.hosts)) {
		hosts <- host
	}
	close(hosts)
	wg.Wait()
	if err := icons.Merge(ctx, sites.publishers, sites.titles, sites.sites, checked); err != nil {
		slog.WarnContext(ctx, "feeds: the icon index was not recorded", "err", err)
	}
}

// pageIcons is the corpus page's Icons over the data root the feeds pass
// wrote, answering only an icon that is a raster image.
// Its index is held until the corpus index reloads (serve_cache.go).
type pageIcons struct {
	store  favicon.Store
	corpus teamCorpus
}

func (p pageIcons) Index(ctx context.Context) (corpusapp.IconIndex, error) {
	at := p.corpus.cachedIndex(ctx)
	var held *corpusapp.IconIndex
	p.corpus.cache.held(at, func() { held = p.corpus.cache.icons })
	if held != nil {
		return *held, nil
	}
	read, err := p.read(ctx)
	if err == nil {
		p.corpus.cache.held(at, func() { p.corpus.cache.icons = &read })
	}
	return read, err
}

func (p pageIcons) read(ctx context.Context) (corpusapp.IconIndex, error) {
	index, err := p.store.Index(ctx)
	held := map[string]bool{}
	for _, host := range index.Held {
		held[host] = true
	}
	return corpusapp.IconIndex{Sites: index.Sites, Held: held, Titles: index.Titles}, err
}

func (p pageIcons) Icon(ctx context.Context, host string) (corpusapp.Icon, bool, error) {
	icon, found, err := p.store.Icon(ctx, host)
	if err != nil || !found || !icon.Held() || !favicon.Raster(icon.MediaType) {
		return corpusapp.Icon{}, false, err
	}
	return corpusapp.Icon{MediaType: icon.MediaType, Data: icon.Data}, true, nil
}

// refreshIcon asks host for its icon where the one held is due, keeping a
// held icon a later ask failed to replace, and says whether one is held.
func refreshIcon(ctx context.Context, icons favicon.Writer, reader *favicon.Client, host string, now time.Time) (bool, error) {
	prior, found, err := icons.Icon(ctx, host)
	if err != nil {
		return false, err
	}
	if found && !prior.Due(now) {
		return prior.Held(), nil
	}
	icon := reader.Read(ctx, host, now)
	if !icon.Held() && prior.Held() {
		prior.CheckedAt, prior.Failed = now, icon.Failed
		icon = prior
	}
	if !icon.Held() {
		slog.InfoContext(ctx, "feeds: a site answered no icon", "host", host, "why", icon.Failed)
	}
	return icon.Held(), icons.PutIcon(ctx, icon)
}

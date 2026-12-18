package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/spf13/cobra"

	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

const feedsResultVersion = 1

// errNoFeeds is a config.toml listing no [[feeds]]: nothing to read, which a
// typed `capture pull feeds` says and the sweep counts as not consulted.
var errNoFeeds = errors.New("no [[feeds]] listed")

// feedName is what a feed's name may be, because it is a store key.
var feedName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]*$`)

type feedsOptions struct{ asJSON bool }

// newFeedsCmd builds `cappy-corpus capture pull feeds`: every public RSS or Atom feed
// config.toml's [[feeds]] lists, read with no credential.
//
// Custody per entry is the entry as its feed stated it, under
// feeds/<name>/<guid>; a feed's watermark (feed.Watermark) moves only after
// every new entry of a pass is held, so a re-run captures only what is new
// and a failed one asks again. A feed marked fulltext also has each new
// entry's article copied through captureLink, as a link capture of its
// own: that copy is the operator's decision per feed. Beside it only each
// publishing site's icon is read, once a month at most (recordFeedIcons). A
// bare `capture pull` runs it too: see sweepFeeds.
func newFeedsCmd() *cobra.Command {
	var opts feedsOptions
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-feeds")
	cli.Reads(cmd, string(intakedomain.SourceKindFeed), feed.KindEntry)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		_, err := pullFeeds(cmd.Context(), opts, cmd.OutOrStdout(), cmd.ErrOrStderr())
		return err
	}
	cmd.Flags().BoolVar(&opts.asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	return cmd
}

// sweepFeeds is `capture pull feeds` as a row of the sweep. There is no credential
// to lack, so a listed feed is always consulted; a list with none in it is
// the one way the row reads nothing, and that is not a feed failing.
func sweepFeeds(ctx context.Context, _ *cobra.Command, stdout, stderr io.Writer) (*ingestCounts, error) {
	result, err := pullFeeds(ctx, feedsOptions{}, stdout, stderr)
	if errors.Is(err, errNoFeeds) {
		return nil, fmt.Errorf("%w: %w", errNotConsulted, err)
	}
	if len(result.Feeds) == 0 {
		return nil, err
	}
	counts := &ingestCounts{captured: result.newEntries()}
	for _, f := range result.Feeds {
		counts.read += f.Found
	}
	return counts, err
}

// pullFeeds captures, says what each feed came to — the feeds held as well
// as the ones lost — and then returns the pass's error, if it has one.
func pullFeeds(ctx context.Context, opts feedsOptions, stdout, stderr io.Writer) (feedsResult, error) {
	result, err := captureFeeds(ctx)
	if len(result.Feeds) == 0 {
		return result, err
	}
	if renderErr := renderFeeds(ctx, result, opts, stdout, stderr); renderErr != nil {
		return result, renderErr
	}
	return result, err
}

// feedsResult is the --json payload and the human summary's source.
type feedsResult struct {
	SchemaVersion int          `json:"schemaVersion"`
	Feeds         []feedResult `json:"feeds"`
}

// feedResult is one feed's pass. Failed is why it was lost, where it was.
type feedResult struct {
	Name     string         `json:"name"`
	Found    int            `json:"found"`
	New      int            `json:"new"`
	Outcomes map[string]int `json:"outcomes,omitempty"`
	Articles int            `json:"articles,omitempty"`
	Failed   string         `json:"failed,omitempty"`
}

func (r feedsResult) newEntries() (n int) {
	for _, f := range r.Feeds {
		n += f.New
	}
	return n
}

func (r feedsResult) articles() (n int) {
	for _, f := range r.Feeds {
		n += f.Articles
	}
	return n
}

func (r feedsResult) failed() (names []string) {
	for _, f := range r.Feeds {
		if f.Failed != "" {
			names = append(names, f.Name)
		}
	}
	return names
}

func (r feedsResult) summary() string {
	return fmt.Sprintf("%d feeds read, %d new entries, %d articles copied, %d feeds failed",
		len(r.Feeds)-len(r.failed()), r.newEntries(), r.articles(), len(r.failed()))
}

// captureFeeds reads every listed feed in turn, one run for the pass. A feed
// that fails is named and the rest are still read; the partial-success rule
// is the sweep's, read across feeds instead of tenants.
func captureFeeds(ctx context.Context) (feedsResult, error) {
	pass, err := openFeedsPass()
	if err != nil {
		return feedsResult{}, err
	}
	result, outputs, first, err := pass.read(ctx)
	if err != nil {
		return result, err
	}
	recordFeedIcons(ctx, pass.data, pass.sites, time.Now().UTC())
	sortFeedTopics(ctx, pass.data)

	failed := result.failed()
	runErr := feedsOutcome(failed, len(pass.feeds), first)
	recordFeedsRun(ctx, pass.recorder, pass.runID, pass.startedAt, outputs, runErr)
	if len(failed) < len(pass.feeds) && runtime.Detect() == runtime.Workstation {
		return result, nil
	}
	return result, runErr
}

// feedsPass is what one pass over the listed feeds reads with and records to.
type feedsPass struct {
	feeds      []config.Feed
	data       objectstore.Store
	recorder   *runlogapp.Recorder
	runID      runlogdomain.RunID
	startedAt  time.Time
	extraction zoteroExtraction
	sites      feedSites
}

// openFeedsPass loads and checks the list, then opens the data store and
// the run. An extractor that cannot be had is no refusal: the pass holds
// documents unprojected and says why.
func openFeedsPass() (feedsPass, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return feedsPass{}, err
	}
	if err := checkFeeds(cfg.Feeds); err != nil {
		return feedsPass{}, err
	}
	data, err := dataStore()
	if err != nil {
		return feedsPass{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return feedsPass{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return feedsPass{}, err
	}
	pass := feedsPass{
		feeds:     cfg.Feeds,
		data:      data,
		recorder:  recorder,
		runID:     runlogdomain.RunID(runID),
		startedAt: time.Now().UTC(),
		sites:     newFeedSites(),
	}
	if pass.extraction.extractor, err = newExtractor(); err != nil {
		pass.extraction.absent = err.Error()
	}
	return pass, nil
}

// read captures each feed in turn, naming a lost one and reading on. It
// returns the first feed's error beside the result, and an error of its own
// only when ctx ends the pass.
func (p feedsPass) read(ctx context.Context) (result feedsResult, outputs []runlogapp.Artifact, first, err error) {
	client := feed.New()
	for _, f := range p.feeds {
		if err := ctx.Err(); err != nil {
			return result, outputs, first, err
		}
		pass, written, err := feedPass(ctx, client, p.extraction, p.data, p.runID, f, p.sites)
		outputs = append(outputs, written...)
		if err != nil {
			// One ERROR record per feed lost, under every profile.
			slog.ErrorContext(ctx, "feeds: a feed was not captured", "feed", f.Name, "err", err)
			pass.Failed = err.Error()
			if first == nil {
				first = err
			}
		}
		result.Feeds = append(result.Feeds, pass)
	}
	return result, outputs, first, nil
}

// feedsOutcome is the pass's error from the feeds it lost: none, the first
// feed's own error when every one was lost, else a count naming them.
func feedsOutcome(failed []string, feeds int, first error) error {
	switch {
	case len(failed) == 0:
		return nil
	case len(failed) == feeds:
		return first
	default:
		return fmt.Errorf("%d of %d feeds failed (%s)", len(failed), feeds, strings.Join(failed, ", "))
	}
}

// checkFeeds refuses a list a pass could not key: a name that is not a
// lowercase slug or is listed twice, or a url that is not http(s).
func checkFeeds(feeds []config.Feed) error {
	if len(feeds) == 0 {
		return cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("%w in %s", errNoFeeds, config.FileName))
	}
	seen := map[string]bool{}
	for _, f := range feeds {
		u, err := url.Parse(f.URL)
		switch {
		case !feedName.MatchString(f.Name):
			return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s: feed name %q is not a lowercase slug", config.FileName, f.Name))
		case seen[f.Name]:
			return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s: feed %q is listed twice", config.FileName, f.Name))
		case err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "":
			return cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s: feed %q has no http(s) url", config.FileName, f.Name))
		}
		seen[f.Name] = true
	}
	return nil
}

func feedWatermarkKey(name string) string { return "watermarks/feeds/" + name + ".watermark" }

// feedPass captures one feed's new entries, copies their articles where the
// feed is fulltext, and only then moves its watermark. An article that is a
// document that could not be converted is held unprojected, one line saying why.
// Every entry the document carries is counted into sites.
func feedPass(ctx context.Context, client *feed.Client, extraction zoteroExtraction, data objectstore.Store, runID runlogdomain.RunID, f config.Feed, sites feedSites) (feedResult, []runlogapp.Artifact, error) {
	result := feedResult{Name: f.Name, Outcomes: map[string]int{}}
	watermark, doc, err := fetchFeed(ctx, client, data, f)
	if err != nil {
		return result, nil, err
	}
	sites.add(f.Name, f.URL, doc)
	entries := doc.Entries
	result.Found = len(entries)
	fresh := watermark.New(entries)
	result.New = len(fresh)

	pass := feedCapture{store: artifactstore.New(data, blocklistPepper()), data: data, extraction: extraction, ids: intakeidgen.New(), runID: runID, feed: f, capturedAt: time.Now().UTC()}
	var outputs []runlogapp.Artifact
	for _, entry := range fresh {
		if err := pass.entry(ctx, entry, &result); err != nil {
			return result, outputs, err
		}
		if !f.Fulltext || entry.Link == "" {
			continue
		}
		projections, err := pass.article(ctx, entry, &result)
		if err != nil {
			return result, outputs, err
		}
		outputs = append(outputs, projections...)
	}
	return result, outputs, advanceFeedWatermark(ctx, data, f.Name, watermark, entries)
}

// fetchFeed reads a feed's watermark, then fetches its document.
func fetchFeed(ctx context.Context, client *feed.Client, data objectstore.Store, f config.Feed) (feed.Watermark, feed.Document, error) {
	watermark, err := readFeedWatermark(ctx, data, feedWatermarkKey(f.Name))
	if err != nil {
		return watermark, feed.Document{}, err
	}
	doc, err := client.Fetch(ctx, f.URL)
	return watermark, doc, err
}

// feedCapture is what one feed pass captures its entries and articles into.
type feedCapture struct {
	store      artifactstore.Store
	data       objectstore.Store
	extraction zoteroExtraction
	ids        intakeidgen.Generator
	runID      runlogdomain.RunID
	feed       config.Feed
	capturedAt time.Time
}

// entry captures one fresh entry and tallies its outcome.
func (p feedCapture) entry(ctx context.Context, entry feed.Entry, result *feedResult) error {
	body, err := entry.Bytes()
	if err != nil {
		return err
	}
	id, err := p.ids.NewIntakeID()
	if err != nil {
		return err
	}
	association := intakedomain.Association{Title: entry.Title, SourceURL: entry.Link, Summary: entry.PlainSummary()}
	if !entry.Published.IsZero() {
		association.OccurredAt = entry.Published
		association.OccurredAtSource = intakedomain.DateSourceProvided
		association.OccurredAtPrecision = intakedomain.DatePrecisionDateTime
	}
	stored, err := p.store.Put(ctx, artifactstore.Request{
		IntakeID:     id,
		RunID:        intakedomain.RunRef(p.runID),
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindFeed, Locator: "feeds/" + p.feed.Name + "/" + entry.GUID},
		ArtifactKind: feed.KindEntry,
		MediaType:    feed.MediaTypeEntry,
		CapturedAt:   p.capturedAt,
		Association:  association,
		Body:         bytes.NewReader(body),
		// A feed that revises an entry it already published is a new
		// capture beside the one held, never a refusal stopping the rest.
		OnChanged: artifactstore.OnChangedCapture,
	})
	if err != nil {
		return err
	}
	noteStored(ctx, stored)
	result.Outcomes[string(stored.Outcome)]++
	return nil
}

// article captures an entry's linked article and projects it. A document
// that could not be converted is held unprojected, one warning and no error.
func (p feedCapture) article(ctx context.Context, entry feed.Entry, result *feedResult) ([]runlogapp.Artifact, error) {
	article, err := captureLink(ctx, p.store, p.runID, entry.Link)
	if err != nil {
		return nil, fmt.Errorf("article %s: %w", entry.Link, err)
	}
	result.Articles++
	var extractor *extractapp.Extractor
	if article.Intake.Artifact.Kind == intakedomain.KindDocument {
		if p.extraction.extractor == nil {
			slog.WarnContext(ctx, "feeds: an article was held but not converted", "feed", p.feed.Name, "article", entry.Link, "why", p.extraction.absent)
			return nil, nil
		}
		extractor = p.extraction.extractor
	}
	projections, _, err := projectLink(ctx, extractor, projectionStore{p.data}, p.store, string(p.runID), article)
	if err != nil && extractor != nil {
		slog.WarnContext(ctx, "feeds: an article was held but not converted", "feed", p.feed.Name, "article", entry.Link, "why", err)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("article %s: %w", entry.Link, err)
	}
	return projections, nil
}

// advanceFeedWatermark moves a feed's watermark past every entry fetched.
func advanceFeedWatermark(ctx context.Context, data objectstore.Store, name string, watermark feed.Watermark, entries []feed.Entry) error {
	position, err := json.Marshal(watermark.Advance(entries))
	if err != nil {
		return err
	}
	return writePosition(ctx, data, feedWatermarkKey(name), append(position, '\n'))
}

// readFeedWatermark is readVersion for a feed: none is a first pass.
func readFeedWatermark(ctx context.Context, store objectstore.Store, key string) (feed.Watermark, error) {
	var watermark feed.Watermark
	object, err := store.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return watermark, nil
	}
	if err != nil {
		return watermark, fmt.Errorf("read watermark: %w", err)
	}
	if err := json.Unmarshal(object.Data, &watermark); err != nil {
		return watermark, fmt.Errorf("parse watermark %s: %w", key, err)
	}
	return watermark, nil
}

func renderFeeds(ctx context.Context, result feedsResult, opts feedsOptions, stdout, stderr io.Writer) error {
	result.SchemaVersion = feedsResultVersion
	if opts.asJSON {
		status := console.StatusOK
		if len(result.failed()) > 0 {
			status = console.StatusPartial
		}
		return console.Result{
			Operation: "capture-pull-feeds",
			Status:    status,
			Summary:   result.summary(),
			Data:      result,
		}.WriteJSON(stdout)
	}
	out := theme.NewWriter(stderr)
	lines := cliLines(ctx, stderr)
	for _, f := range result.Feeds {
		if f.Failed != "" {
			cli.Writef(out, "%s\n", lines.Caution("cappy-corpus", f.Name+": "+f.Failed))
		}
	}
	cli.Writef(out, "%s\n", lines.Result("cappy-corpus", result.summary(), ""))
	return nil
}

func recordFeedsRun(ctx context.Context, recorder *runlogapp.Recorder, runID runlogdomain.RunID, startedAt time.Time, outputs []runlogapp.Artifact, runErr error) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario feeds",
		InvocationSummary: "cappy-corpus capture pull feeds",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Outputs:           outputs,
	}
	// A run that cannot be recorded does not undo the captures it stored.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}

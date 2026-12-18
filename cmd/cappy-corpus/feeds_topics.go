package main

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/feedtopic"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// newFeedTopicDecider is the model the sorting step asks, a variable so a
// test drives the step without a paid call.
var newFeedTopicDecider = func(apiKey string) llmapp.Decider { return llmopenrouter.New(apiKey) }

// feedSorters is how many entries the sorting step asks about at once.
const feedSorters = 8

// sortFeedTopics sorts every held feed entry not yet sorted under the
// current topics, so a pass is also the backfill. Like the icons, a topic is
// the page's reading aid and never custody: no key, a failed ask or a failed
// write is logged and costs the feeds pass nothing.
func sortFeedTopics(ctx context.Context, data objectstore.Store) {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		slog.WarnContext(ctx, "feeds: no entry was sorted under a topic", "err", err)
		return
	}
	sorter := llmapp.NewFeedSorter(newFeedTopicDecider(apiKey))
	store := feedtopic.NewWriter(data)
	held, err := store.All(ctx)
	if err != nil {
		slog.WarnContext(ctx, "feeds: no entry was sorted under a topic", "err", err)
		return
	}
	projection, err := projectDocuments(ctx, data, artifactstore.New(data, blocklistPepper()), nil)
	if err != nil {
		slog.WarnContext(ctx, "feeds: no entry was sorted under a topic", "err", err)
		return
	}
	prompt := sorter.PromptVersion()
	todo := make(chan intakedomain.CaptureRow)
	sorted := map[string]feedtopic.Sorting{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	failed := 0
	for range feedSorters {
		wg.Go(func() {
			for row := range todo {
				got := sorter.Sort(ctx, sortableFeedEntry(row))
				mu.Lock()
				if got.Failed != "" {
					failed++
				} else {
					sorted[row.Intake.Source.Locator] = feedtopic.Sorting{
						Topic: got.Topic, Confidence: got.Confidence, Reason: got.Reason,
						Model: got.Provenance.Model, PromptVersion: got.Provenance.PromptVersion, Inputs: got.Provenance.Inputs, SortedAt: time.Now().UTC(),
					}
				}
				mu.Unlock()
			}
		})
	}
	for _, row := range projection.Rows {
		locator := row.Intake.Source.Locator
		if row.Intake.Source.Kind == intakedomain.SourceKindFeed && strings.HasPrefix(locator, "feeds/") && held[locator].PromptVersion != prompt {
			todo <- row
		}
	}
	close(todo)
	wg.Wait()
	if err := store.Merge(ctx, sorted); err != nil {
		slog.WarnContext(ctx, "feeds: the entries' topics were not recorded", "err", err)
		return
	}
	slog.InfoContext(ctx, "feeds: entries sorted under topics", "sorted", len(sorted), "failed", failed)
}

func sortableFeedEntry(row intakedomain.CaptureRow) llmapp.SortableFeedEntry {
	rest, _ := strings.CutPrefix(row.Intake.Source.Locator, "feeds/")
	publication, _, _ := strings.Cut(rest, "/")
	return llmapp.SortableFeedEntry{Publication: publication, Title: row.Label, Summary: row.Intake.Association.Summary, ContentHash: row.Intake.Artifact.ContentHash}
}

// pageTopics is the corpus page's Topics over the data root the feeds pass
// wrote: only a sorting under the current topics stands, so a reworded list
// draws its entries unsorted until they are sorted again.
// Its sortings are held until the corpus index reloads (serve_cache.go).
type pageTopics struct {
	store  feedtopic.Store
	corpus teamCorpus
}

func (p pageTopics) Topics(ctx context.Context) (map[string]corpusapp.TopicSorting, error) {
	at := p.corpus.cachedIndex(ctx)
	var held map[string]corpusapp.TopicSorting
	p.corpus.cache.held(at, func() { held = p.corpus.cache.topics })
	if held != nil {
		return held, nil
	}
	read, err := p.read(ctx)
	if err == nil {
		p.corpus.cache.held(at, func() { p.corpus.cache.topics = read })
	}
	return read, err
}

func (p pageTopics) read(ctx context.Context) (map[string]corpusapp.TopicSorting, error) {
	all, err := p.store.All(ctx)
	if err != nil {
		return nil, err
	}
	prompt := llmapp.NewFeedSorter(nil).PromptVersion()
	out := make(map[string]corpusapp.TopicSorting, len(all))
	for locator, s := range all {
		if s.PromptVersion == prompt {
			out[locator] = corpusapp.TopicSorting{Topic: s.Topic, Model: s.Model}
		}
	}
	return out, nil
}

// feedTopicList is llm's topics as the page offers them, in its order.
func feedTopicList() []corpusapp.Topic {
	list := make([]corpusapp.Topic, 0, len(llmapp.FeedTopics))
	for _, t := range llmapp.FeedTopics {
		list = append(list, corpusapp.Topic{Name: t.Name, Label: t.Label, Icon: t.Icon, Colour: t.Colour})
	}
	return list
}

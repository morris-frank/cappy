package main

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/theme"
	searchapp "github.com/morris-frank/cappy/internal/search/app"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// hostedPass is a bare `capture pull` on the hosted job: the sweep, the
// listing rows of what it captured (listing_arrivals.go), whose outbox keeps
// the Meilisearch index in step where its switch is on (meili.go), and then
// every listed reader's summary
// over what the sweep left in custody. The summaries ride this pass rather than a schedule of their own, so they are exactly as
// fresh as the custody they cite. A failed sweep still summarises what is
// held, and its error outranks the summaries'.
func hostedPass(ctx context.Context, cmd *cobra.Command, sources []source, stdout, stderr io.Writer) error {
	ctx, arrivals := withArrivals(ctx)
	err := sweep(ctx, cmd, sources, stdout, stderr)
	if ctx.Err() != nil {
		return err
	}
	cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Heading("— index"))
	if ensured := ensureMeiliIndex(ctx, stderr); err == nil {
		err = ensured
	}
	if pruned := pruneHostedSessions(ctx, stderr); err == nil {
		err = pruned
	}
	if listed := listArrivals(ctx, arrivals); err == nil {
		err = listed
	}
	cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Heading("— summaries"))
	if summarised := summariseReaders(ctx, stderr); err == nil {
		err = summarised
	}
	return err
}

// envSummariesReaders names the readers, comma-separated, over config.toml's
// [summaries] readers: the hosted job, the one place the pass runs, has no config.toml
// (deploy/job/README.md).
const envSummariesReaders = "CAPPY_SUMMARIES_READERS"

// summariseReaders regenerates the summary of every address
// $CAPPY_SUMMARIES_READERS or [summaries] readers lists. No reader listed, or no OpenRouter key, is the pass not
// consulted, said once and never a failure; a declined answer leaves that
// reader's last summary in place; only custody failing is an error.
func summariseReaders(ctx context.Context, stderr io.Writer) error {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return err
	}
	listed := cfg.Summaries.Readers
	if env := os.Getenv(envSummariesReaders); env != "" {
		listed = strings.Split(env, ",")
	}
	var readers []string
	for _, reader := range listed {
		if reader = strings.TrimSpace(reader); reader != "" {
			readers = append(readers, reader)
		}
	}
	if len(readers) == 0 {
		slog.InfoContext(ctx, "summaries: not consulted", "reason", "neither $"+envSummariesReaders+" nor "+config.FileName+"'s [summaries] lists a reader")
		return nil
	}
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if errors.Is(err, secrets.ErrNotFound) {
		slog.InfoContext(ctx, "summaries: not consulted", "reason", err)
		return nil
	}
	if err != nil {
		return err
	}
	data, err := dataStore()
	if err != nil {
		return err
	}
	slack, err := rosterSlack(cfg)
	if err != nil {
		return err
	}
	// The index the pass just wrote, read once for every reader, rather than a
	// live projection of all custody per reader.
	summaries := searchapp.NewSummaries(readableDocuments{teamCorpus{stderr: stderr, index: &corpusIndex{data: data}, slack: slack}, true}, summaryStore{data}, llmapp.NewSummariser(newCompleter(apiKey)))

	var written, unchanged, declined int
	var errs []error
	for _, reader := range readers {
		outcome, err := summaries.Regenerate(ctx, reader)
		switch {
		case err != nil:
			slog.ErrorContext(ctx, "summaries: a reader's summary was not stored", "err", err)
			errs = append(errs, err)
		case outcome.Written:
			written++
		case outcome.Unchanged:
			unchanged++
		case outcome.Declined != "":
			slog.WarnContext(ctx, "summaries: the model declined, so the last summary stands", "reason", outcome.Declined)
			declined++
		}
	}
	cli.Writef(theme.NewWriter(stderr), "%d of %d summaries written, %d unchanged, %d declined\n", written, len(readers), unchanged, declined)
	return errors.Join(errs...)
}

// readableDocuments is the summaries' Documents port: the corpus serve
// answers reader, narrowed to what MayRead grants them — nothing [search]
// public opens to everybody, because a summary is of what is theirs.
// Its corpus names no source public, whatever serve's does.
// readableDocuments is what a reader may read; with bodies, the words of
// as many as a summary's budget reaches, the leads of the rest, which is
// all Show reads.
type readableDocuments struct {
	corpus teamCorpus
	bodies bool
}

func (r readableDocuments) Readable(ctx context.Context, reader string) ([]searchdomain.Document, error) {
	docs, err := r.corpus.documents(corpusapp.WithReader(ctx, reader))
	if err != nil || !r.bodies {
		return searchable(docs), err
	}
	spent := 0
	for i := range docs {
		if spent > searchdomain.MaxSummaryInputChars {
			break
		}
		if docs[i], err = r.corpus.withBody(ctx, docs[i]); err != nil {
			return nil, err
		}
		spent += min(utf8.RuneCountInString(docs[i].Markdown), searchdomain.MaxSummaryDocumentChars)
	}
	return searchable(docs), nil
}

// Summary is the page's Summaries port: the context's reader's own summary,
// shown only as searchapp's Show allows.
func (p teamCorpus) Summary(ctx context.Context) (corpusapp.Summary, bool, error) {
	reader, known := corpusapp.ReaderFrom(ctx)
	if !known {
		return corpusapp.Summary{}, false, nil
	}
	data, err := dataStore()
	if err != nil {
		return corpusapp.Summary{}, false, err
	}
	readable := heldReadable{readableDocuments{corpus: teamCorpus{stderr: p.stderr, index: p.index, slack: p.slack}}, p}
	summary, shown, err := searchapp.NewSummaries(readable, summaryStore{data}, nil).Show(ctx, reader)
	if err != nil || !shown {
		return corpusapp.Summary{}, false, err
	}
	view := corpusapp.Summary{Text: summary.Text, GeneratedAt: summary.GeneratedAt}
	for _, input := range summary.Inputs {
		view.Inputs = append(view.Inputs, corpusapp.Entry{Source: input.Source, Title: input.Title, Locator: input.Locator})
	}
	return view, true, nil
}

// heldReadable is Show's access check held per reader until the index
// reloads: the summary itself is read afresh every time, but which documents
// a reader may open changes only with the index. Only locators are held,
// all VisibleTo reads.
type heldReadable struct {
	readable readableDocuments
	served   teamCorpus
}

func (h heldReadable) Readable(ctx context.Context, reader string) ([]searchdomain.Document, error) {
	index := h.served.cachedIndex(ctx)
	var held []searchdomain.Document
	var found bool
	h.served.cache.held(index, func() { held, found = h.served.cache.readable[readerKey(reader)] })
	if found {
		return held, nil
	}
	docs, err := h.readable.Readable(ctx, reader)
	if err != nil {
		return nil, err
	}
	held = make([]searchdomain.Document, len(docs))
	for i, doc := range docs {
		held[i] = searchdomain.Document{Locator: doc.Locator}
	}
	h.served.cache.held(index, func() { h.served.cache.readable[readerKey(reader)] = held })
	return held, nil
}

// summaryDir is where readers' summaries are held: derived custody, in the
// same store as the meetings and captures they cite and beside them, one
// object per reader named by a hash of the address so a listing names nobody.
const summaryDir = "summaries"

// summaryStore is the summaries' Store over the data store. A summary is
// derived, so it is replaced at the generation it read, never created twice.
type summaryStore struct{ objects objectstore.Store }

func summaryKey(reader string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(strings.TrimSpace(reader))))
	return summaryDir + "/" + hex.EncodeToString(sum[:]) + ".summary.json"
}

func (s summaryStore) Load(ctx context.Context, reader string) (searchapp.Record, bool, error) {
	object, err := s.objects.Get(ctx, summaryKey(reader))
	if errors.Is(err, objectstore.ErrNotFound) {
		return searchapp.Record{}, false, nil
	}
	if err != nil {
		return searchapp.Record{}, false, err
	}
	var summary searchapp.Record
	if err := json.Unmarshal(object.Data, &summary); err != nil {
		return searchapp.Record{}, false, fmt.Errorf("%s: %w", s.objects.Location(summaryKey(reader)), err)
	}
	return summary, true, nil
}

func (s summaryStore) Save(ctx context.Context, summary searchapp.Record) error {
	data, err := json.MarshalIndent(summary, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	key := summaryKey(summary.Reader)
	held, err := s.objects.Get(ctx, key)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		return s.objects.Create(ctx, key, strings.NewReader(string(data)))
	case err != nil:
		return err
	default:
		return s.objects.Replace(ctx, key, data, held.Generation)
	}
}

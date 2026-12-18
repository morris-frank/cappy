package main

import (
	"context"
	"io"
	"log/slog"
	"os"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
)

// The corpus index's switch, named by the environment alone beside
// $CAPPY_SEARCH_PROJECT (semantic.go), since the hosted job has no
// config.toml. Only $CAPPY_CORPUS_INDEX=meilisearch switches it on: the URL
// and key terraform hands the job are where the index is, never whether it
// is used. Off, serve_index.go's whole snapshot is the corpus index, and no
// path reads or prints anything of Meilisearch's.
const (
	envCorpusIndex         = "CAPPY_CORPUS_INDEX"
	envMeiliURL            = "CAPPY_MEILISEARCH_URL"
	envMeiliKey            = "CAPPY_MEILISEARCH_KEY"
	corpusIndexMeilisearch = "meilisearch"
)

// meiliSwitch reports whether the switch names Meilisearch, and, where it
// does, the client its URL and key make, nil where either is missing.
func meiliSwitch() (on bool, client *meilisearch.Client) {
	if strings.TrimSpace(os.Getenv(envCorpusIndex)) != corpusIndexMeilisearch {
		return false, nil
	}
	url, key := strings.TrimSpace(os.Getenv(envMeiliURL)), strings.TrimSpace(os.Getenv(envMeiliKey))
	if url == "" || key == "" {
		return true, nil
	}
	return true, meilisearch.New(url, key)
}

// ensureMeiliIndex leaves the Meilisearch index with its settings; what it
// holds is the search outbox's (projection_upkeep.go), never a full sync.
// Switched off it does nothing and says nothing. Switched on but
// unconfigured, unreachable or refused is the index not consulted, an ERROR
// so the sweep's alert fires, and never a failed pass. A value of the switch
// naming no index is said as one, and is off.
func ensureMeiliIndex(ctx context.Context, stderr io.Writer) error {
	on, client := meiliSwitch()
	if !on {
		if value := strings.TrimSpace(os.Getenv(envCorpusIndex)); value != "" {
			slog.ErrorContext(ctx, "corpus index: meilisearch not consulted", "reason", "$"+envCorpusIndex+" names no corpus index but "+corpusIndexMeilisearch, "value", value)
		}
		return nil
	}
	cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Heading("— meilisearch"))
	if client == nil {
		slog.ErrorContext(ctx, "corpus index: meilisearch not consulted", "reason", "$"+envMeiliURL+" and $"+envMeiliKey+" are not both set")
		return nil
	}
	if err := client.EnsureIndex(ctx); err != nil {
		if ctx.Err() != nil {
			return err
		}
		slog.ErrorContext(ctx, "corpus index: meilisearch not consulted", "reason", err)
		return nil
	}
	cli.Writef(theme.NewWriter(stderr), "index %s: settings ensured\n", meilisearch.Index)
	return nil
}

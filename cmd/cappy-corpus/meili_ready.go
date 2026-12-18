package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/search/adapter/meilisearch"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// meiliReady is whether the index may answer: no upgrade under way
// (meilisearch.Pending), as last seen. Healthy is never ready, since an
// instance answers /health and searches mid-upgrade from a database half
// rewritten, which Typesense was rejected for (ENG-2017). A pass writing is
// ready: each of its tasks is committed whole. Busy is asked again on every
// read until idle; idle is then trusted for meiliIdleFresh, so an upgrade
// begun within that window is answered from until it lapses.
//
// Busy, Search and Semantic tell the reader the index was not consulted
// rather than answering by another engine; a listing never asks the index
// (serve.go's List), so a page still draws while a pass writes.
type meiliReady struct {
	mu   sync.Mutex
	idle time.Time
}

// meiliIdleFresh is how long an idle index is trusted before asked again.
const meiliIdleFresh = 5 * time.Minute

// errMeiliBusy is check's answer while an upgrade is unfinished.
var errMeiliBusy = corpusapp.NotConsulted{Reason: "the corpus index is being upgraded"}

// check is nil where the index may answer, else why it is not consulted.
func (r *meiliReady) check(ctx context.Context, client *meilisearch.Client) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.idle.IsZero() && time.Since(r.idle) < meiliIdleFresh {
		return nil
	}
	task, busy, err := client.Pending(ctx)
	if err != nil {
		return meiliNotConsulted(ctx, err)
	}
	if busy {
		slog.WarnContext(ctx, "corpus index: meilisearch not consulted", "reason", "an upgrade is unfinished", "task", task.UID, "type", task.Type, "status", task.Status)
		return errMeiliBusy
	}
	r.idle = time.Now()
	return nil
}

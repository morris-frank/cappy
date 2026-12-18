package meilisearch

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// Pending is a task Meilisearch has yet to finish that leaves the index
// mid-replay, and true, or false where there is none: the instance's
// upgradeDatabase, which is bound to no index. Answering searches, or
// /health, is never this: an instance upgrading answers both, from a
// database half rewritten. An instance that knows no upgradeDatabase type
// (before v1.13, which upgraded by dump, unanswering until imported) has none.
//
// A deliberate absence: a task bound to the index (a pass's documents,
// deletions or settings) is not asked after, since Meilisearch commits each
// task whole and a read sees the index before it or after it. Refusing reads
// for them refused every search a pass overlapped (2026-12-09). Nor is
// indexSwap, also bound to no index and atomic.
func (c *Client) Pending(ctx context.Context) (Task, bool, error) {
	filter := url.Values{"types": {"upgradeDatabase"}, "statuses": {"enqueued,processing"}, "limit": {"1"}}
	var answer struct {
		Results []Task `json:"results"`
	}
	err := c.do(ctx, http.MethodGet, "/tasks?"+filter.Encode(), nil, &answer)
	var refused *TaskError
	if errors.As(err, &refused) && refused.Code == "invalid_task_types" {
		return Task{}, false, nil
	}
	if err != nil {
		return Task{}, false, err
	}
	if len(answer.Results) > 0 {
		return answer.Results[0], true, nil
	}
	return Task{}, false, nil
}

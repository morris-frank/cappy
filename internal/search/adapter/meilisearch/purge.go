package meilisearch

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// taskPage is how many tasks one read of the task log answers.
const taskPage = 1000

// Purge removes every passage of locators from the index for `capture
// purge`, in four steps, each waited for: delete by locator filter, compact
// the index so the deleted passages leave its files, then forget every
// finished deletion task whose filter names a locator, this purge's and any
// earlier one's, so the task log no longer holds it. Any step failing fails
// the purge, and a rerun completes it: the delete matches nothing, and the
// forgetting finds the earlier run's task by its filter.
//
// What this leaves, deliberately, is in the corpus index's README:
// internal/search/adapter/meilisearch/README.md.
func (c *Client) Purge(ctx context.Context, locators []string) error {
	if len(locators) == 0 {
		return nil
	}
	clauses := make([]string, len(locators))
	for i, locator := range locators {
		clauses[i] = "locator = " + quoted(locator)
	}
	deleted, err := c.enqueue(ctx, http.MethodPost, "/indexes/"+c.index+"/documents/delete", map[string]string{"filter": strings.Join(clauses, " OR ")})
	if err != nil {
		return fmt.Errorf("meilisearch: purge: delete: %w", err)
	}
	if _, err := c.WaitTask(ctx, deleted); err != nil {
		return fmt.Errorf("meilisearch: purge: delete: %w", err)
	}
	if err := c.write(ctx, http.MethodPost, "/indexes/"+c.index+"/compact", nil); err != nil {
		return fmt.Errorf("meilisearch: purge: compact: %w", err)
	}
	uids, err := c.deletionsNaming(ctx, locators)
	if err != nil {
		return fmt.Errorf("meilisearch: purge: read the task log: %w", err)
	}
	if !slices.Contains(uids, deleted) {
		uids = append(uids, deleted)
	}
	slices.Sort(uids)
	ids := make([]string, len(uids))
	for i, uid := range uids {
		ids[i] = strconv.FormatInt(uid, 10)
	}
	if err := c.write(ctx, http.MethodDelete, "/tasks?"+url.Values{"uids": {strings.Join(ids, ",")}}.Encode(), nil); err != nil {
		return fmt.Errorf("meilisearch: purge: forget the deletion: %w", err)
	}
	return nil
}

// deletionsNaming is the uid of every finished deletion task of the index
// whose filter names one of locators, read page by page.
func (c *Client) deletionsNaming(ctx context.Context, locators []string) ([]int64, error) {
	var uids []int64
	query := url.Values{
		"types":     {"documentDeletion"},
		"indexUids": {c.index},
		"statuses":  {"succeeded,failed,canceled"},
		"limit":     {strconv.Itoa(taskPage)},
	}
	for {
		var page struct {
			Results []struct {
				UID     int64 `json:"uid"`
				Details struct {
					OriginalFilter string `json:"originalFilter"`
				} `json:"details"`
			} `json:"results"`
			Next *int64 `json:"next"`
		}
		if err := c.do(ctx, http.MethodGet, "/tasks?"+query.Encode(), nil, &page); err != nil {
			return nil, err
		}
		for _, task := range page.Results {
			if slices.ContainsFunc(locators, func(l string) bool { return strings.Contains(task.Details.OriginalFilter, quoted(l)) }) {
				uids = append(uids, task.UID)
			}
		}
		if page.Next == nil || len(page.Results) == 0 {
			return uids, nil
		}
		query.Set("from", strconv.FormatInt(*page.Next, 10))
	}
}

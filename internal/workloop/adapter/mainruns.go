package adapter

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// MainRuns reads origin's completed Actions runs on main for sha, the latest
// of each workflow, and each one's jobs: GETs on httpx, retried as every GET
// is. Any answer it cannot read fails the whole read, so a run whose jobs
// went unread is never handed on looking like one without jobs.
func (o Origin) MainRuns(ctx context.Context, sha string) ([]domain.MainRun, error) {
	if o.token() == "" {
		return nil, errors.New("github: no token")
	}
	if o.owner == "" || o.name == "" {
		return nil, errors.New("github: origin names no GitHub repository")
	}
	repo := o.api + "/repos/" + url.PathEscape(o.owner) + "/" + url.PathEscape(o.name)
	q := url.Values{"branch": {"main"}, "head_sha": {sha}, "status": {"completed"}, "per_page": {"100"}}
	var runs struct {
		WorkflowRuns []struct {
			ID         int64  `json:"id"`
			Path       string `json:"path"`
			URL        string `json:"html_url"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	if err := o.get(ctx, repo+"/actions/runs?"+q.Encode(), &runs); err != nil {
		return nil, err
	}
	var out []domain.MainRun
	seen := map[string]bool{}
	for _, r := range runs.WorkflowRuns {
		// Newest first, so the first of a path is its latest.
		if seen[r.Path] {
			continue
		}
		seen[r.Path] = true
		var jobs struct {
			Jobs []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
				Steps      []struct {
					Name       string `json:"name"`
					Status     string `json:"status"`
					Conclusion string `json:"conclusion"`
				} `json:"steps"`
			} `json:"jobs"`
		}
		if err := o.get(ctx, fmt.Sprintf("%s/actions/runs/%d/jobs?per_page=100", repo, r.ID), &jobs); err != nil {
			return nil, err
		}
		run := domain.MainRun{Path: r.Path, URL: r.URL, Status: r.Status, Conclusion: r.Conclusion, Read: true}
		for _, j := range jobs.Jobs {
			job := domain.RunJob{Name: j.Name, Status: j.Status, Conclusion: j.Conclusion}
			for _, s := range j.Steps {
				job.Steps = append(job.Steps, domain.RunStep{Name: s.Name, Status: s.Status, Conclusion: s.Conclusion})
			}
			run.Jobs = append(run.Jobs, job)
		}
		out = append(out, run)
	}
	return out, nil
}

func (o Origin) get(ctx context.Context, target string, into any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+o.token())
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := o.httpClient.Do(req)
	if err != nil {
		return fmt.Errorf("github: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The status alone: a vendor body may echo the credential back.
		return fmt.Errorf("github: status %d", resp.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4<<20)).Decode(into); err != nil {
		return fmt.Errorf("github: parse response: %w", err)
	}
	return nil
}

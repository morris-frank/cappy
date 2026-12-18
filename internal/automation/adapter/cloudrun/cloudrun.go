// Package cloudrun starts a Cloud Run job once and follows the execution it
// started to its end, as `gcloud run jobs execute --wait` does.
//
// The gap it fills: Cloud Run's Go client (cloud.google.com/go/run) would
// bring gRPC and the whole Google API client stack into go.mod for two calls,
// and gcloud is a process the caller would have to find, run and parse. So it
// is two REST calls of the Admin API v2 over httpx with the token it is
// handed, and nothing that answers to a third. httpx retries only the GET, so
// a flaky network never starts the job twice.
//
// Cancelling ctx stops the following, never the execution: once started it is
// Cloud Run's, and finishes there whether or not anybody is watching.
package cloudrun

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// defaultBaseURL is the Cloud Run Admin API.
const defaultBaseURL = "https://run.googleapis.com"

// TokenSource answers an OAuth access token for the Admin API, declared
// beside its consumer.
type TokenSource interface {
	Token(ctx context.Context) (string, error)
}

// Job is one Cloud Run job, by project, region and name.
type Job struct {
	project, region, name string
	tokens                TokenSource
	base                  string
	client                *http.Client
	every                 time.Duration
}

// Option configures a Job.
type Option func(*Job)

// WithHTTPClient replaces the client every call is made with.
func WithHTTPClient(c *http.Client) Option { return func(j *Job) { j.client = c } }

// WithBaseURL points at something other than the real API, which is how the
// tests reach a fixture.
func WithBaseURL(raw string) Option {
	return func(j *Job) { j.base = strings.TrimSuffix(raw, "/") }
}

// WithInterval is how long Run waits between readings of the execution.
func WithInterval(d time.Duration) Option { return func(j *Job) { j.every = d } }

// New is the job name in project's region, called with tokens.
func New(project, region, name string, tokens TokenSource, opts ...Option) Job {
	j := Job{
		project: project, region: region, name: name, tokens: tokens,
		base: defaultBaseURL, client: httpx.New(httpx.WithTimeout(time.Minute)), every: 5 * time.Second,
	}
	for _, opt := range opts {
		opt(&j)
	}
	return j
}

// Execution is the fields of Cloud Run's Execution a reader draws.
type Execution struct {
	Name           string `json:"name"`
	TaskCount      int    `json:"taskCount"`
	RunningCount   int    `json:"runningCount"`
	SucceededCount int    `json:"succeededCount"`
	FailedCount    int    `json:"failedCount"`
	CancelledCount int    `json:"cancelledCount"`
	CompletionTime string `json:"completionTime"`
}

// Short is the execution's own name, without the job's path.
func (e Execution) Short() string { return e.Name[strings.LastIndex(e.Name, "/")+1:] }

func (e Execution) counts() string {
	return fmt.Sprintf("%d running, %d of %d tasks done", e.RunningCount, e.SucceededCount+e.FailedCount+e.CancelledCount, e.TaskCount)
}

// Run starts the job and follows its execution, a line on progress per
// reading, and answers the execution as it ended. A failed or cancelled task
// fails the run.
func (j Job) Run(ctx context.Context, progress io.Writer) (Execution, error) {
	var started struct {
		Metadata Execution `json:"metadata"`
	}
	path := fmt.Sprintf("/v2/projects/%s/locations/%s/jobs/%s:run", j.project, j.region, j.name)
	if err := j.call(ctx, http.MethodPost, path, &started); err != nil {
		return Execution{}, err
	}
	exec := started.Metadata
	if exec.Name == "" {
		return exec, fmt.Errorf("cloud run: %s started no execution it named", j.name)
	}
	_, _ = fmt.Fprintf(progress, "%s started\n", exec.Short())
	for exec.CompletionTime == "" {
		select {
		case <-ctx.Done():
			return exec, fmt.Errorf("%s is still running on Cloud Run, unwatched: %w", exec.Short(), ctx.Err())
		case <-time.After(j.every):
		}
		if err := j.call(ctx, http.MethodGet, "/v2/"+exec.Name, &exec); err != nil {
			return exec, err
		}
		_, _ = fmt.Fprintf(progress, "%s: %s\n", exec.Short(), exec.counts())
	}
	if exec.FailedCount > 0 || exec.CancelledCount > 0 || exec.SucceededCount < exec.TaskCount {
		return exec, fmt.Errorf("%s ended with %d failed and %d cancelled of %d tasks", exec.Short(), exec.FailedCount, exec.CancelledCount, exec.TaskCount)
	}
	return exec, nil
}

func (j Job) call(ctx context.Context, method, path string, into any) error {
	token, err := j.tokens.Token(ctx)
	if err != nil {
		return fmt.Errorf("cloud run: %w", err)
	}
	var body io.Reader
	if method == http.MethodPost {
		body = bytes.NewReader([]byte("{}"))
	}
	req, err := http.NewRequestWithContext(ctx, method, j.base+path, body)
	if err != nil {
		return fmt.Errorf("cloud run: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := j.client.Do(req)
	if err != nil {
		return fmt.Errorf("cloud run: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("cloud run: %w", err)
	}
	if resp.StatusCode/100 != 2 {
		var refusal struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(data, &refusal)
		return fmt.Errorf("cloud run: %s %s: %s %s", method, path, resp.Status, refusal.Error.Message)
	}
	if err := json.Unmarshal(data, into); err != nil {
		return fmt.Errorf("cloud run: %s %s: %w", method, path, err)
	}
	return nil
}

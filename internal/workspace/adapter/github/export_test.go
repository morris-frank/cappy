package github

import (
	"encoding/json"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// WithTimeout overrides DefaultTimeout.
func WithTimeout(d time.Duration) Option {
	return func(s *Source) { s.timeout = d }
}

// Collect unpacks document, a GraphQL response body, as read does after the
// fetch, so a test pins the unpacking without a server.
func Collect(document string, remotes []domain.Remote) (map[string][]domain.PullRequest, error) {
	var response documentResponse
	if err := json.Unmarshal([]byte(document), &response); err != nil {
		return nil, err
	}
	out := map[string][]domain.PullRequest{}
	collect(response, remotes, out)
	return out, nil
}

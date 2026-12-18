package secrets

import "strings"

// WithBaseURL points at something other than Google, which is how the tests
// reach a fixture.
func WithBaseURL(raw string) SecretManagerOption {
	return func(s *SecretManager) { s.baseURL = strings.TrimSuffix(raw, "/") }
}

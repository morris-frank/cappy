package assemblyai

import "time"

func WithBaseURL(baseURL string) Option {
	return func(b *Backend) { b.baseURL = baseURL }
}

func WithPollInterval(interval time.Duration) Option {
	return func(b *Backend) { b.pollInterval = interval }
}

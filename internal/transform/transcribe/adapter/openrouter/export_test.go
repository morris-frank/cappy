package openrouter

import "context"

func WithEndpoint(endpoint string) Option {
	return func(b *Backend) { b.endpoint = endpoint }
}

// WithTranscoder replaces ffmpeg with transcode, so a test proves what is
// transcoded without a host's ffmpeg.
func WithTranscoder(transcode func(ctx context.Context, src, dst string) error) Option {
	return func(b *Backend) { b.transcode = transcode }
}

// WithFFmpeg names the executable the real transcoder starts.
func WithFFmpeg(name string) Option {
	return func(b *Backend) { b.transcode = ffmpeg(name) }
}

// WithTranscodeAbove replaces transcodeAbove, so a test need not send 24 MiB.
func WithTranscodeAbove(n int64) Option {
	return func(b *Backend) { b.transcodeAbove = n }
}

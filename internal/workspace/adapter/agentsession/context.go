package agentsession

import (
	"bytes"
	"os"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// contextTail is how much of a transcript's end is read looking for the last
// usage record.
//
// A transcript grows without bound and the record wanted is always the last
// one, so reading the whole file would make every board refresh proportional to
// how long the sessions have been running. 256 KiB comfortably spans the final
// few turns of a Claude Code transcript; a session whose last turn is somehow
// larger than that reports no context rather than a stale one, which is the
// right way round.
const contextTail = 256 << 10

// lastContextTokens is how much context the transcript's final recorded turn
// carried, or 0 when the file records none.
//
// The number is agentlog.Usage's Context — everything the model was charged
// for holding — because that is what "how full is this session" means to
// somebody deciding whether to keep going in it.
func lastContextTokens(path string) int {
	f, err := os.Open(path)
	if err != nil {
		return 0
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return 0
	}
	at := info.Size() - contextTail
	if at < 0 {
		at = 0
	}

	buf := make([]byte, info.Size()-at)
	if _, err := f.ReadAt(buf, at); err != nil {
		return 0
	}

	// The tail's first line is usually the end of one cut in half, which does
	// not parse and is skipped.
	last := 0
	_ = agentlog.ScanClaudeUsage(bytes.NewReader(buf), func(_ time.Time, u agentlog.Usage) {
		if total := u.Context(); total > 0 {
			last = total
		}
	})
	return last
}

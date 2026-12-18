// Package transcript reads what Claude Code writes into its own session
// transcripts, under every profile directory cappy's rotation is configured
// from. It answers two questions, and they are not equally strong: how much
// this machine has been spending, which is a sum over records that are there
// (Usage), and which transcript belongs to a launch the run log recorded,
// which is its recorded session's file, or for a run without one an inference
// from a directory and a window (Locate, and Tail for reading one). See the
// comment at Locate for what that costs.
//
// It takes custody of nothing and writes nothing: these are the vendor CLI's
// files, in a directory agentrun/app's credential.go says cappy never opens to spend — and this
// does not spend one, it counts what already was. The format is
// internal/platform/kernel/agentlog's, the one parser every context reads an
// agent's session with; what is this package's is which files a root holds
// and which of them a launch left. A line that will not parse is skipped
// rather than failing the pass, because a transcript being appended to while
// this reads it ends in half a line and a half-written line is not a corrupt
// week.
//
// The stamp is read as the RFC 3339 instant it is. The shell this replaced
// parsed it naively and then subtracted time.timezone, which is the standard
// offset and not the one in force, so every reading taken under daylight
// saving was an hour out — enough to move records in and out of the "last
// hour" figure a pacing decision is made from, and nothing reported it because
// an hour-shifted number looks exactly like a plausible one.
//
// The plural roots are the point. The shell this replaced globbed
// ~/.claude/projects alone, so on a machine running the rotation it reported
// the burn of whichever subscription happened to own the default directory and
// silently missed the rest — which reads exactly like a quiet afternoon.
package transcript

import (
	"context"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// Reader reads every root's transcripts. A root is a profile directory — what
// CLAUDE_CONFIG_DIR names — and the transcripts sit under its `projects/`.
type Reader struct {
	roots []string

	// scanned is each transcript's records as of its size and modification
	// time. A transcript is only appended to, so one whose size and mtime are
	// unchanged holds what it held, and a Reader kept across readings rescans
	// only the files that moved. A file not seen in a pass is dropped.
	mu      sync.Mutex
	scanned map[string]scan
}

type scan struct {
	size    int64
	modTime time.Time
	usage   []domain.Usage
}

// New holds the roots to read, in any order: the result is a sum. A root that
// does not exist contributes nothing and is not an error, because a configured
// subscription that has never been launched under has no transcripts yet.
func New(roots ...string) *Reader { return &Reader{roots: roots} }

// Usage reports every record at or after since, across every root.
//
// A file that cannot be read is skipped and not reported: a permission-denied
// transcript in one profile is not a reason to refuse the burn of the others,
// and this whole reading is already the weakest claim on the board. What that
// costs is a silently low number, which is why the board says "no reading"
// rather than zero when nothing at all was found.
func (r *Reader) Usage(ctx context.Context, since time.Time) ([]domain.Usage, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	seen := map[string]scan{}
	var usage []domain.Usage
	for _, root := range r.roots {
		if root == "" {
			continue
		}
		paths, err := filepath.Glob(filepath.Join(root, "projects", "*", "*.jsonl"))
		if err != nil {
			return nil, err
		}
		for _, path := range paths {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			// A file last written before the window began holds no record
			// inside it, because a transcript is appended to in time order.
			info, err := os.Stat(path)
			if err != nil || info.ModTime().Before(since) {
				continue
			}
			s, ok := r.scanned[path]
			if !ok || s.size != info.Size() || !s.modTime.Equal(info.ModTime()) {
				s = scan{size: info.Size(), modTime: info.ModTime(), usage: scanFile(path)}
			}
			seen[path] = s
			for _, u := range s.usage {
				if !u.At.Before(since) {
					usage = append(usage, u)
				}
			}
		}
	}
	r.scanned = seen
	return usage, nil
}

// scanFile is every stamped record in a transcript, the window applied by
// the caller so a cached scan serves a later one.
func scanFile(path string) []domain.Usage {
	file, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()

	var usage []domain.Usage
	// A read that stops partway keeps what it read: the records before a line
	// too long to hold are no less spent.
	_ = agentlog.ScanClaudeUsage(file, func(at time.Time, u agentlog.Usage) {
		if at.IsZero() {
			return
		}
		// Cache reads are deliberately not carried — see domain.Usage.
		usage = append(usage, domain.Usage{
			At:                  at,
			InputTokens:         int64(u.InputTokens),
			OutputTokens:        int64(u.OutputTokens),
			CacheCreationTokens: int64(u.CacheWriteTokens),
		})
	})
	return usage
}

package adapter

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// A codex home's quota, read out of the rollouts codex writes for itself under
// CODEX_HOME/sessions. Measured 2026-09-25: every turn writes an event_msg
// token_count whose rate_limits states each window's used_percent,
// window_minutes and resets_at, as the vendor answered that turn. So the
// reading is the newest such record — no token is read, no request is made,
// and it is exactly as old as the home's last turn.
//
// What the corpus holds and this deliberately does not read: a rate_limits
// that is null, one whose windows are both null, and one whose limit_id is not
// "codex" (base_model_inference's "gpt-reserve", premium) — those are other
// limits, not the one a launch under this home spends.

// CodexRollouts implements app.Quotas over a codex home's rollouts. One made
// by NewCodexRollouts is kept across readings and reparses only the rollouts
// whose size or modification time moved; a literal one reads afresh.
type CodexRollouts struct{ kept *codexQuotas }

// NewCodexRollouts is a CodexRollouts that keeps its scans.
func NewCodexRollouts() CodexRollouts { return CodexRollouts{kept: &codexQuotas{}} }

// codexQuotas is each rollout's newest codex rate_limits, as of its size and
// modification time.
type codexQuotas struct {
	mu      sync.Mutex
	scanned map[string]codexQuota
}

type codexQuota struct {
	size  int64
	mod   time.Time
	quota domain.Quota
}

// codexLimit is the limit_id a launch spends.
const codexLimit = "codex"

// window classifies by length and not by key: a July rollout states its
// weekly window as primary and no secondary at all.
func window(w agentlog.CodexWindow, name string) domain.QuotaWindow {
	kind := domain.QuotaOther
	switch w.WindowMinutes {
	case 300:
		kind = domain.QuotaSession
	case 10080:
		kind = domain.QuotaWeekly
	}
	out := domain.QuotaWindow{Name: name, Kind: kind, Utilization: w.UsedPercent / 100}
	if w.ResetsAt > 0 {
		out.ResetsAt = time.Unix(w.ResetsAt, 0)
	}
	return out
}

// Read answers the newest codex rate_limits under home, as stated: whether it
// still holds is app.CodexReading's call. A home with none is the zero Quota.
func (c CodexRollouts) Read(ctx context.Context, home string) (domain.Quota, error) {
	files, err := rollouts(home, time.Time{})
	if err != nil {
		return domain.Quota{}, err
	}
	kept := c.kept
	if kept == nil {
		kept = &codexQuotas{}
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	seen := map[string]codexQuota{}
	var newest domain.Quota
	for _, f := range files {
		// A file last written before the newest record cannot hold a newer one.
		if newest.Known() && f.mod.Before(newest.ReadAt) {
			break
		}
		s, ok := kept.scanned[f.path]
		if !ok || s.size != f.size || !s.mod.Equal(f.mod) {
			q, err := rolloutQuota(ctx, f.path)
			if err != nil {
				return domain.Quota{}, err
			}
			s = codexQuota{size: f.size, mod: f.mod, quota: q}
		}
		seen[f.path] = s
		if s.quota.Known() && s.quota.ReadAt.After(newest.ReadAt) {
			newest = s.quota
		}
	}
	kept.scanned = seen
	return newest, nil
}

// rolloutQuota is one rollout's newest codex rate_limits, the zero Quota
// where it states none.
func rolloutQuota(ctx context.Context, path string) (domain.Quota, error) {
	var newest domain.Quota
	err := eachTokenCount(ctx, path, func(count agentlog.CodexTokenCount) {
		rl := count.RateLimits
		if rl == nil || rl.LimitID != codexLimit || !count.At.After(newest.ReadAt) {
			return
		}
		q := domain.Quota{ReadAt: count.At}
		if rl.Primary != nil {
			q.Windows = append(q.Windows, window(*rl.Primary, "primary"))
		}
		if rl.Secondary != nil {
			q.Windows = append(q.Windows, window(*rl.Secondary, "secondary"))
		}
		if q.Known() {
			newest = q
		}
	})
	return newest, err
}

// CodexUsage implements app.TranscriptSource over one codex home's rollouts,
// so its burn is a line of its own: codex's tokens are not Claude's, and a sum
// of the two would be comparable to neither's history. One made by
// NewCodexUsage is kept across readings and reparses only the rollouts whose
// size or modification time moved, as transcript.Reader does Claude's; a
// literal one reads afresh.
type CodexUsage struct {
	Home string
	kept *codexScans
}

// NewCodexUsage is a CodexUsage over home that keeps its scans.
func NewCodexUsage(home string) CodexUsage { return CodexUsage{Home: home, kept: &codexScans{}} }

type codexScans struct {
	mu      sync.Mutex
	scanned map[string]codexScan
}

type codexScan struct {
	size  int64
	mod   time.Time
	turns []domain.Usage
}

// Usage is one record per turn since since. A token_count states the
// session's running total, and a turn is the step from the one before; a
// repeated total is no turn and is skipped, so nothing is counted twice.
func (c CodexUsage) Usage(ctx context.Context, since time.Time) ([]domain.Usage, error) {
	files, err := rollouts(c.Home, since)
	if err != nil {
		return nil, err
	}
	kept := c.kept
	if kept == nil {
		kept = &codexScans{}
	}
	kept.mu.Lock()
	defer kept.mu.Unlock()
	seen := make(map[string]codexScan, len(files))
	var out []domain.Usage
	for _, f := range files {
		s, ok := kept.scanned[f.path]
		if !ok || s.size != f.size || !s.mod.Equal(f.mod) {
			turns, err := codexTurns(ctx, f.path)
			if err != nil {
				return nil, err
			}
			s = codexScan{size: f.size, mod: f.mod, turns: turns}
		}
		seen[f.path] = s
		for _, u := range s.turns {
			if !u.At.Before(since) {
				out = append(out, u)
			}
		}
	}
	kept.scanned = seen
	return out, nil
}

// codexTurns is every turn of one rollout, the window applied by the caller
// so a kept scan serves a later one.
func codexTurns(ctx context.Context, path string) ([]domain.Usage, error) {
	var turns []domain.Usage
	var input, cached, write, output int64
	err := eachTokenCount(ctx, path, func(count agentlog.CodexTokenCount) {
		if count.Total == nil {
			return
		}
		t := count.Total
		if int64(t.Input+t.Output) <= input+output {
			return
		}
		turns = append(turns, domain.Usage{
			At:                  count.At,
			InputTokens:         max(0, int64(t.Input-t.Cached)-(input-cached)),
			OutputTokens:        max(0, int64(t.Output)-output),
			CacheCreationTokens: max(0, int64(t.CacheWrite)-write),
		})
		input, cached, write, output = int64(t.Input), int64(t.Cached), int64(t.CacheWrite), int64(t.Output)
	})
	return turns, err
}

type rollout struct {
	path string
	size int64
	mod  time.Time
}

// rollouts lists home's rollout files last written at or after since, newest
// first. A home with no sessions directory has none, which is not an error: a
// configured home nobody has launched under yet.
func rollouts(home string, since time.Time) ([]rollout, error) {
	var out []rollout
	err := filepath.WalkDir(filepath.Join(home, "sessions"), func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				return filepath.SkipAll
			}
			return err
		}
		if d.IsDir() || !strings.HasPrefix(d.Name(), "rollout-") || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		if !info.ModTime().Before(since) {
			out = append(out, rollout{path: path, size: info.Size(), mod: info.ModTime()})
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool { return out[i].mod.After(out[j].mod) })
	return out, err
}

// eachTokenCount hands fn every token_count of one rollout, in order, as
// the kernel's parser reads it. A line that does not parse is skipped: a
// rollout being appended to ends in half a line.
func eachTokenCount(ctx context.Context, path string, fn func(agentlog.CodexTokenCount)) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	rollout, err := agentlog.ParseCodex(path, f)
	if err != nil {
		return err
	}
	for _, count := range rollout.TokenCounts {
		fn(count)
	}
	return nil
}

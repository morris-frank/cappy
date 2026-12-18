package adapter_test

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// The homes under testdata/codex-quota are real ~/.codex rollouts, ids
// redacted and every line but session_meta and token_count dropped. spent's
// one record is fresh's newest with secondary.used_percent raised from 18 to
// 100, because no real home here has hit its weekly limit yet.
func codexHome(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "codex-quota", name)
}

func TestCodexRolloutsReadTheNewestRateLimitsAcrossRollouts(t *testing.T) {
	q, err := adapter.CodexRollouts{}.Read(context.Background(), codexHome("fresh"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if want := time.Date(2026, 9, 26, 11, 19, 51, 100e6, time.UTC); !q.ReadAt.Equal(want) {
		t.Fatalf("ReadAt = %s, want the September rollout's last record, %s", q.ReadAt, want)
	}
	want := []domain.QuotaWindow{
		{Name: "primary", Kind: domain.QuotaSession, Utilization: 0.04, ResetsAt: time.Unix(1790439497, 0)},
		{Name: "secondary", Kind: domain.QuotaWeekly, Utilization: 0.18, ResetsAt: time.Unix(1790677511, 0)},
	}
	if len(q.Windows) != len(want) {
		t.Fatalf("windows = %+v, want %+v", q.Windows, want)
	}
	for i, w := range want {
		if got := q.Windows[i]; got.Name != w.Name || got.Kind != w.Kind || got.Utilization != w.Utilization || !got.ResetsAt.Equal(w.ResetsAt) {
			t.Fatalf("window %d = %+v, want %+v", i, got, w)
		}
	}
}

// A July rollout's only window is a weekly one stated as primary: the kind is
// read from window_minutes, never from which key it sat under.
func TestCodexRolloutsClassifyAWindowByItsLength(t *testing.T) {
	q, err := adapter.CodexRollouts{}.Read(context.Background(), codexHome("expired"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(q.Windows) != 1 || q.Windows[0].Kind != domain.QuotaWeekly || q.Windows[0].Utilization != 0.13 {
		t.Fatalf("windows = %+v, want one weekly window at 13%%", q.Windows)
	}
}

func TestCodexRolloutsWithNoRateLimitsAreNoReading(t *testing.T) {
	for _, home := range []string{codexHome("none"), filepath.Join(t.TempDir(), "never-launched")} {
		q, err := adapter.CodexRollouts{}.Read(context.Background(), home)
		if err != nil || q.Known() {
			t.Fatalf("Read(%s) = %+v, %v; want no reading and no error", home, q, err)
		}
	}
}

func TestCodexRolloutsCarryASpentSecondaryWindow(t *testing.T) {
	q, err := adapter.CodexRollouts{}.Read(context.Background(), codexHome("spent"))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if !q.Spent() || !q.SpentUntil().Equal(time.Unix(1790677511, 0)) {
		t.Fatalf("quota = %+v, want spent until the secondary window's reset", q)
	}
}

// Every token_count carries the session's running total, so a burn is the
// steps between them: the fresh September rollout's last total is its whole
// cost, 26,000 fresh input and 1,198 output, and the July one is outside since.
func TestCodexUsageCountsEachTurnOnceFromTheRunningTotals(t *testing.T) {
	since := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	usage, err := adapter.CodexUsage{Home: codexHome("fresh")}.Usage(context.Background(), since)
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	var units int64
	for _, u := range usage {
		if u.At.Before(since) {
			t.Fatalf("record at %s is before since", u.At)
		}
		units += u.Units()
	}
	if want := int64(26000 + 1198*domain.BurnOutputWeight); len(usage) != 11 || units != want {
		t.Fatalf("%d records, %d units; want 11 records and %d", len(usage), units, want)
	}
}

// A kept CodexUsage reparses only a rollout that moved: the cappy-worker watch's
// stream reads the burn every five seconds, and reparsing every rollout of
// the window each time kept a core busy (2026-10-14). The rollout is truncated
// in place with its size and modification time restored, so only a reader
// that trusted its scan still counts what it held.
func TestKeptCodexUsageReparsesOnlyARolloutThatMoved(t *testing.T) {
	home := t.TempDir()
	if err := os.CopyFS(home, os.DirFS(codexHome("fresh"))); err != nil {
		t.Fatal(err)
	}
	// CopyFS stamps every file now; the window is decided by the originals'.
	_ = filepath.WalkDir(codexHome("fresh"), func(p string, d fs.DirEntry, _ error) error {
		if info, err := d.Info(); err == nil && !d.IsDir() {
			rel, _ := filepath.Rel(codexHome("fresh"), p)
			_ = os.Chtimes(filepath.Join(home, rel), info.ModTime(), info.ModTime())
		}
		return nil
	})
	since := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	kept := adapter.NewCodexUsage(home)
	first, err := kept.Usage(context.Background(), since)
	if err != nil || len(first) != 11 {
		t.Fatalf("first read: %d records, %v; want 11", len(first), err)
	}
	var path string
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") {
			if info, _ := d.Info(); !info.ModTime().Before(since) {
				path = p
			}
		}
		return nil
	})
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	body := make([]byte, info.Size())
	if err := os.WriteFile(path, body, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if again, _ := kept.Usage(context.Background(), since); len(again) != 11 {
		t.Fatalf("unmoved rollout reparsed: %d records, want the 11 held", len(again))
	}
	if afresh, _ := (adapter.CodexUsage{Home: home}).Usage(context.Background(), since); len(afresh) != 0 {
		t.Fatalf("a fresh reader read %d records from the blanked rollout, want 0", len(afresh))
	}
	moved := time.Now()
	if err := os.Chtimes(path, moved, moved); err != nil {
		t.Fatal(err)
	}
	if again, _ := kept.Usage(context.Background(), since); len(again) != 0 {
		t.Fatalf("moved rollout not reparsed: %d records, want 0", len(again))
	}
}

// A kept CodexRollouts reparses only a rollout that moved: every board read
// asked the rotation, which parsed the newest rollouts whole, megabytes each,
// and the worker's desk reads the board every few seconds (2026-10-14). Every
// rollout is blanked in place with its size and modification time restored,
// so only a reader that trusted its scan still answers what it held.
func TestKeptCodexRolloutsReparseOnlyARolloutThatMoved(t *testing.T) {
	home := t.TempDir()
	if err := os.CopyFS(home, os.DirFS(codexHome("fresh"))); err != nil {
		t.Fatal(err)
	}
	kept := adapter.NewCodexRollouts()
	first, err := kept.Read(context.Background(), home)
	if err != nil || !first.Known() {
		t.Fatalf("first read: %+v, %v; want a quota", first, err)
	}
	var stamps []string
	_ = filepath.WalkDir(home, func(p string, d fs.DirEntry, _ error) error {
		if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") {
			stamps = append(stamps, p)
		}
		return nil
	})
	blank := func(at func(fs.FileInfo) time.Time) {
		for _, p := range stamps {
			info, err := os.Stat(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(p, make([]byte, info.Size()), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Chtimes(p, at(info), at(info)); err != nil {
				t.Fatal(err)
			}
		}
	}
	blank(fs.FileInfo.ModTime)
	if again, _ := kept.Read(context.Background(), home); !again.ReadAt.Equal(first.ReadAt) {
		t.Fatalf("unmoved rollouts reparsed: read at %s, want the %s held", again.ReadAt, first.ReadAt)
	}
	if afresh, _ := (adapter.CodexRollouts{}).Read(context.Background(), home); afresh.Known() {
		t.Fatalf("a fresh reader found %+v in blanked rollouts, want none", afresh)
	}
	blank(func(fs.FileInfo) time.Time { return time.Now() })
	if again, _ := kept.Read(context.Background(), home); again.Known() {
		t.Fatalf("moved rollouts not reparsed: %+v, want none", again)
	}
}

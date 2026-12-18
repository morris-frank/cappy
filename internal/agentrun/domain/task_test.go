package domain_test

import (
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

func TestParseTaskFilename(t *testing.T) {
	got, err := domain.ParseTaskFilename("2026-08-13 host-kestra.md")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.ID != "host-kestra" {
		t.Fatalf("id = %q, want host-kestra", got.ID)
	}
	want := time.Date(2026, 8, 13, 0, 0, 0, 0, time.UTC)
	if !got.Date.Equal(want) {
		t.Fatalf("date = %v, want %v", got.Date, want)
	}
	if got.Status != domain.StatusQueued {
		t.Fatalf("status = %v, want StatusQueued", got.Status)
	}
}

func TestParseTaskFilenameRejectsMissingID(t *testing.T) {
	if _, err := domain.ParseTaskFilename("2026-08-13 .md"); err == nil {
		t.Fatal("expected error for empty id")
	}
}

func TestParseTaskFilenameRejectsBadDate(t *testing.T) {
	if _, err := domain.ParseTaskFilename("not-a-date id.md"); err == nil {
		t.Fatal("expected error for invalid date prefix")
	}
}

func TestWorktreeName(t *testing.T) {
	if got, want := domain.WorktreeName("host-kestra"), "tasks-host-kestra"; got != want {
		t.Fatalf("worktree name = %q, want %q", got, want)
	}
}

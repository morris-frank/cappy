package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// One poll brings the vault's notes and copies no capture: the data root
// holds the cursor and nothing of custody.
func TestMeetingPoll_SyncsTheVaultAndCopiesNothing(t *testing.T) {
	local := clitest.IsolatedStore(t)
	meeting := sealedNote(intakedomain.SourceKindZotero, "m", "Weekly", "2026-11-10", "words")
	remote := startVaultServe(t, map[string]map[string]any{
		"": {"reset": true, "cursor": "c1", "files": []any{vaultFile("meetings/Weekly.md", meeting)}},
	})
	t.Setenv(envCorpusURL, remote.base)
	t.Setenv(envCorpusToken, "ada-token")
	writeCappyConfig(t, local, "[fetch]\n")
	root := t.TempDir()
	t.Setenv(envVaultDir, root)

	pollVault(t.Context(), os.Getenv)
	if _, err := os.Stat(filepath.Join(root, "meetings", "Weekly.md")); err != nil {
		t.Errorf("the poll brought no note: %v", err)
	}
	for _, copied := range []string{"intake", "meetings"} {
		if _, err := os.Stat(filepath.Join(local, copied)); !os.IsNotExist(err) {
			t.Errorf("the poll copied custody into the data root's %s/", copied)
		}
	}
}

// [fetch] poll_seconds sets the interval, never under the floor.
func TestMeetingPoll_TheIntervalIsConfigured(t *testing.T) {
	local := clitest.IsolatedStore(t)
	writeCappyConfig(t, local, "[fetch]\n")
	if got := meetingPollEvery(); got != meetingPollFloor {
		t.Errorf("unset interval = %v, want %v", got, meetingPollFloor)
	}
	writeCappyConfig(t, local, "[fetch]\npoll_seconds = 120\n")
	if got := meetingPollEvery(); got != meetingPollFloor {
		t.Errorf("interval under the floor = %v, want %v", got, meetingPollFloor)
	}
	writeCappyConfig(t, local, "[fetch]\npoll_seconds = 3600\n")
	if got := meetingPollEvery(); got != time.Hour {
		t.Errorf("configured interval = %v, want 1h", got)
	}
}

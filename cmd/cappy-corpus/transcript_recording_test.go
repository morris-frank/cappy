package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A transcript made of a held recording joins its meeting: by the keys the
// recording carries, or by a link the verb records where it carries none.
func TestExecute_Transcript_JoinsTheRecordingsMeeting(t *testing.T) {
	for name, pairKey := range map[string]string{"keyed": "19:call-01", "keyless": ""} {
		t.Run(name, func(t *testing.T) {
			root := hostedRoot(t)
			t.Setenv(envVaultDir, t.TempDir())
			recording := seedDatedRecording(t, root, pairKey, "a recording of "+name)
			file := filepath.Join(t.TempDir(), "call.md")
			note := "---\ntype: transcript\nmarioModel: \"openrouter:test\"\n---\n\nA: Hello.\n\nB: Hi there.\n"
			if err := os.WriteFile(file, []byte(note), 0o600); err != nil {
				t.Fatal(err)
			}

			if code, _, stderr := runOverride(t, "corpus", "transcript", recording, file); code != exitOK {
				t.Fatalf("transcript = %d; stderr = %s", code, stderr)
			}
			rows := projectedRows(t, root)
			if len(rows) != 1 {
				t.Fatalf("index = %v, want one meeting", rows)
			}
			parts, _ := rows[0]["parts"].([]any)
			if len(parts) != 2 || rows[0]["status"] == "needs-transcript" {
				t.Errorf("row = %v, want the recording and its transcript", rows[0])
			}
		})
	}
}

// A hash naming no held recording is exit 2, and nothing is written.
func TestExecute_Transcript_RefusesARecordingCustodyLacks(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	file := filepath.Join(t.TempDir(), "call.md")
	if err := os.WriteFile(file, []byte("A: Hello.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := runOverride(t, "corpus", "transcript", "sha256:"+strings.Repeat("0", 64), file)
	if code != exitInvalidInvocation || !strings.Contains(stderr, "no recording") {
		t.Fatalf("transcript = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr)
	}
	if _, err := os.Stat(filepath.Join(root, "meetings", "store")); !os.IsNotExist(err) {
		t.Errorf("a meeting was assembled: %v", err)
	}
}

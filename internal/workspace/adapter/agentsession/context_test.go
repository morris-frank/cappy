package agentsession

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func transcript(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "session.jsonl")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func usageLine(input, output, creation, read int) string {
	b, _ := json.Marshal(map[string]any{
		"type": "assistant",
		"message": map[string]any{
			"usage": map[string]any{
				"input_tokens":                input,
				"output_tokens":               output,
				"cache_creation_input_tokens": creation,
				"cache_read_input_tokens":     read,
			},
		},
	})
	return string(b)
}

// Cache reads are the bulk of a long session's context and the field it is
// most tempting to leave out, since it is the one that costs nothing. Leaving
// it out reports a session two turns from full as nearly empty, which is the
// opposite of the warning the meter exists to give.
func TestContextCountsEverythingTheTurnCarried(t *testing.T) {
	path := transcript(t, usageLine(2, 296, 704, 123648))
	if got, want := lastContextTokens(path), 2+296+704+123648; got != want {
		t.Errorf("lastContextTokens = %d, want %d", got, want)
	}
}

// The last turn is the current occupancy; an earlier one is history. A reader
// that returned the first match would report a session as empty forever.
func TestTheLastTurnIsTheOneReported(t *testing.T) {
	path := transcript(t,
		usageLine(1, 1, 0, 1000),
		`{"type":"user","message":{"content":"hello"}}`,
		usageLine(1, 1, 0, 90000),
	)
	if got := lastContextTokens(path); got != 90002 {
		t.Errorf("lastContextTokens = %d, want the final turn's 90002", got)
	}
}

// These files belong to another program and are appended to while cappy reads
// them, so a truncated or unparseable line is ordinary. Nothing here may fail
// the board, and nothing may report a number it did not read.
func TestAnUnreadableTranscriptReportsNothing(t *testing.T) {
	for name, path := range map[string]string{
		"missing":   filepath.Join(t.TempDir(), "absent.jsonl"),
		"empty":     transcript(t, ""),
		"no usage":  transcript(t, `{"type":"user","message":{"content":"hi"}}`),
		"truncated": transcript(t, `{"type":"assistant","message":{"usage":{"input_toke`),
		"zeroed":    transcript(t, usageLine(0, 0, 0, 0)),
	} {
		if got := lastContextTokens(path); got != 0 {
			t.Errorf("%s: lastContextTokens = %d, want 0", name, got)
		}
	}
}

// The tail bound is what keeps a refresh proportional to the last few turns
// rather than to the whole session. A record past it is not reported, and in
// particular is not reported as a stale current occupancy.
func TestOnlyTheTailIsRead(t *testing.T) {
	filler := `{"type":"user","message":{"content":"` + strings.Repeat("x", 4096) + `"}}`
	lines := []string{usageLine(1, 1, 0, 500000)}
	for len(strings.Join(lines, "\n")) < contextTail*2 {
		lines = append(lines, filler)
	}

	if got := lastContextTokens(transcript(t, lines...)); got != 0 {
		t.Errorf("lastContextTokens = %d, want 0 for a record past the tail bound", got)
	}
}

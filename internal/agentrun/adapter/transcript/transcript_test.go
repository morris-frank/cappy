package transcript_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter/transcript"
)

func writeTranscript(t *testing.T, root, project, name, body string) string {
	t.Helper()
	dir := filepath.Join(root, "projects", project)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}
	return path
}

func line(stamp string, input, output, cacheCreation, cacheRead int64) string {
	return `{"timestamp":"` + stamp + `","type":"assistant","message":{"usage":{` +
		`"input_tokens":` + itoa(input) +
		`,"output_tokens":` + itoa(output) +
		`,"cache_creation_input_tokens":` + itoa(cacheCreation) +
		`,"cache_read_input_tokens":` + itoa(cacheRead) + `}}}` + "\n"
}

func itoa(n int64) string {
	if n == 0 {
		return "0"
	}
	var digits []byte
	for n > 0 {
		digits = append([]byte{byte('0' + n%10)}, digits...)
		n /= 10
	}
	return string(digits)
}

// The single hardcoded ~/.claude glob this replaced reported one profile's burn
// on a machine running several, which reads exactly like a quiet afternoon.
func TestUsageIsSummedAcrossEveryProfileDirectory(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	writeTranscript(t, first, "one", "a.jsonl", line("2026-09-18T11:00:00.000Z", 10, 1, 0, 9999))
	writeTranscript(t, second, "two", "b.jsonl", line("2026-09-18T11:10:00.000Z", 20, 2, 5, 9999))

	usage, err := transcript.New(first, second).Usage(context.Background(), time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if len(usage) != 2 {
		t.Fatalf("read %d records, want one from each root: %+v", len(usage), usage)
	}
	// Cache reads are the cheap part and most of the volume; nine thousand of
	// them on each line must not reach the units.
	if got := usage[0].Units() + usage[1].Units(); got != (10+4)+(20+8+5) {
		t.Errorf("units = %d, want the cache reads excluded", got)
	}
}

// A transcript being appended to while this reads it ends in half a line, and
// a half-written line is not a corrupt week.
func TestAnUnparseableLineCostsNobodyTheRestOfTheFile(t *testing.T) {
	root := t.TempDir()
	writeTranscript(t, root, "one", "a.jsonl",
		line("2026-09-18T11:00:00.000Z", 10, 0, 0, 0)+
			`{"type":"user","message":{"content":"no usage here"}}`+"\n"+
			`{"timestamp":"2026-09-18T11:05:00.000Z","message":{"usage":{"input_`+"\n"+
			line("2026-09-18T11:10:00.000Z", 20, 0, 0, 0))

	usage, err := transcript.New(root).Usage(context.Background(), time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if len(usage) != 2 {
		t.Fatalf("read %d records, want the two whole ones: %+v", len(usage), usage)
	}
}

// A configured subscription nothing has been launched under yet has no
// transcripts, and a board that failed over it would report nothing for the
// profiles that do.
func TestARootThatDoesNotExistIsNotAFailure(t *testing.T) {
	usage, err := transcript.New(filepath.Join(t.TempDir(), "never"), "").Usage(context.Background(), time.Now().Add(-time.Hour))
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if len(usage) != 0 {
		t.Errorf("read %+v, want nothing", usage)
	}
}

func TestARecordOlderThanTheWindowIsNotRead(t *testing.T) {
	root := t.TempDir()
	path := writeTranscript(t, root, "one", "a.jsonl", line("2026-09-10T11:00:00.000Z", 10, 0, 0, 0))
	// The file itself is fresh, so this asserts the record's own stamp is read
	// and not only the file's mtime.
	if err := os.Chtimes(path, time.Now(), time.Now()); err != nil {
		t.Fatalf("chtimes: %v", err)
	}

	usage, err := transcript.New(root).Usage(context.Background(), time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("Usage: %v", err)
	}
	if len(usage) != 0 {
		t.Errorf("read %+v, want nothing from before the window", usage)
	}
}

// The board reads the burn every few seconds, and a week of transcripts is
// mostly files nothing has written since the last read: one whose size and
// mtime have not moved is answered from the last scan, and one that grew is
// read again.
func TestAnUnchangedTranscriptIsNotRescanned(t *testing.T) {
	root := t.TempDir()
	path := writeTranscript(t, root, "one", "a.jsonl", line("2026-09-18T11:00:00.000Z", 10, 0, 0, 0))
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	since := time.Date(2026, 9, 18, 0, 0, 0, 0, time.UTC)
	reader := transcript.New(root)
	if _, err := reader.Usage(context.Background(), since); err != nil {
		t.Fatalf("Usage: %v", err)
	}

	// The same size and mtime over other words: only a rescan would see them.
	rewritten := line("2026-09-18T11:00:00.000Z", 90, 0, 0, 0)
	if err := os.WriteFile(path, []byte(rewritten), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(path, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	usage, err := reader.Usage(context.Background(), since)
	if err != nil || len(usage) != 1 || usage[0].InputTokens != 10 {
		t.Fatalf("an unchanged file read %+v, %v; want the first scan's record", usage, err)
	}

	if err := os.WriteFile(path, []byte(rewritten+line("2026-09-18T11:10:00.000Z", 20, 0, 0, 0)), 0o600); err != nil {
		t.Fatal(err)
	}
	usage, err = reader.Usage(context.Background(), since)
	if err != nil || len(usage) != 2 || usage[0].InputTokens != 90 {
		t.Fatalf("a grown file read %+v, %v; want it scanned again", usage, err)
	}
}

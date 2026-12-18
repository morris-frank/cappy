package theme

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// A record read back off a file is drawn as the handler would have drawn it
// live, whether it was written as JSON or as slog's text.
func TestLogRecordDrawsAFileRecordAsTheHandlerDrawsItLive(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	at := time.Date(2026, 9, 26, 14, 3, 7, 0, time.UTC)
	record := slog.NewRecord(at, slog.LevelWarn, "serve: poll failed", 0)
	record.AddAttrs(slog.String("err", "409 conflict"), slog.Group("chat", slog.Int("attempt", 3)))

	var live bytes.Buffer
	if err := NewLogHandler(&live, slog.LevelDebug).Handle(context.Background(), record); err != nil {
		t.Fatal(err)
	}
	want := strings.TrimSuffix(live.String(), "\n")

	for name, handler := range map[string]func(*bytes.Buffer) slog.Handler{
		"json": func(b *bytes.Buffer) slog.Handler { return slog.NewJSONHandler(b, nil) },
		"text": func(b *bytes.Buffer) slog.Handler { return slog.NewTextHandler(b, nil) },
	} {
		var file bytes.Buffer
		if err := handler(&file).Handle(context.Background(), record); err != nil {
			t.Fatal(err)
		}
		var drawn bytes.Buffer
		if _, err := io.WriteString(NewWriter(&drawn), LogRecords([]string{strings.TrimSuffix(file.String(), "\n")})[0]); err != nil {
			t.Fatal(err)
		}
		if got := drawn.String(); got != want {
			t.Errorf("%s: LogRecords(%q) = %q, want %q", name, file.String(), got, want)
		}
	}
}

// A line that is no record is drawn as written, never dropped.
func TestLogRecordDrawsALineThatIsNoRecordAsWritten(t *testing.T) {
	t.Parallel()
	for _, line := range []string{"panic: runtime error", "{not json", ""} {
		if got := LogRecords([]string{line})[0]; got != line {
			t.Errorf("LogRecords(%q) = %q, want it unchanged", line, got)
		}
	}
}

// The handler draws a record as the scheme's log line, a group's members as
// dotted keys.
func TestTheHandlerDrawsARecordAsTheSchemesLogLine(t *testing.T) {
	t.Parallel()
	at := time.Date(2026, 9, 26, 14, 3, 7, 0, time.UTC)
	record := slog.NewRecord(at, slog.LevelError, "serve: poll failed", 0)
	record.AddAttrs(slog.String("err", "409"), slog.Group("chat", slog.Int("attempt", 3)))

	h := &logHandler{style: logComponents()}
	want := logComponents().LogLine(at, slog.LevelError, "serve: poll failed", slog.String("err", "409"), slog.String("chat.attempt", "3"))
	if got := h.format(record); got != want {
		t.Errorf("format = %q, want the scheme's log line %q", got, want)
	}
}

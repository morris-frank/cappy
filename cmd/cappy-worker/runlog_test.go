package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// describeInput is the derivation edge a run record is built from, and the fold
// inlined it: `speak` and `transcribe` used to reach
// internal/intake/adapter/localfile, whose TestReader_Capture asserted exactly
// these values, and TestBinaryLinks denies internal/intake to this binary. The
// copy arrived with no test covering it, so the four fields it yields for a
// recording were pinned by nothing on this side of the boundary — while
// cmd/cappy-corpus/runlog_reader_test.go's comment claims a divergence between
// the two spellings "shows up as a failing assertion". This is that assertion.
func TestDescribeInputNamesTheRecordingItHashed(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standup.m4a")
	if err := os.WriteFile(path, []byte("not really audio"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	inputs := describeInput(context.Background(), path)

	if len(inputs) != 1 {
		t.Fatalf("describeInput returned %d inputs, want the one file it was given", len(inputs))
	}
	got := inputs[0]
	if got.Kind != "audio" {
		t.Errorf("Kind = %q, want %q — the kind is the media type's first segment, not a constant", got.Kind, "audio")
	}
	if got.MediaType != "audio/mp4" {
		t.Errorf("MediaType = %q, want %q from the explicit table", got.MediaType, "audio/mp4")
	}
	if got.Location != path {
		t.Errorf("Location = %q, want the path that was read", got.Location)
	}
	if got.ContentHash == "" {
		t.Error("ContentHash is empty; a run record with no hash is not a derivation edge")
	}
}

// An extension the table does not name is not an error and is not audio: the
// run still records, as a file.
func TestDescribeInputFallsBackToAnOpaqueFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "notes.bin")
	if err := os.WriteFile(path, []byte("bytes"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	inputs := describeInput(context.Background(), path)

	if len(inputs) != 1 {
		t.Fatalf("describeInput returned %d inputs, want one", len(inputs))
	}
	if inputs[0].Kind != "file" || inputs[0].MediaType != "application/octet-stream" {
		t.Errorf("Kind/MediaType = %q/%q, want file/application/octet-stream", inputs[0].Kind, inputs[0].MediaType)
	}
}

// A cancelled context yields no inputs rather than an error, and it is checked
// rather than ignored because the reader this replaced checked it: an
// interrupted run still records, and hashing a file the operator has stopped
// waiting for is work nobody asked for.
func TestDescribeInputHashesNothingAfterCancellation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "standup.m4a")
	if err := os.WriteFile(path, []byte("not really audio"), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if inputs := describeInput(ctx, path); inputs != nil {
		t.Errorf("describeInput returned %v, want nil for a cancelled context", inputs)
	}
}

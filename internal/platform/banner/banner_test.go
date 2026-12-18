package banner_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/banner"
)

func TestLine(t *testing.T) {
	tests := []struct {
		title string
		tool  string
		want  string
	}{
		{title: "cappy-corpus", tool: "", want: "cappy-corpus"},
		{title: "cappy-corpus", tool: "ingest", want: "cappy-corpus · ingest"},
		// The title is the caller's, so two binaries reading the same tool
		// name announce two different tools. That is the whole change.
		{title: "cappy-worker", tool: "status", want: "cappy-worker · status"},
	}

	for _, tt := range tests {
		if got := banner.Line(tt.title, tt.tool); got != tt.want {
			t.Errorf("Line(%q, %q) = %q, want %q", tt.title, tt.tool, got, tt.want)
		}
	}
}

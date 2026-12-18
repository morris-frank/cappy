package app_test

import (
	"slices"
	"testing"

	"github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// The set is closed: whatever a store hands back, the word is one of
// RunWords, and each recorded status earns a word of its own.
func TestStatusWordIsClosed(t *testing.T) {
	for recorded, want := range map[string]string{
		string(domain.RunStatusCompleted): app.WordOK,
		string(domain.RunStatusFailed):    app.WordFailed,
		"":                                app.WordUnknown,
		"partial":                         app.WordUnknown,
	} {
		got := app.StatusWord(recorded)
		if got != want {
			t.Errorf("StatusWord(%q) = %q, want %q", recorded, got, want)
		}
		if !slices.Contains(app.RunWords(), got) {
			t.Errorf("StatusWord(%q) = %q, which RunWords does not hold", recorded, got)
		}
	}
	if got, want := app.RunWords(), []string{app.WordOK, app.WordFailed, app.WordUnknown}; !slices.Equal(got, want) {
		t.Errorf("RunWords() = %q, want %q", got, want)
	}
}

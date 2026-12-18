package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

// Every surface that says how a run went says it in runlog's closed set: the
// glyph vocabulary holds a mark for each word, the terminal draws the mark
// and the word, and chat spells the same word for the same record.
func TestRunWordsAreSpelledOneWayEverywhere(t *testing.T) {
	for _, word := range runlogapp.RunWords() {
		if theme.NerdFont().StatusMark(word) == word {
			t.Errorf("theme.Glyphs has no mark for run word %q", word)
		}
	}

	runs := map[string]domain.Run{
		runlogapp.WordOK:     completed(t, 1, "mario speak", "mario speak"),
		runlogapp.WordFailed: failed(t, 2, "mario transcribe", "mario transcribe", "io"),
	}
	for word, run := range runs {
		for _, glyphs := range []theme.Glyphs{theme.NerdFont(), theme.PlainWords()} {
			var out bytes.Buffer
			renderRuns(&out, theme.CLIAt("cappy-worker", theme.Appearance{}, glyphs, theme.TerminalProfile()), "", []domain.Run{run})
			if !strings.Contains(ansi.Strip(out.String()), "  "+glyphs.Status(word)+" ") {
				t.Errorf("the terminal drew %q for a %s run, want %q", out.String(), word, glyphs.Status(word))
			}
		}
	}
}

package main

import (
	"bytes"
	"strconv"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// captureReads is what each capture verb's help must say it reads: the
// source, and the kinds it produces from it.
var captureReads = []struct {
	path  []string
	reads [][]string
}{
	{[]string{"capture", "pull", "teams"}, [][]string{{"teams", "recording", "transcript"}, {"onedrive", "recording"}}},
	{[]string{"capture", "pull", "hubspot"}, [][]string{{"hubspot", "message"}}},
	{[]string{"capture", "pull", "slack"}, [][]string{{"slack", "message", "huddle_notes"}}},
	{[]string{"capture", "pull", "zotero"}, [][]string{{"zotero", "attachment", "citation"}}},
	{[]string{"capture", "pull", "literature"}, [][]string{{"literature", "pubmed-record", "biorxiv-record", "fulltext"}}},
}

// readsLine is the help line naming source and each of its kinds under g.
func readsLine(help string, g theme.Glyphs, read []string) string {
	for _, line := range strings.Split(ansi.Strip(help), "\n") {
		if !strings.HasPrefix(strings.TrimSpace(line), g.SourceLabel(read[0])) {
			continue
		}
		matched := true
		for _, kind := range read[1:] {
			matched = matched && strings.Contains(line, g.FileKindLabel(kind))
		}
		if matched {
			return line
		}
	}
	return ""
}

func TestEveryCaptureVerbsHelpNamesItsSourcesAndKindsAsMarksUnderTheFont(t *testing.T) {
	for _, tt := range captureReads {
		cmd, _, err := newRootCmd().Find(tt.path)
		if err != nil {
			t.Fatalf("%v: %v", tt.path, err)
		}
		help := cli.Help(cmd, theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.NerdFont(), theme.TerminalProfile()))
		for _, read := range tt.reads {
			line := readsLine(help, theme.NerdFont(), read)
			if line == "" {
				t.Errorf("%v help = %q, want %v drawn as marks and words", tt.path, help, read)
				continue
			}
			// The mark is there, not only the word: a source whose label fell
			// back to its word would pass the prefix check above.
			if !strings.Contains(line, theme.NerdFont().Source(read[0])+" "+read[0]) {
				t.Errorf("%v: line %q draws %s without its mark", tt.path, line, read[0])
			}
		}
	}
}

func TestEveryCaptureVerbsHelpIsWordsWithoutTheFontOrATerminal(t *testing.T) {
	for _, tt := range captureReads {
		for _, flags := range [][]string{{"--help"}, {"--help", "--no-glyphs"}} {
			args := append(append([]string{}, tt.path...), flags...)
			var stdout, stderr bytes.Buffer
			if code := execute(args, &stdout, &stderr); code != exitOK {
				t.Fatalf("execute(%v) = %d; stderr = %s", args, code, stderr.String())
			}
			for _, read := range tt.reads {
				if readsLine(stdout.String(), theme.PlainWords(), read) == "" {
					t.Errorf("%v stdout = %q, want %v as words", args, stdout.String(), read)
				}
			}
			if strings.ContainsFunc(stdout.String(), func(r rune) bool { return r >= 0xe000 && r <= 0xf8ff || r >= 0xf0000 }) {
				t.Errorf("%v drew a mark into a stream that is not a terminal: %q", args, stdout.String())
			}
		}
	}
}

func TestEveryCaptureVerbsHelpFitsTheTerminalItIsReadingOn(t *testing.T) {
	for _, width := range []int{50, 60, 80} {
		t.Setenv("COLUMNS", strconv.Itoa(width))
		for _, tt := range captureReads {
			cmd, _, _ := newRootCmd().Find(tt.path)
			var stdout, stderr bytes.Buffer
			execute(append(append([]string{}, tt.path...), "--help"), &stdout, &stderr)
			// Under the font too: the writer is what folds, and a mark is a
			// cell the measurement must count.
			nerd := theme.Fold(cli.Help(cmd, theme.CLIAt("cappy-corpus", theme.Appearance{}, theme.NerdFont(), theme.TerminalProfile())), width)
			for _, stream := range []string{stdout.String(), stderr.String(), nerd} {
				for _, line := range strings.Split(stream, "\n") {
					if cells := ansi.StringWidth(line); cells > width {
						t.Errorf("%v at %d: line is %d cells: %q", tt.path, width, cells, line)
					}
				}
			}
		}
	}
}

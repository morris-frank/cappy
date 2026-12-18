package plaintext_test

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/morris-frank/cappy/internal/transform/plaintext"
)

// Each fixture is one shape a transcript arrives in, its words invented and
// its layout the export's: the legacy archive's bold speaker alone on a line, Gemini's bold
// "Name:" under timestamp headings, sp_ops_base's bare "Name:" lines, and a
// Google Recorder .txt that names no speaker at all, and cappy's own meeting
// note, read back past its frontmatter, fences and spans.
func TestParse_EachExportShape(t *testing.T) {
	tests := []struct {
		fixture string
		want    []plaintext.Utterance
	}{
		{"legacy-archive.md", []plaintext.Utterance{
			{Speaker: "Speaker 1", Text: "Morning all. The trial plots in the north field are sampled. We still owe the lab the last two cores."},
			{Speaker: "Speaker 2", Text: "Good. I will chase the courier today."},
		}},
		{"gemini.md", []plaintext.Utterance{
			{Speaker: plaintext.UnknownSpeaker, Text: "Sep 20, 2026"},
			{Speaker: "Ada Example", Text: "Shall we start with the benchmark results?"},
			{Speaker: "Ben Example", Text: "Yes. The reference sites came back clean. The two outliers were resampled."},
			{Speaker: "Ada Example", Text: "Then we can send the summary."},
		}},
		{"sp_ops_base.md", []plaintext.Utterance{
			{Speaker: "Ada Example", Text: "Ops check-in, week 38."},
			{Speaker: "Ben Example", Text: "Freezer two is back within range. It was the door seal."},
			{Speaker: "Ada Example", Text: "Log it in the maintenance sheet."},
		}},
		{"mario_note.md", []plaintext.Utterance{
			{Speaker: "Ada Example", Text: "Are the cores back?"},
			{Speaker: "Ben Example", Text: "Yes, all twelve."},
			{Speaker: "Ada Example", Text: "Good."},
		}},
		{"recorder.txt", []plaintext.Utterance{
			{Speaker: plaintext.UnknownSpeaker, Text: "okay so this is the walk through the greenhouse the bench on the left holds the inoculated pots and the controls are on the right"},
		}},
	}
	for _, tt := range tests {
		t.Run(tt.fixture, func(t *testing.T) {
			body, err := os.ReadFile(filepath.Join("testdata", tt.fixture))
			if err != nil {
				t.Fatalf("read fixture: %v", err)
			}
			if got := plaintext.Parse(string(body)); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse() =\n%+v\nwant\n%+v", got, tt.want)
			}
		})
	}
}

// A colon is not a speaker on its own: a URL, a clock time or a sentence that
// happens to hold one continues the utterance it is in.
func TestParse_AColonInsideASentenceIsNoSpeaker(t *testing.T) {
	got := plaintext.Parse("Ada: the link is https://example.org/a\nwe met at 10:30 and the plan was simple: sample first\n")
	want := []plaintext.Utterance{{Speaker: "Ada", Text: "the link is https://example.org/a we met at 10:30 and the plan was simple: sample first"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse() = %+v, want %+v", got, want)
	}
}

func TestParse_NothingSpokenIsNoUtterance(t *testing.T) {
	if got := plaintext.Parse("\n# Transcript\n\n"); len(got) != 0 {
		t.Errorf("Parse() = %+v, want none", got)
	}
}

// A meeting summary's bold lead-ins are its structure, not its speakers: a
// label holding a lowercase word or a possessive ("Ada reinforced", "Ben's
// framing", "Current state") continues the utterance it is in, while a name,
// its particles and a placeholder speaker still start one.
func TestParse_ASummarysLeadInIsNoSpeaker(t *testing.T) {
	got := plaintext.Parse("**Ada Example:** Opening words.\n**Ada reinforced:** the lab can run it.\n**Ben's framing:** a bigger market.\n**Current state**\nstill manual.\nJan van Dijk: Agreed.\nSpeaker 2: Fine.\n")
	want := []plaintext.Utterance{
		{Speaker: "Ada Example", Text: "Opening words. **Ada reinforced:** the lab can run it. **Ben's framing:** a bigger market. **Current state** still manual."},
		{Speaker: "Jan van Dijk", Text: "Agreed."},
		{Speaker: "Speaker 2", Text: "Fine."},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse() =\n%+v\nwant\n%+v", got, want)
	}
}

func TestNamed(t *testing.T) {
	for label, want := range map[string]bool{
		"Ada Example": true, "Jan van Dijk": true, "Speaker 2": true, "SPEAKER_02": true, "Franziska Böwer": true,
		"Ada reinforced": false, "Ben's framing": false, "Current state": false, "Agreed unanimously.": false, "type": false,
	} {
		if got := plaintext.Named(label); got != want {
			t.Errorf("Named(%q) = %v, want %v", label, got, want)
		}
	}
}

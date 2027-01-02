package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/gen/contract/transcriptline"
	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	transcribe "github.com/morris-frank/cappy/internal/transform/transcribe/domain"
)

// A reference and a hypothesis are each schemas/transcript-line JSONL, one
// segment a line (who[0] the speaker, lang "de", "en" or "mul" for a
// code-switched segment), or a rendered meeting note read as its turns. A
// term list is plain text, one term a line, # for a comment.

func newScoreCmd() *cobra.Command {
	var reference, hypothesis, terms string
	var asJSON, byTime bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "recording-score")
	cmd.Long = "Score each hypothesis transcript against its reference: word error (WER), the\n" +
		"share of --terms occurrences not reproduced exactly, speaker-attributed word error\n" +
		"under the best speaker mapping (cpWER), and named-speaker accuracy where both sides\n" +
		"name people; per file, pooled, and by the reference segment's language.\n" +
		"Files are transcript-line JSONL or rendered meeting notes (.md); given directories,\n" +
		"files pair by name without extension. --by-time scores only who spoke, by time\n" +
		"overlap, for a reference whose words differ (a meeting platform's own transcript)."
	cmd.Flags().StringVar(&reference, "reference", "", "the hand-checked transcript, or a directory of them")
	cmd.Flags().StringVar(&hypothesis, "hypothesis", "", "the transcript to score, or a directory of them")
	cmd.Flags().StringVar(&terms, "terms", "", "domain terms to check, one a line")
	cmd.Flags().BoolVar(&asJSON, "json", false, "write one JSON object instead of a table")
	cmd.Flags().BoolVar(&byTime, "by-time", false, "score speaker attribution alone, aligned on time")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		if reference == "" || hypothesis == "" {
			return cli.InvalidInvocation(cmd, "name a --reference and a --hypothesis")
		}
		return recordingScore(cmd.OutOrStdout(), cmd.ErrOrStderr(), reference, hypothesis, terms, asJSON, byTime)
	}
	return cmd
}

// scored is one file's report, either kind.
type scored struct {
	Name   string                 `json:"name"`
	Words  *transcribe.Report     `json:"words,omitempty"`
	ByTime *transcribe.TimeReport `json:"byTime,omitempty"`
}

func recordingScore(stdout, stderr io.Writer, reference, hypothesis, termsPath string, asJSON, byTime bool) error {
	pairs, err := pairFiles(reference, hypothesis)
	if err != nil {
		return err
	}
	var terms []string
	if termsPath != "" {
		if terms, err = readTerms(termsPath); err != nil {
			return err
		}
	}
	results := []scored{}
	pooled := scored{Name: "pooled"}
	for _, p := range pairs {
		if p.hyp == "" {
			// Unknown is not zero: an unscored meeting is said, not counted as perfect or lost.
			cli.Writef(stderr, "score: no hypothesis for %s\n", p.ref)
			continue
		}
		ref, err := readSegments(p.ref)
		if err != nil {
			return err
		}
		hyp, err := readSegments(p.hyp)
		if err != nil {
			return err
		}
		s := scored{Name: filepath.Base(p.ref)}
		if byTime {
			r := transcribe.ScoreByTime(ref, hyp)
			s.ByTime = &r
			if pooled.ByTime == nil {
				pooled.ByTime = &transcribe.TimeReport{}
			}
			pooled.ByTime.Add(r)
		} else {
			r := transcribe.Score(ref, hyp, terms)
			s.Words = &r
			if pooled.Words == nil {
				pooled.Words = &transcribe.Report{}
			}
			pooled.Words.Add(r)
		}
		results = append(results, s)
	}
	if len(results) == 0 {
		return cli.NewExitError(cli.ExitInvalidInvocation, errors.New("score: no reference had a hypothesis to score"))
	}
	if asJSON {
		return json.NewEncoder(stdout).Encode(map[string]any{"files": results, "pooled": pooled})
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	if byTime {
		cli.Writef(tw, "file\tlang\tspeech\tspeaker error\tname accuracy\n")
	} else {
		cli.Writef(tw, "file\tlang\twords\tWER\tterm error\tcpWER\tname accuracy\n")
	}
	for _, s := range append(results, pooled) {
		writeScored(tw, s)
	}
	return tw.Flush()
}

var langOrder = []string{transcribe.LangGerman, transcribe.LangEnglish, transcribe.LangMixed, transcribe.LangUnknown}

func writeScored(w io.Writer, s scored) {
	if s.ByTime != nil {
		row := func(label string, b transcribe.TimeBreakdown) {
			named := "–"
			if b.Names.RefMs > 0 {
				named = percent(float64(b.Names.RightMs)/float64(b.Names.RefMs), true)
			}
			cli.Writef(w, "%s\t%s\t%ds\t%s\t%s\n", s.Name, label, b.Speaker.RefMs/1000, percent(b.Speaker.Rate()), named)
		}
		row("all", s.ByTime.TimeBreakdown)
		for _, lang := range langOrder {
			if b, ok := s.ByTime.ByLang[lang]; ok {
				row(lang, b)
			}
		}
		return
	}
	row := func(label string, b transcribe.Breakdown) {
		terms := "–"
		if b.Terms.Occurrences > 0 {
			terms = fmt.Sprintf("%d/%d", b.Terms.Missed, b.Terms.Occurrences)
		}
		names := "–"
		if b.Names.Named > 0 {
			names = percent(float64(b.Names.Correct)/float64(b.Names.Named), true)
		}
		cli.Writef(w, "%s\t%s\t%d\t%s\t%s\t%s\t%s\n", s.Name, label, b.WER.Ref, percent(b.WER.Rate()), terms, percent(b.CpWER.Rate()), names)
	}
	row("all", s.Words.Breakdown)
	for _, lang := range langOrder {
		if b, ok := s.Words.ByLang[lang]; ok {
			row(lang, b)
		}
	}
}

func percent(rate float64, ok bool) string {
	if !ok {
		return "–"
	}
	return fmt.Sprintf("%.1f%%", 100*rate)
}

type filePair struct{ ref, hyp string }

// pairFiles pairs two files, or two directories' transcripts by name without
// extension; a reference with no hypothesis keeps an empty hyp.
func pairFiles(reference, hypothesis string) ([]filePair, error) {
	ri, err := os.Stat(reference)
	if err != nil {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("score: %w", err))
	}
	hi, err := os.Stat(hypothesis)
	if err != nil {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("score: %w", err))
	}
	if ri.IsDir() != hi.IsDir() {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, errors.New("score: --reference and --hypothesis must both be files or both directories"))
	}
	if !ri.IsDir() {
		return []filePair{{reference, hypothesis}}, nil
	}
	refs, err := transcripts(reference)
	if err != nil {
		return nil, err
	}
	hyps, err := transcripts(hypothesis)
	if err != nil {
		return nil, err
	}
	var pairs []filePair
	for _, stem := range slices.Sorted(maps.Keys(refs)) {
		pairs = append(pairs, filePair{refs[stem], hyps[stem]})
	}
	return pairs, nil
}

// transcripts maps each transcript in dir by its name without extension.
func transcripts(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("score: %w", err)
	}
	out := map[string]string{}
	for _, e := range entries {
		ext := filepath.Ext(e.Name())
		if e.IsDir() || (ext != ".jsonl" && ext != ".md") {
			continue
		}
		out[strings.TrimSuffix(e.Name(), ext)] = filepath.Join(dir, e.Name())
	}
	return out, nil
}

func readSegments(path string) ([]transcribe.Segment, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a transcript the dev named
	if err != nil {
		return nil, fmt.Errorf("score: %w", err)
	}
	if filepath.Ext(path) == ".md" {
		var out []transcribe.Segment
		for _, u := range note.Turns(string(raw)) {
			out = append(out, transcribe.Segment{Speaker: u.Speaker, StartMs: int(u.Start.Milliseconds()), EndMs: int(u.End.Milliseconds()), Text: u.Text})
		}
		return out, nil
	}
	var out []transcribe.Segment
	sc := bufio.NewScanner(strings.NewReader(string(raw)))
	sc.Buffer(nil, 16<<20)
	for n := 1; sc.Scan(); n++ {
		if strings.TrimSpace(sc.Text()) == "" {
			continue
		}
		var line transcriptline.TranscriptLine
		if err := json.Unmarshal(sc.Bytes(), &line); err != nil {
			return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("score: %s line %d: %w", path, n, err))
		}
		s := transcribe.Segment{StartMs: line.StartMs, EndMs: line.EndMs, Text: line.Text}
		if len(line.Who) > 0 {
			s.Speaker = line.Who[0]
		}
		if line.Lang != nil {
			s.Lang = *line.Lang
		}
		out = append(out, s)
	}
	return out, sc.Err()
}

func readTerms(path string) ([]string, error) {
	raw, err := os.ReadFile(path) //nolint:gosec // a term list the dev named
	if err != nil {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("score: %w", err))
	}
	var terms []string
	for _, line := range strings.Split(string(raw), "\n") {
		if line = strings.TrimSpace(line); line != "" && !strings.HasPrefix(line, "#") {
			terms = append(terms, line)
		}
	}
	return terms, nil
}

// newGoldCmd writes a note's turns as transcript lines: the first draft of a
// reference, which a person then corrects (and marks lang on) by hand.
func newGoldCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "recording-gold")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		raw, err := os.ReadFile(args[0])
		if err != nil {
			return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("gold: %w", err))
		}
		enc := json.NewEncoder(cmd.OutOrStdout())
		enc.SetEscapeHTML(false)
		for i, u := range note.Turns(string(raw)) {
			line := transcriptline.TranscriptLine{
				Id: fmt.Sprintf("u%d", i+1), Type: "utterance", Who: []string{u.Speaker},
				StartMs: int(u.Start.Milliseconds()), EndMs: int(u.End.Milliseconds()),
				// resp is the note until a person corrects the line and signs it.
				Resp: "cappy-note", Source: filepath.Base(args[0]), Text: u.Text,
			}
			if err := enc.Encode(line); err != nil {
				return err
			}
		}
		return nil
	}
	return cmd
}

package main

import (
	"bytes"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
)

// A made-up meeting: a hand-checked reference in transcript lines, and the
// same meeting as a rendered note whose engine garbled a name and a species.
const scoreReference = `{"id":"u1","type":"utterance","who":["Ada Lovelace"],"startMs":0,"endMs":4000,"lang":"de","resp":"a person","source":"made-up","text":"Der Befall mit Fusarium graminearum ist hoch."}
{"id":"u2","type":"utterance","who":["Bob Builder"],"startMs":4000,"endMs":8000,"lang":"mul","resp":"a person","source":"made-up","text":"Okay, then the Weizen trial goes ahead."}
`

const scoreNote = `---
title: "Made-up trial review"
---

<!-- mario:begin -->
# Made-up trial review

**Speaker 1** · 00:00:00–00:00:04
Der Befall mit Fusarium grammy ist hoch.

**Speaker 2** · 00:00:04–00:00:08
Okay then the Weizen trial goes ahead.
<!-- mario:end -->
`

func placeFile(t *testing.T, dir, name, body string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	writeFile(t, path, body)
	return path
}

func TestRecordingScorePrintsPerFileAndPooledByLanguage(t *testing.T) {
	refs, hyps := t.TempDir(), t.TempDir()
	placeFile(t, refs, "trial.jsonl", scoreReference)
	placeFile(t, refs, "unscored.jsonl", scoreReference)
	placeFile(t, hyps, "trial.md", scoreNote)
	terms := placeFile(t, t.TempDir(), "terms.txt", "# species\nFusarium graminearum\nWeizen\n")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"recording", "score", "--reference", refs, "--hypothesis", hyps, "--terms", terms}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	out := stdout.String()
	// 14 reference words, one substituted; one of two terms missed; the
	// anonymous speakers map one to one; names are not scored against placeholders.
	for _, want := range []string{"trial.jsonl  all    14     7.1%   1/2         7.1%   –", "trial.jsonl  de     7      14.3%  1/1", "trial.jsonl  mixed", "pooled"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(stderr.String(), "no hypothesis for") {
		t.Errorf("an unscored reference was not said: %q", stderr.String())
	}

	stdout.Reset()
	if code := execute([]string{"recording", "score", "--reference", filepath.Join(refs, "trial.jsonl"), "--hypothesis", filepath.Join(hyps, "trial.md"), "--by-time", "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	var got struct {
		Pooled struct {
			ByTime struct {
				Speaker struct{ RefMs, RightMs int }
			}
		}
	}
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Pooled.ByTime.Speaker.RefMs != 8000 || got.Pooled.ByTime.Speaker.RightMs != 8000 {
		t.Errorf("by-time = %+v", got.Pooled.ByTime.Speaker)
	}
}

func TestRecordingGoldWritesTranscriptLinesTheScoreReads(t *testing.T) {
	dir := t.TempDir()
	notePath := placeFile(t, dir, "trial.md", scoreNote)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"recording", "gold", notePath}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.HasPrefix(stdout.String(), `{"endMs":4000,"id":"u1","resp":"cappy-note","source":"trial.md","startMs":0,"text":"Der Befall mit Fusarium grammy ist hoch.","type":"utterance","who":["Speaker 1"]}`) {
		t.Fatalf("gold = %s", stdout.String())
	}
	gold := placeFile(t, dir, "trial.jsonl", stdout.String())
	stdout.Reset()
	if code := execute([]string{"recording", "score", "--reference", gold, "--hypothesis", notePath, "--json"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit %d: %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), `"WER":{"Sub":0,"Del":0,"Ins":0,"Ref":14}`) {
		t.Errorf("a note scored against its own gold is not perfect: %s", stdout.String())
	}
}

package domain

import (
	"strings"
	"testing"
	"time"
)

func TestASummaryIsVisibleOnlyToItsReaderWhileEveryInputIsStillTheirs(t *testing.T) {
	ada := Document{Source: "teams", Title: "with ada", Locator: "sha256:aa", Markdown: "ada's meeting"}
	bob := Document{Source: "teams", Title: "with bob", Locator: "sha256:bb", Markdown: "bob's meeting"}
	inputs, _ := Compact([]Document{ada})
	summary := Summary{Reader: "ada@acme.example", Inferred: true, GeneratedAt: time.Unix(1, 0), Inputs: inputs, Text: "ada met."}

	if !summary.VisibleTo("Ada@Acme.example", []Document{ada, bob}) {
		t.Error("ada's summary over ada's meeting is hidden from ada")
	}
	if summary.VisibleTo("bob@acme.example", []Document{ada, bob}) {
		t.Error("ada's summary is visible to bob, who can open the same meeting")
	}
	if summary.VisibleTo("ada@acme.example", []Document{bob}) {
		t.Error("a summary citing a meeting ada can no longer open is visible to her")
	}

	overBob, _ := Compact([]Document{ada, bob})
	built := Summary{Reader: "ada@acme.example", Inferred: true, Inputs: overBob, Text: "both met."}
	if built.VisibleTo("ada@acme.example", []Document{ada}) {
		t.Error("a summary built over a meeting ada could not open is visible to her")
	}
	if uninferred := (Summary{Reader: "ada@acme.example", Inputs: inputs, Text: "x"}); uninferred.VisibleTo("ada@acme.example", []Document{ada}) {
		t.Error("a summary not marked inferred is shown, as if it were custody's own words")
	}
	if empty := (Summary{Reader: "ada@acme.example", Inferred: true, Text: "x"}); empty.VisibleTo("ada@acme.example", []Document{ada}) {
		t.Error("a summary citing nothing is shown")
	}
}

func TestCompactCitesExactlyWhatItSendsWithinTheBudget(t *testing.T) {
	long := strings.Repeat("n", MaxSummaryDocumentChars+500)
	var docs []Document
	for i := range MaxSummaryInputChars/MaxSummaryDocumentChars + 3 {
		docs = append(docs, Document{Source: "teams", Title: "m", Locator: string(rune('a' + i)), Markdown: long})
	}
	inputs, message := Compact(docs)
	if len(inputs) == 0 || len(inputs) >= len(docs) {
		t.Fatalf("Compact cited %d of %d documents, want a budgeted prefix", len(inputs), len(docs))
	}
	if len([]rune(message)) > MaxSummaryInputChars+len(inputs)*200 {
		t.Errorf("the message is %d characters, over the budget", len([]rune(message)))
	}
	for _, input := range inputs {
		if !strings.Contains(message, input.Locator) || !strings.HasPrefix(input.Hash, "sha256:") {
			t.Errorf("input %+v is cited and not sent, or carries no hash", input)
		}
	}
	again, _ := Compact(docs)
	if !SameInputs(inputs, again) {
		t.Error("the same documents compacted twice cite different inputs")
	}
	changed := append([]Document{}, docs...)
	changed[0].Markdown = "revised"
	if moved, _ := Compact(changed); SameInputs(inputs, moved) {
		t.Error("a revised document compacts to the same inputs")
	}
}

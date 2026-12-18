package main

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"

	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

// The Corpus card is serve's corpus-status payload as the row writes it, and
// a failed read is unknown again, never the last reading.
func TestTheCorpusCardIsReadFromServesStatusRow(t *testing.T) {
	payload := `{"schemaVersion":1,"scope":"ada@acme.example","swept":true,"sweptAt":"2026-10-16T09:30:00Z",
		"sources":[{"source":"graph","state":"ok"},{"source":"slack","state":"failed"}],"meetings":3}`
	var fail error
	c := &deskCorpus{read: func(context.Context) (corpusStatus, error) {
		var s corpusStatus
		if fail != nil {
			return s, fail
		}
		return s, json.Unmarshal([]byte(payload), &s)
	}}
	card := func() menubar.Card {
		return menubar.For(c.with(func() menubar.Desk { return menubar.Desk{} })()).Page.Cards[0]
	}
	if got := card(); got.Value != "?" || got.Tone != menubar.ToneNone {
		t.Errorf("before a read: %+v", got)
	}
	c.refresh(t.Context())
	if got := card(); got.Value == "?" || got.Note != "1 failed" || got.Tone != menubar.ToneWarn {
		t.Errorf("a read: %+v", got)
	}
	fail = errors.New("refused")
	c.refresh(t.Context())
	if got := card(); got.Value != "?" {
		t.Errorf("a refused read: %+v, want unknown", got)
	}
}

// The Corpus card opens the hosted corpus page and writes nothing; with no
// corpus address it presses nothing and says so.
func TestTheCorpusCardOpensTheCorpusPage(t *testing.T) {
	var opened []string
	c := &deskCorpus{open: func(_ context.Context, page string) error { opened = append(opened, page); return nil }}
	bar := func() menubar.Bar { return menubar.For(c.with(func() menubar.Desk { return menubar.Desk{} })()) }
	if got := bar().Page.Cards[0]; got.Action != "" || got.Tip != "No corpus address" {
		t.Errorf("no address: %+v, want unpressable and said why", got)
	}
	c.page = "https://corpus.example"
	b := bar()
	if !b.Actions.Run(t.Context(), b.Page.Cards[0].Action, "") {
		t.Fatalf("an address: %+v, want pressable", b.Page.Cards[0])
	}
	if want := []string{"https://corpus.example/"}; !slices.Equal(opened, want) {
		t.Errorf("opened %v, want %v", opened, want)
	}
}

package app_test

import (
	"testing"

	app "github.com/morris-frank/cappy/internal/publish/app"
)

func TestKnownAnswersOnlyForTheValuesCappyWrites(t *testing.T) {
	for _, known := range app.Types() {
		if !known.Known() {
			t.Errorf("Types() lists %q, which Known() rejects", known)
		}
	}

	// A value the vault's own index may well recognise, and cappy does not
	// write. Known() answering "no" here is the point: it separates cappy's
	// output from everybody else's, and it is not a claim about the vault.
	if app.Type("daily").Known() {
		t.Error(`Known() accepted "daily", a type cappy does not produce`)
	}
	if app.Type("").Known() {
		t.Error("Known() accepted the empty type")
	}
}

func TestTheEmptyTypeResolvesToTheDefault(t *testing.T) {
	if got := app.Type("").OrDefault(); got != app.TypeNote {
		t.Errorf("Type(\"\").OrDefault() = %q, want %q", got, app.TypeNote)
	}
	if got := app.TypeTranscript.OrDefault(); got != app.TypeTranscript {
		t.Errorf("TypeTranscript.OrDefault() = %q, want it unchanged", got)
	}
}

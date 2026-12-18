package app_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/app"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

type fakeRedactor struct {
	out []byte
	err error
}

func (f fakeRedactor) Redact(context.Context, []byte) ([]byte, domain.Redaction, error) {
	return f.out, domain.Redaction{
		Redactor: "fake", Version: "1", RuleSet: "rules", Findings: map[string]int{"github-pat": 2},
	}, f.err
}

func TestRedactSessionStampsTheSidecarWithTheRedactedBytes(t *testing.T) {
	held := []byte(`{"text":"[REDACTED:github-pat]"}` + "\n")
	sidecar := domain.SessionCapture{Identity: agentlog.Identity{SessionID: "s1"}, Capture: domain.Capture{Source: agentlog.CaptureLocalFile, Local: &domain.LocalFile{}}}
	got, err := app.RedactSession(context.Background(), fakeRedactor{out: held}, []byte("raw"), &sidecar)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(held) {
		t.Fatalf("held %q, want the redactor's bytes", got)
	}
	local := sidecar.Capture.Local
	if local.Redaction.Redactor != "fake" || local.Redaction.Findings["github-pat"] != 2 {
		t.Fatalf("redaction = %+v", local.Redaction)
	}
	if want := fmt.Sprintf("sha256:%x", sha256.Sum256(held)); local.ContentHash != want {
		t.Fatalf("contentHash = %s, want the redacted bytes' %s", local.ContentHash, want)
	}
}

func TestRedactSessionHoldsNothingWhenRedactionFails(t *testing.T) {
	boom := errors.New("line 3")
	sidecar := domain.SessionCapture{Identity: agentlog.Identity{SessionID: "s1"}, Capture: domain.Capture{Source: agentlog.CaptureLocalFile, Local: &domain.LocalFile{}}}
	got, err := app.RedactSession(context.Background(), fakeRedactor{out: []byte("raw"), err: boom}, []byte("raw"), &sidecar)
	if !errors.Is(err, boom) || got != nil {
		t.Fatalf("got %q, %v; want no bytes and the redactor's error", got, err)
	}
	if sidecar.Capture.Local.ContentHash != "" {
		t.Fatalf("contentHash %s stamped for bytes nobody holds", sidecar.Capture.Local.ContentHash)
	}
}

// A capture with no local file is nothing this door holds.
func TestRedactSessionRefusesACaptureWithNoLocalFile(t *testing.T) {
	for _, sidecar := range []domain.SessionCapture{{Identity: agentlog.Identity{SessionID: "s1"}}, {}} {
		if got, err := app.RedactSession(context.Background(), fakeRedactor{out: []byte("held")}, []byte("raw"), &sidecar); err == nil || got != nil {
			t.Errorf("%s capture redacted to %q, %v; want refused", sidecar.Capture.Source, got, err)
		}
	}
}

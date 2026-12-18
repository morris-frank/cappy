package app_test

import (
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/automation/app"
	"github.com/morris-frank/cappy/internal/automation/domain"
)

// The capture pass admits exactly the meetings the auto-record pass would turn
// recording on for, a dead token admitting nothing of its user's.
func TestAdmitCaptureAdmitsWhatTheRecordingGateAdmits(t *testing.T) {
	window, err := domain.NewWindow(time.Now(), time.Now().Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	tn := newTenant()
	admissions, err := app.AdmitCapture(t.Context(), tn, tn, []string{"acme.example"}, window)
	if err != nil {
		t.Fatal(err)
	}
	if len(admissions) != 3 {
		t.Fatalf("admissions = %+v, want one per registrant", admissions)
	}
	want := map[string][]string{"ada": {"internal", "alias", "gone"}, "bob": {"bob-to-ada"}}
	for _, a := range admissions {
		if a.ID == "cy" {
			if a.Skipped == nil || len(a.JoinURLs) != 0 {
				t.Errorf("cy = %+v, want skipped with nothing admitted", a)
			}
			continue
		}
		if a.Skipped != nil || !slices.Equal(a.JoinURLs, want[a.ID]) {
			t.Errorf("%s admitted %v (skipped %v), want %v", a.ID, a.JoinURLs, a.Skipped, want[a.ID])
		}
	}
	if len(tn.writes) != 0 {
		t.Errorf("writes = %v, want the capture gate to write nothing", tn.writes)
	}
}

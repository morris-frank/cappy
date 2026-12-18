package domain_test

import (
	"errors"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
)

func validArtifact() domain.CapturedArtifact {
	return domain.CapturedArtifact{
		Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:abc", MediaType: "audio/wav"},
	}
}

func TestNewIntake(t *testing.T) {
	id := domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	source := domain.Source{Kind: domain.SourceKindLocalFile, Locator: "./meeting.wav"}
	capturedAt := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

	intake, err := domain.NewIntake(id, source, capturedAt, validArtifact(), domain.Association{})
	if err != nil {
		t.Fatalf("NewIntake() error = %v, want nil", err)
	}
	if intake.ID != id {
		t.Errorf("ID = %v, want %v", intake.ID, id)
	}
	if intake.Source != source {
		t.Errorf("Source = %v, want %v", intake.Source, source)
	}
}

func TestNewIntake_MissingRequiredFields(t *testing.T) {
	id := domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	source := domain.Source{Kind: domain.SourceKindLocalFile, Locator: "./meeting.wav"}
	capturedAt := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

	tests := map[string]struct {
		id         domain.IntakeID
		locator    string
		capturedAt time.Time
		wantErr    error
	}{
		"missing id":         {"", source.Locator, capturedAt, domain.ErrMissingID},
		"missing locator":    {id, "", capturedAt, domain.ErrMissingLocator},
		"missing capturedAt": {id, source.Locator, time.Time{}, domain.ErrMissingCaptured},
	}

	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s := domain.Source{Kind: domain.SourceKindLocalFile, Locator: tt.locator}
			_, err := domain.NewIntake(tt.id, s, tt.capturedAt, validArtifact(), domain.Association{})
			if !errors.Is(err, tt.wantErr) {
				t.Errorf("NewIntake() error = %v, want %v", err, tt.wantErr)
			}
		})
	}
}

func TestNewIntake_RejectsIncompleteArtifact(t *testing.T) {
	id := domain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8ae")
	source := domain.Source{Kind: domain.SourceKindLocalFile, Locator: "./meeting.wav"}
	capturedAt := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

	tests := map[string]func(domain.CapturedArtifact) domain.CapturedArtifact{
		"missing kind":        func(a domain.CapturedArtifact) domain.CapturedArtifact { a.Kind = ""; return a },
		"missing location":    func(a domain.CapturedArtifact) domain.CapturedArtifact { a.Location = ""; return a },
		"missing contentHash": func(a domain.CapturedArtifact) domain.CapturedArtifact { a.ContentHash = ""; return a },
		"missing mediaType":   func(a domain.CapturedArtifact) domain.CapturedArtifact { a.MediaType = ""; return a },
	}

	for name, breakIt := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := domain.NewIntake(id, source, capturedAt, breakIt(validArtifact()), domain.Association{})
			if err == nil {
				t.Fatalf("NewIntake() error = nil, want error for artifact with %s", name)
			}
		})
	}
}

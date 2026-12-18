package idgen_test

import (
	"regexp"
	"testing"

	"github.com/morris-frank/cappy/internal/runlog/adapter/idgen"
)

var uuidV7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestGenerator_NewRunID(t *testing.T) {
	id, err := idgen.New().NewRunID()
	if err != nil {
		t.Fatalf("NewRunID() error = %v, want nil", err)
	}
	if !uuidV7Pattern.MatchString(string(id)) {
		t.Errorf("NewRunID() = %q, want a UUIDv7", id)
	}
}

func TestGenerator_NewArtifactRefID(t *testing.T) {
	id, err := idgen.New().NewArtifactRefID()
	if err != nil {
		t.Fatalf("NewArtifactRefID() error = %v, want nil", err)
	}
	if !uuidV7Pattern.MatchString(string(id)) {
		t.Errorf("NewArtifactRefID() = %q, want a UUIDv7", id)
	}
}

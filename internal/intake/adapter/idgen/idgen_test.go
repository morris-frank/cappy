package idgen_test

import (
	"regexp"
	"testing"

	"github.com/morris-frank/cappy/internal/intake/adapter/idgen"
)

var uuidV7Pattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func TestGenerator_NewIntakeID(t *testing.T) {
	id, err := idgen.New().NewIntakeID()
	if err != nil {
		t.Fatalf("NewIntakeID() error = %v, want nil", err)
	}
	if !uuidV7Pattern.MatchString(string(id)) {
		t.Errorf("NewIntakeID() = %q, want a UUIDv7", id)
	}
}

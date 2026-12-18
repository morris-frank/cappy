package main

import (
	"testing"

	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// The vault half of what cmd/cappy-worker/objectstores_test.go used to hold. It
// followed noteStore and vaultRoot here because publication is this binary's
// alone; the dataStore cases stayed with the copy of dataStore they exercise.

// Hosted, there is no vault to publish into and no note is written: one in the
// bucket is read by nothing. Requiring CAPPY_VAULT_DIR anyway would make a
// hosted run fail on a directory it would never write to.
func TestHostedRunWritesNoNoteWithNoVaultSet(t *testing.T) {
	t.Setenv(envBucket, "example-project")
	// Explicitly absent. Left to the ambient environment this passes on a
	// machine that happens to have a vault, which is how it would stop testing
	// the thing it is named for. The profile is absent for the mirror reason:
	// an operator's CAPPY_PROFILE=workstation outranks the bucket, so left
	// ambient this fails on the one machine that has a vault to publish into.
	t.Setenv(envVaultDir, "")
	t.Setenv(runtime.EnvProfile, "")

	vault, err := vaultRoot()
	if err != nil {
		t.Fatalf("vaultRoot() error = %v, want nil with a bucket set", err)
	}

	notes, err := noteStore(vault)
	if err != nil {
		t.Fatalf("noteStore() error = %v, want nil", err)
	}
	if notes != nil {
		t.Errorf("noteStore() = %v, want no note store beside a bucket", notes)
	}
}

// Locally the vault is a real requirement, and an unset one is exit 4 rather
// than a note written into whatever directory cappy started in.
func TestNoBucketAndNoVaultIsADependencyFailure(t *testing.T) {
	t.Setenv(envVaultDir, "")

	if _, err := vaultRoot(); err == nil {
		t.Error("vaultRoot() error = nil, want a missing-dependency failure")
	}
}

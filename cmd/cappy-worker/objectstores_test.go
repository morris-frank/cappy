package main

import (
	"strings"
	"testing"
)

// The dataStore half. The noteStore and vaultRoot cases followed publication
// into cmd/cappy-corpus/objectstores_test.go, alongside the copy of this wiring
// that binary carries.

// Setting a bucket is the whole of the hosted configuration, so this is the
// switch the whole slice turns on.
func TestABucketSelectsTheBucket(t *testing.T) {
	t.Setenv(envBucket, "example-project")
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())

	data, err := dataStore()
	if err != nil {
		t.Fatalf("dataStore() error = %v, want nil", err)
	}
	if got := data.Location("runs/abc.run.json"); got != "gs://example-project/mario/runs/abc.run.json" {
		t.Errorf("Location = %q, want the bucket under the default prefix", got)
	}
}

// The default keeps cappy's keys from colliding with whatever else a shared
// bucket holds; an explicitly empty one is a choice, and is not the same as an
// unset one.
func TestAnExplicitlyEmptyPrefixIsHonoured(t *testing.T) {
	t.Setenv(envBucket, "example-project")
	t.Setenv(envPrefix, "")

	data, err := dataStore()
	if err != nil {
		t.Fatalf("dataStore() error = %v, want nil", err)
	}
	if got := data.Location("runs/abc.run.json"); got != "gs://example-project/runs/abc.run.json" {
		t.Errorf("Location = %q, want no prefix", got)
	}
}

// No bucket is the default and must stay the default: an operator who has never
// heard of any of this gets the directory they already had.
func TestNoBucketIsTheFilesystem(t *testing.T) {
	root := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", root)

	data, err := dataStore()
	if err != nil {
		t.Fatalf("dataStore() error = %v, want nil", err)
	}
	if got := data.Location("runs/abc.run.json"); !strings.HasPrefix(got, root) {
		t.Errorf("Location = %q, want a path under %q", got, root)
	}
}

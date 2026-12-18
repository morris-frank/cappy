//go:build acceptance

// This file is behind a build tag rather than an environment-variable skip, on
// purpose. `mise run check` must not contain a test that silently passes for
// want of a credential — a skip is indistinguishable from coverage at a glance,
// and this repository's whole gate discipline rests on that not being true. It
// runs only when asked for:
//
//	CAPPY_GCS_ACCEPTANCE_BUCKET=<bucket> \
//	CAPPY_GCS_TOKEN="$(gcloud auth print-access-token)" \
//	go test -tags acceptance ./internal/platform/objectstore/gcs/ -run RealBucket -v
package gcs_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/lease"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/objectstoretest"
)

// TestContractAgainstARealBucket is the run this package's doc comment has owed
// since it was written: "the tests here run against a hand-written bucket, so
// they prove this package's behaviour and not Google's."
//
// It closes that by putting the *same* contract the memory and localfs backends
// pass through a real bucket. That is the whole point — not a smoke test that
// writes one object and reads it back, but every expectation the store makes,
// including the two that matter and cannot be checked against a fixture without
// begging the question: a second Create is refused (ifGenerationMatch=0 → 412),
// and a Replace at a stale generation is refused (ifGenerationMatch=N → 412).
// Those preconditions are documented and stable, and documented-and-stable is
// exactly what a fixture agreeing with a service's bug also looks like.
//
// Each case gets its own prefix, because Contract requires an empty store per
// case and this bucket is not empty and is not ours to empty. Nothing is
// deleted: objectstore.Store has no Delete, deliberately, so the prefixes are
// cleaned up by whoever ran this — which the runbook says to do.
func TestContractAgainstARealBucket(t *testing.T) {
	bucket := os.Getenv("CAPPY_GCS_ACCEPTANCE_BUCKET")
	token := os.Getenv("CAPPY_GCS_TOKEN")
	if bucket == "" || token == "" {
		t.Fatal("set CAPPY_GCS_ACCEPTANCE_BUCKET and CAPPY_GCS_TOKEN: " +
			"this test exists to talk to a real bucket, so it fails rather than skips")
	}

	run := nonce(t)
	t.Logf("bucket %s, run prefix mario-acceptance/%s/", bucket, run)

	objectstoretest.Contract(t, func(t *testing.T) objectstore.Store {
		prefix := fmt.Sprintf("mario-acceptance/%s/%s/", run, nonce(t))
		return gcs.New(bucket,
			gcs.WithPrefix(prefix),
			gcs.WithTokenSource(gcs.StaticTokens(token)),
		)
	})
}

func nonce(t *testing.T) string {
	t.Helper()

	var b [6]byte
	if _, err := rand.Read(b[:]); err != nil {
		t.Fatalf("nonce: %v", err)
	}
	return hex.EncodeToString(b[:])
}

// TestLeaseAgainstARealBucket is the other half of what a first run owes.
//
// The lease is nothing but the store's own guarantees used in anger: Create to
// take a free key, a generation-checked Replace to release it. Its own tests run
// against the memory store, so passing them says the lease is right about a
// store that agrees with it. This says the store it will actually run against
// agrees too.
//
// It does not cover the hazard that a task killed at a job timeout releases
// nothing — that is a runtime behaviour and no store can answer it.
func TestLeaseAgainstARealBucket(t *testing.T) {
	bucket := os.Getenv("CAPPY_GCS_ACCEPTANCE_BUCKET")
	token := os.Getenv("CAPPY_GCS_TOKEN")
	if bucket == "" || token == "" {
		t.Fatal("set CAPPY_GCS_ACCEPTANCE_BUCKET and CAPPY_GCS_TOKEN")
	}

	ctx := context.Background()
	store := gcs.New(bucket,
		gcs.WithPrefix(fmt.Sprintf("mario-acceptance/%s/", nonce(t))),
		gcs.WithTokenSource(gcs.StaticTokens(token)),
	)
	key := "meetings/acceptance.lease"

	held, err := lease.Acquire(ctx, store, key, "run-one")
	if err != nil {
		t.Fatalf("Acquire on a free key: %v", err)
	}

	if _, err := lease.Acquire(ctx, store, key, "run-two"); !errors.Is(err, lease.ErrHeld) {
		t.Fatalf("Acquire while held returned %v, want ErrHeld: a second refresh must not run", err)
	}

	if err := held.Release(ctx); err != nil {
		t.Fatalf("Release: %v", err)
	}

	next, err := lease.Acquire(ctx, store, key, "run-three")
	if err != nil {
		t.Fatalf("Acquire after Release: %v — a released lease that cannot be retaken is a stuck pipeline", err)
	}
	if err := next.Release(ctx); err != nil {
		t.Errorf("Release of the retaken lease: %v", err)
	}
}

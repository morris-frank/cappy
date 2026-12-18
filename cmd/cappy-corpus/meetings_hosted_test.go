package main

import (
	"bytes"
	"os"
	"path"
	"sort"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
)

// The H4 acceptance test: the whole `cappy-corpus meetings` run with a bucket named and
// no persistent local filesystem in the path of anything it keeps.
//
// It is the same fixture tenant and the same assertions about meaning as the
// local acceptance run, which is the point — the backend is a composition
// choice, not a second pipeline.
func TestHostedMeetingsEndToEndAgainstAFixtureBucket(t *testing.T) {
	env, bucket := newHostedTenant(t)

	var stdout, stderr bytes.Buffer
	code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr)
	if code != exitOK {
		t.Fatalf("execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	result := decodeMeetingsResult(t, stdout.Bytes())

	// The same five meetings the local run produces, from the same discovery and
	// assembly path.
	if result.Meetings != 5 {
		t.Errorf("Meetings = %d, want 5; accounts = %+v", result.Meetings, result.Accounts)
	}
	// No note: capture and publication run in two places, and a note in the
	// bucket is read by nothing (noteStore).
	if len(result.Published) != 0 {
		t.Errorf("Published = %v, want none from a hosted run", result.Published)
	}

	keys := bucket.Keys()
	for _, want := range []struct{ what, prefix, suffix string }{
		{"captured bytes", "mario/intake/teams/", ".vtt"},
		{"a sidecar", "mario/intake/teams/", ".intake.json"},
		{"a canonical document", "mario/meetings/store/", ".meeting.json"},
		{"a run record", "mario/runs/", ".run.json"},
	} {
		if !anyKey(keys, want.prefix, want.suffix) {
			t.Errorf("the bucket holds no %s (%s…%s):\n%s",
				want.what, want.prefix, want.suffix, strings.Join(keys, "\n"))
		}
	}
	if _, ok := bucket.Object("mario/" + meetingsWatermarkKey); !ok {
		t.Errorf("no watermark; the bucket holds:\n%s", strings.Join(keys, "\n"))
	}
	for _, key := range keys {
		if strings.HasPrefix(key, "mario/meetings/") && strings.HasSuffix(key, ".md") {
			t.Errorf("a hosted run left a note at %s", key)
		}
	}

	// Nothing of consequence on disk. The vault directory is set and empty:
	// hosted notes are objects, and a note written into a container's filesystem
	// is a note that vanishes with it.
	if entries, err := os.ReadDir(env.vault); err == nil && len(entries) > 0 {
		t.Errorf("the hosted run wrote %d files into the vault directory", len(entries))
	}
}

// The property the whole design is arranged around, hosted: a second run of an
// unchanged tenant rewrites nothing. Generations are how a bucket answers that —
// an object rewritten with identical bytes still gets a new one.
func TestHostedSecondRunRewritesNothing(t *testing.T) {
	_, bucket := newHostedTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("first execute() = %d, want 0; stderr = %s", code, stderr.String())
	}
	before := bucket.Generations()

	stdout.Reset()
	stderr.Reset()
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("second execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing published on an unchanged run", stdout.String())
	}
	for name, generation := range bucket.Generations() {
		if moves(name) {
			continue
		}
		if was, existed := before[name]; !existed {
			t.Errorf("appeared: %s", name)
		} else if was != generation {
			t.Errorf("rewritten: %s (generation %d became %d)", name, was, generation)
		}
	}
}

// A run interrupted between an artifact and its sidecar leaves bytes nothing
// describes. The next run must not adopt them — what they hold is unknown
// without downloading them — and must not be stopped by them either.
func TestHostedInterruptedPairIsRepairedByTheNextRun(t *testing.T) {
	_, bucket := newHostedTenant(t)

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("first execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	// Unpick one finished pair back into the state an interrupted run leaves:
	// bytes present, sidecar never written.
	sidecar := firstKey(t, bucket.Keys(), "mario/intake/teams/", ".intake.json")
	orphan := strings.TrimSuffix(sidecar, ".intake.json")
	before, _ := bucket.Object(orphan)
	bucket.Remove(sidecar)

	stdout.Reset()
	stderr.Reset()
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom}, &stdout, &stderr); code != exitOK {
		t.Fatalf("second execute() = %d, want 0; stderr = %s", code, stderr.String())
	}

	// The orphan is left exactly as it was, and the repair is a complete pair
	// under the content-addressed name beside it.
	if after, ok := bucket.Object(orphan); !ok || !bytes.Equal(before, after) {
		t.Error("the repair overwrote the orphaned bytes")
	}
	if _, ok := bucket.Object(sidecar); ok {
		t.Error("the repair wrote a sidecar beside bytes nobody checked")
	}
	if !anyKey(bucket.Keys(), orphan+".", ".intake.json") {
		t.Errorf("no content-addressed repair for %s:\n%s", orphan, strings.Join(bucket.Keys(), "\n"))
	}
}

// A failed account holds meetings cappy has not seen. Advancing the watermark
// past them would mean never asking again.
//
// Exit 1 rather than 0: a named bucket is the whole of the hosted configuration
// and therefore a runtime.Job, where a partial run is reported rather than
// swallowed. The watermark is what this test is about and it behaves the same
// either way — the code is asserted so that the two facts stay stated together.
func TestHostedFailedAccountLeavesTheWatermarkAlone(t *testing.T) {
	env, bucket := newHostedTenant(t)
	env.tenant.fail["meeting-weekly-standup-series"] = 429

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitCapabilityFailure {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitCapabilityFailure, stderr.String())
	}

	if _, ok := bucket.Object("mario/" + meetingsWatermarkKey); ok {
		t.Error("the watermark advanced despite a failed account")
	}
	// And the meetings read before it survived.
	if !anyKey(bucket.Keys(), "mario/meetings/store/", ".meeting.json") {
		t.Errorf("a failed account discarded every document:\n%s", strings.Join(bucket.Keys(), "\n"))
	}
}

// The bucket is chosen in the composition root, before anything reaches out. A
// run that cannot reach its storage must not read a whole tenant first: the work
// would be thrown away, and on a metered API it is not free.
func TestHostedUnreachableBucketStopsBeforeTheTenantIsRead(t *testing.T) {
	env, bucket := newHostedTenant(t)
	bucket.Close()

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr); code == exitOK {
		t.Fatalf("execute() = %d, want a failure; stderr = %s", code, stderr.String())
	}
	if got := env.tenant.requests(); got != 0 {
		t.Errorf("the tenant saw %d requests before the storage failure was noticed", got)
	}
}

// newHostedTenant is the local fixture environment with a bucket named, which is
// the whole of the hosted configuration.
func newHostedTenant(t *testing.T) (*fixtureEnv, *gcstest.Bucket) {
	t.Helper()

	env := newFixtureTenant(t)
	bucket := gcstest.NewBucket(t, "example-project")

	t.Setenv(envBucket, "example-project")
	t.Setenv(envGCSBaseURL, bucket.URL)
	// A token somebody else obtained, which is what a run off a Google runtime
	// has. There is no metadata server here and there is none on a laptop.
	t.Setenv(envGCSToken, "fixture-access-token")

	return env, bucket
}

// moves names the three objects whose whole purpose is to change: run records,
// the watermark, and the refresh lease.
func moves(key string) bool {
	return strings.Contains(key, "/runs/") ||
		strings.HasSuffix(key, "meetings.watermark") ||
		strings.HasSuffix(key, ".lease")
}

func anyKey(keys []string, prefix, suffix string) bool {
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			return true
		}
	}
	return false
}

// firstKey is the lowest-sorting match, so a test that unpicks "one" object
// unpicks the same one every run.
func firstKey(t *testing.T, keys []string, prefix, suffix string) string {
	t.Helper()

	matched := make([]string, 0, len(keys))
	for _, key := range keys {
		if strings.HasPrefix(key, prefix) && strings.HasSuffix(key, suffix) {
			matched = append(matched, key)
		}
	}
	if len(matched) == 0 {
		t.Fatalf("no key matched %s…%s:\n%s", prefix, suffix, strings.Join(keys, "\n"))
	}
	sort.Strings(matched)
	return matched[0]
}

// The deliberate absence the plan names. cappy runs on a Google runtime by
// talking to two HTTP APIs and holding no client library for either, which is
// what keeps the hosted path a composition choice rather than a dependency.
//
// This is a test rather than a depguard rule because a lint rule can only deny
// an import that exists, and internal/boundaryfixture proves a rule fires by
// committing a violation of it. Committing one here would mean adding the very
// modules the rule forbids.
func TestNoHostedRuntimeDependencies(t *testing.T) {
	data, err := os.ReadFile(path.Join("..", "..", "go.mod"))
	if err != nil {
		t.Fatalf("read go.mod: %v", err)
	}

	for _, forbidden := range []string{
		"cloud.google.com/go/run",
		"cloud.google.com/go/scheduler",
		"cloud.google.com/go/storage",
		"github.com/googlecloudplatform/gcsfuse",
		"github.com/hashicorp/terraform",
	} {
		if strings.Contains(strings.ToLower(string(data)), forbidden) {
			t.Errorf("go.mod requires %s; the hosted path is two HTTP APIs and no client library", forbidden)
		}
	}
}

// The manual backfill (operator decision 2026-11-15): `gcloud run jobs execute
// mario-intake-sweep --args=capture,pull,teams,--app-only` writes hosted
// custody, the job's bucket, beside the delegated captures, under its own
// watermark, leaves serve's corpus index current, and changes nothing in the
// tenant.
func TestHostedAppOnlySweepLandsBesideTheDelegatedCaptures(t *testing.T) {
	env, bucket := newHostedTenant(t)
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_ID", "fixture-app-client")
	t.Setenv("CAPPY_MSGRAPH_APP_CLIENT_SECRET", "fixture-app-secret")

	var stdout, stderr bytes.Buffer
	if code := execute([]string{"capture", "pull", "teams", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("delegated execute() = %d; stderr = %s", code, stderr.String())
	}
	delegated, _ := bucket.Object("mario/" + meetingsWatermarkKey)

	t.Setenv(envGraphRefreshToken, "")
	stdout.Reset()
	stderr.Reset()
	if code := execute([]string{"capture", "pull", "teams", "--app-only", "--since", backfillFrom, "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("app-only execute() = %d; stderr = %s", code, stderr.String())
	}
	if result := decodeMeetingsResult(t, stdout.Bytes()); len(result.Accounts) != 4 {
		t.Fatalf("accounts = %+v, want two enabled members' Teams and drives", result.Accounts)
	}

	keys := bucket.Keys()
	if !anyKey(keys, "mario/intake/teams/", ".intake.json") {
		t.Errorf("the bucket holds no Teams capture:\n%s", strings.Join(keys, "\n"))
	}
	if _, ok := bucket.Object("mario/" + corpusReadsKey); ok {
		t.Errorf("the app-only sweep gathered the corpus whole; its captures are listed as they arrive:\n%s", strings.Join(keys, "\n"))
	}
	if _, ok := bucket.Object("mario/" + meetingsAppOnlyWatermarkKey); !ok {
		t.Errorf("no app-only watermark in the bucket:\n%s", strings.Join(keys, "\n"))
	}
	if after, _ := bucket.Object("mario/" + meetingsWatermarkKey); !bytes.Equal(after, delegated) {
		t.Error("the app-only sweep moved the delegated watermark")
	}
	if entries, err := os.ReadDir(env.data); err != nil || len(entries) != 0 {
		t.Errorf("the app-only sweep wrote the local data root: %v, %v", entries, err)
	}
	env.tenant.mu.Lock()
	defer env.tenant.mu.Unlock()
	if len(env.tenant.writes) != 0 {
		t.Errorf("the app-only sweep changed the tenant: %v", env.tenant.writes)
	}
}

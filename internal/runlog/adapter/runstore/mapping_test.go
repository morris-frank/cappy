package runstore_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "runlog", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	return data
}

func TestFromEnvelope_CompletedFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "completed.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}

	const wantID = "019fda81-83cf-72d1-bd4a-f55b6715f8ae"
	if run.ID != wantID {
		t.Errorf("ID = %q, want %q", run.ID, wantID)
	}
	if run.Status != domain.RunStatusCompleted {
		t.Errorf("Status = %v, want %v", run.Status, domain.RunStatusCompleted)
	}
	if run.Error != nil {
		t.Errorf("Error = %v, want nil", run.Error)
	}
	if len(run.Outputs) != 1 || run.Outputs[0].Location != "./meeting.wav" {
		t.Errorf("Outputs = %+v, want one artifact at ./meeting.wav", run.Outputs)
	}
	if run.Intake != nil {
		t.Errorf("Intake = %v, want nil for a fixture that declares no intake", run.Intake)
	}
}

func TestFromEnvelope_FailedFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "failed.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}

	if run.Status != domain.RunStatusFailed {
		t.Errorf("Status = %v, want %v", run.Status, domain.RunStatusFailed)
	}
	if run.Error == nil || run.Error.Code != "source-unreadable" {
		t.Errorf("Error = %v, want code source-unreadable", run.Error)
	}
	if len(run.Outputs) != 0 {
		t.Errorf("Outputs = %+v, want empty", run.Outputs)
	}
}

func TestFromEnvelope_WithIntakeFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "with-intake.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}

	const wantIntake = "019fda81-83cf-72d1-bd4a-f55b6715f8ae"
	if run.Intake == nil || *run.Intake != wantIntake {
		t.Errorf("Intake = %v, want %v", run.Intake, wantIntake)
	}
}

// TestFromEnvelope_RejectsPartialStatus pins D-14's deletion: "partial" was in
// the enum, mapped in both directions, and produced by nothing. A sidecar
// written by an older cappy now fails loudly at the boundary instead of
// arriving in the domain as a status nothing branches on.
func TestFromEnvelope_RejectsPartialStatus(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "completed.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	env.Status = "partial"

	if _, err := runstore.FromEnvelope(env); err == nil {
		t.Fatal("FromEnvelope() error = nil, want a rejection of a status the domain no longer has")
	}
}

// TestUnmarshal_RejectsMissingRequiredField proves the schema's required
// list is enforced at unmarshal time, not just documented — a status-less
// envelope must fail before it ever reaches the domain mapping.
func TestUnmarshal_RejectsMissingRequiredField(t *testing.T) {
	var env runenvelope.RunEnvelope
	err := json.Unmarshal(readFixture(t, "invalid-missing-status.json"), &env)
	if err == nil {
		t.Fatal("Unmarshal() error = nil, want error for envelope missing required \"status\"")
	}
}

// TestRoundTrip proves ToEnvelope andFromEnvelope are inverses: a Run built
// straight from domain constructors, without ever touching JSON, survives a
// full ToEnvelope -> marshal -> unmarshal -> FromEnvelope round trip intact.
func TestRoundTrip(t *testing.T) {
	started := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	finished := started.Add(90 * time.Second)
	intake := domain.IntakeRef("019fda81-83cf-72d1-bd4a-f55b6715f8ae")

	want, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-73fb-8488-e717b475602a",
		Tool:       "mario transcribe",
		Invocation: domain.Invocation{Summary: "mario transcribe ./meeting.wav"},
		StartedAt:  started,
		FinishedAt: finished,
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID:  "019fda81-83d0-763f-91c7-00382f5d26a7",
			Ref: artifact.Ref{Kind: "audio", Location: "./meeting.wav", ContentHash: "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", MediaType: "audio/wav"},
		}},
		Outputs: []domain.ArtifactRef{{
			ID:  "019fda81-83d0-763f-91c7-00382f5d26a8",
			Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.wav.transcript.md", ContentHash: "sha256:60303ae22b998861bce3b28f33eec1be758a213c86c93c076dbe9f558c11c752", MediaType: "text/markdown"},
		}},
		Intake: &intake,
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	raw, err := json.Marshal(runstore.ToEnvelope(want))
	if err != nil {
		t.Fatalf("Marshal() error = %v, want nil", err)
	}

	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("Unmarshal() error = %v, want nil", err)
	}

	got, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}

	if got.ID != want.ID || got.Tool != want.Tool || got.Status != want.Status {
		t.Errorf("round trip = %+v, want %+v", got, want)
	}
	if !got.StartedAt.Equal(want.StartedAt) || !got.FinishedAt.Equal(want.FinishedAt) {
		t.Errorf("round trip timestamps = (%v, %v), want (%v, %v)", got.StartedAt, got.FinishedAt, want.StartedAt, want.FinishedAt)
	}
	if got.Intake == nil || *got.Intake != *want.Intake {
		t.Errorf("round trip Intake = %v, want %v", got.Intake, want.Intake)
	}
	// Both sides of the derivation edge survive, and survive on the side they
	// started on — a mapping that swapped them would round trip perfectly by
	// every other check here.
	if len(got.Inputs) != 1 || got.Inputs[0] != want.Inputs[0] {
		t.Errorf("round trip Inputs = %+v, want %+v", got.Inputs, want.Inputs)
	}
	if len(got.Outputs) != 1 || got.Outputs[0] != want.Outputs[0] {
		t.Errorf("round trip Outputs = %+v, want %+v", got.Outputs, want.Outputs)
	}
}

// A record written before inputs existed has no "inputs" key at all. It must still
// read back as a valid run whose Inputs are empty rather than nil, so nothing
// downstream has to tell "written before inputs existed" apart from "read
// nothing". The existing fixtures predate the field, which is what makes them
// the right test for this.
func TestFromEnvelope_RecordWithoutInputsIsStillValid(t *testing.T) {
	if bytes := readFixture(t, "completed.json"); json.Valid(bytes) {
		if got := string(bytes); strings.Contains(got, "\"inputs\"") {
			t.Fatalf("fixture completed.json now declares inputs; it is meant to predate the field")
		}
	}

	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "completed.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil for a pre-inputs record", err)
	}
	if run.Inputs == nil {
		t.Error("Inputs = nil, want an empty, non-nil slice")
	}
	if len(run.Inputs) != 0 {
		t.Errorf("Inputs = %+v, want empty", run.Inputs)
	}
}

// The corresponding forward direction: a run that read nothing must not grow an
// empty "inputs" array on the way out, so records keep the shape they had.
func TestToEnvelope_OmitsInputsWhenThereAreNone(t *testing.T) {
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-73fb-8488-e717b475602a",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./meeting.wav"},
		StartedAt:  time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 8, 7, 12, 0, 1, 0, time.UTC),
		Status:     domain.RunStatusCompleted,
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	raw, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatalf("Marshal() error = %v, want nil", err)
	}
	if strings.Contains(string(raw), "\"inputs\"") {
		t.Errorf("marshalled envelope = %s, want no inputs key when the run read nothing", raw)
	}
}

// A record that *does* carry inputs reads back with the edge intact, from a
// fixture rather than from a round trip — so the on-disk shape is pinned
// independently of the mapping that writes it.
func TestFromEnvelope_WithInputsFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "with-inputs.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}
	if len(run.Inputs) != 1 || run.Inputs[0].Location != "./meeting.m4a" {
		t.Errorf("Inputs = %+v, want one artifact at ./meeting.m4a", run.Inputs)
	}
	if len(run.Outputs) != 1 || run.Outputs[0].Location != "./meeting.m4a.transcript.md" {
		t.Errorf("Outputs = %+v, want one transcript", run.Outputs)
	}
}

// The on-disk shape of an agent launch's record, pinned from a fixture the
// mapping itself wrote rather than from a round trip, so the record's layout is
// checked independently of the code that produces it. The second ref carries
// only a path, which is the detached-HEAD-and-nothing-else shape a worktree
// handed to an agent actually has.
func TestFromEnvelope_WithGitRefsFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "with-git-refs.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}
	if len(run.GitRefs) != 2 {
		t.Fatalf("GitRefs = %+v, want the two repositories the run named", run.GitRefs)
	}
	first := run.GitRefs[0]
	if first.RepoPath != "/srv/agent/projects/tasks-tg-18" || first.Branch != "tasks-tg-18" {
		t.Errorf("GitRefs[0] = %+v, want the worktree and its branch", first)
	}
	if second := run.GitRefs[1]; second.RepoPath == "" || second.Branch != "" || second.Commit != "" {
		t.Errorf("GitRefs[1] = %+v, want a path and no branch or commit", second)
	}
	// The launch's claim file is its input, which is the join the queue uses to
	// tell a claim in flight from a claim finished.
	if len(run.Inputs) != 1 || run.Inputs[0].Kind != "task" {
		t.Errorf("Inputs = %+v, want the claimed task file", run.Inputs)
	}
}

// The on-disk shape of a launch the work loop made and recorded: one worktree,
// the branch it cut, and the pull request it opened. Pinned from a fixture
// rather than a round trip for the same reason with-git-refs.json is — the
// record's layout is checked independently of the code that writes it — and it
// is the first record in the archive to carry a pull request at all, which is
// what made the schema's reserved property real.
func TestFromEnvelope_WithPullRequestFixture(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "with-pull-request.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}

	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}
	if len(run.GitRefs) != 1 {
		t.Fatalf("GitRefs = %+v, want the one worktree the launch ran in", run.GitRefs)
	}
	ref := run.GitRefs[0]
	if ref.PullRequest != "https://github.com/morris-frank/cappy/pull/242" {
		t.Errorf("PullRequest = %q, want what the launch opened", ref.PullRequest)
	}
	if ref.Branch != "feat/runlog-agent-launches" {
		t.Errorf("Branch = %q, want the branch the pull request was opened from", ref.Branch)
	}
}

// Git refs survive the round trip on the side they started on, including the
// distinction between an absent branch and an empty one: the generated type
// spells optional as a pointer, and a mapping that flattened that would write
// "branch": "" for a detached HEAD.
func TestRoundTrip_GitRefs(t *testing.T) {
	started := time.Date(2026, 8, 21, 9, 0, 0, 0, time.UTC)
	want, err := domain.NewRun(domain.RunSpec{
		ID:         "019fe200-0000-7000-8000-000000000001",
		Tool:       "mario agent",
		Invocation: domain.Invocation{Summary: "claude, task tg-18"},
		StartedAt:  started,
		FinishedAt: started.Add(time.Minute),
		Status:     domain.RunStatusCompleted,
		GitRefs: []domain.GitRef{
			{
				RepoPath:    "/projects/tasks-tg-18",
				Branch:      "tasks-tg-18",
				Commit:      "9f86d081",
				PullRequest: "https://github.com/morris-frank/cappy/pull/242",
			},
			{RepoPath: "/projects/detached", Commit: "60303ae2"},
		},
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}

	raw, err := json.Marshal(runstore.ToEnvelope(want))
	if err != nil {
		t.Fatalf("Marshal() error = %v, want nil", err)
	}
	if strings.Contains(string(raw), `"branch":""`) {
		t.Errorf("marshalled envelope = %s, want a detached HEAD's branch absent rather than empty", raw)
	}
	// The same reading for the property that arrived last: most runs propose
	// nothing, so an empty key here would be the common case written down as a
	// measurement.
	if strings.Contains(string(raw), `"pullRequest":""`) {
		t.Errorf("marshalled envelope = %s, want a run that opened nothing to say so by absence", raw)
	}

	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		t.Fatalf("Unmarshal() error = %v, want nil", err)
	}
	got, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}
	if len(got.GitRefs) != 2 || got.GitRefs[0] != want.GitRefs[0] || got.GitRefs[1] != want.GitRefs[1] {
		t.Errorf("round trip GitRefs = %+v, want %+v", got.GitRefs, want.GitRefs)
	}
}

// A run that named no repository keeps the shape records had before git refs
// existed, the same reading inputs already gets: absent and empty mean one
// thing, so only one of them is ever written.
func TestToEnvelope_OmitsGitRefsWhenThereAreNone(t *testing.T) {
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-73fb-8488-e717b475602a",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "mario ingest ./meeting.wav"},
		StartedAt:  time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC),
		FinishedAt: time.Date(2026, 8, 7, 12, 0, 1, 0, time.UTC),
		Status:     domain.RunStatusCompleted,
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v, want nil", err)
	}
	raw, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatalf("Marshal() error = %v, want nil", err)
	}
	if strings.Contains(string(raw), `"gitRefs"`) {
		t.Errorf("marshalled envelope = %s, want no gitRefs key when the run named no repository", raw)
	}
}

// An origin that was detected survives the round trip; one that was never
// detected stays absent from the JSON rather than becoming "unknown", because
// the two say different things — nothing looked, versus something looked and
// could not tell.
func TestRoundTrip_OriginKeepsBothTheValueAndTheAbsence(t *testing.T) {
	started := time.Date(2026, 9, 18, 9, 0, 0, 0, time.UTC)
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-73fb-8488-e717b475602a",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "cappy-corpus add ./huddle.txt"},
		StartedAt:  started,
		FinishedAt: started.Add(time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{
			{
				ID:     "019fda81-83d0-763f-91c7-00382f5d26a7",
				Ref:    artifact.Ref{Kind: "transcript", Location: "./huddle.txt", ContentHash: "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a08", MediaType: "text/plain"},
				Origin: domain.ArtifactOriginSlackHuddle,
			},
			{
				ID:  "019fda81-83d0-763f-91c7-00382f5d26a8",
				Ref: artifact.Ref{Kind: "transcript", Location: "./meeting.vtt", ContentHash: "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a09", MediaType: "text/vtt"},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v", err)
	}

	encoded, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	if !strings.Contains(string(encoded), `"origin":"slack-huddle"`) {
		t.Errorf("encoded = %s, want it to carry the detected origin", encoded)
	}
	if strings.Contains(string(encoded), `"origin":""`) {
		t.Errorf("encoded = %s, want an undetected origin to be an absent key", encoded)
	}

	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(encoded, &env); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	back, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if got := back.Inputs[0].Origin; got != domain.ArtifactOriginSlackHuddle {
		t.Errorf("Inputs[0].Origin = %q, want %q", got, domain.ArtifactOriginSlackHuddle)
	}
	if got := back.Inputs[1].Origin; got != "" {
		t.Errorf("Inputs[1].Origin = %q, want it to stay absent", got)
	}
}

// A huddle transcript's origin is the envelope's own enum value, and survives
// the round trip as it was detected.
func TestRoundTrip_ASlackHuddleOriginIsTheEnvelopesValue(t *testing.T) {
	started := time.Date(2026, 9, 25, 9, 0, 0, 0, time.UTC)
	run, err := domain.NewRun(domain.RunSpec{
		ID:         "019fda81-83d0-73fb-8488-e717b475602b",
		Tool:       "mario ingest",
		Invocation: domain.Invocation{Summary: "cappy-corpus add ./huddle.md"},
		StartedAt:  started,
		FinishedAt: started.Add(time.Second),
		Status:     domain.RunStatusCompleted,
		Inputs: []domain.ArtifactRef{{
			ID:     "019fda81-83d0-763f-91c7-00382f5d26a9",
			Ref:    artifact.Ref{Kind: "transcript", Location: "./huddle.md", ContentHash: "sha256:9f86d081884c7d659a2feaa0c55ad015a3bf4f1b2b0b822cd15d6c15b0f00a0a", MediaType: "text/plain"},
			Origin: domain.ArtifactOriginSlackHuddle,
		}},
	})
	if err != nil {
		t.Fatalf("NewRun() error = %v", err)
	}

	env := runstore.ToEnvelope(run)
	if got := env.Inputs[0].Origin; got == nil || *got != runenvelope.ArtifactRefOriginSlackHuddle {
		t.Errorf("envelope origin = %v, want %q", got, runenvelope.ArtifactRefOriginSlackHuddle)
	}
	back, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if got := back.Inputs[0].Origin; got != domain.ArtifactOriginSlackHuddle {
		t.Errorf("Inputs[0].Origin = %q, want %q", got, domain.ArtifactOriginSlackHuddle)
	}
}

// A record written before schemaVersion existed is a real one, copied from a
// run store: it reads as the current version, and writing it back adds the
// version and nothing else, so it equals the record this build writes.
func TestFromEnvelope_RecordWithoutSchemaVersionReadsAsTheCurrentVersion(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-unversioned.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}

	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(readFixture(t, "agent-v1.json"), &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

func TestToEnvelope_WritesTheSchemaVersion(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-v1.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v, want nil", err)
	}
	if v := runstore.ToEnvelope(run).SchemaVersion; v == nil || *v != runstore.SchemaVersion {
		t.Errorf("SchemaVersion = %v, want %d", v, runstore.SchemaVersion)
	}
}

// The generated type refuses another version on unmarshal; FromEnvelope
// refuses one built in memory, so no path reads a shape it does not know.
func TestFromEnvelope_RefusesAnotherSchemaVersion(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-v1.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	future := runstore.SchemaVersion + 1
	env.SchemaVersion = &future
	if _, err := runstore.FromEnvelope(env); err == nil {
		t.Error("FromEnvelope() error = nil, want a refusal of schemaVersion 2")
	}
}

// A pass's trigger survives the round trip as the envelope's own value.
func TestRoundTrip_Trigger(t *testing.T) {
	data := readFixture(t, "agent-with-trigger.json")
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Trigger != domain.TriggerOnTask {
		t.Fatalf("Trigger = %q, want on-task", run.Trigger)
	}
	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

// A pass recorded before the field existed — a real record — carries no
// trigger, and reads as unknown, never as manual.
func TestFromEnvelope_RecordWithoutTriggerReadsAsUnknown(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-v1.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Trigger != "" || run.Trigger.Word() != "unknown" {
		t.Errorf("Trigger = %q (%s), want none, read as unknown", run.Trigger, run.Trigger.Word())
	}
	if runstore.ToEnvelope(run).Trigger != nil {
		t.Error("ToEnvelope() wrote a trigger nothing recorded")
	}
}

// A launch's session survives the round trip as the kernel's identity. The
// fixture is a real chat launch's record, its session the transcript that
// launch wrote.
func TestRoundTrip_Session(t *testing.T) {
	data := readFixture(t, "agent-with-session.json")
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	want := agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: "2b88b8fa-700e-43b0-846d-9be4e2afefd5"}
	if run.Session != want {
		t.Fatalf("Session = %+v, want %+v", run.Session, want)
	}
	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

// A launch recorded before the field existed — a real record — names no
// session, reads as absent, and is written back without one.
func TestFromEnvelope_RecordWithoutSessionReadsAsAbsent(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-with-trigger.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Session != (agentlog.Identity{}) {
		t.Errorf("Session = %+v, want none", run.Session)
	}
	if runstore.ToEnvelope(run).Session != nil {
		t.Error("ToEnvelope() wrote a session nothing recorded")
	}
}

// A launch's facts survive the round trip as fields. The fixture is a real
// work-orchestrator pass's record, its launch block the facts its summary
// spells, and its working tree's path made no workstation's.
func TestRoundTrip_Launch(t *testing.T) {
	data := readFixture(t, "agent-with-launch.json")
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	want := domain.Launch{
		Agent: "claude", About: "work-orchestrator", Credential: "mara",
		Quota: "weekly 42%, session 40%, weekly/Fable 0%",
	}
	if run.Launch == nil || *run.Launch != want {
		t.Fatalf("Launch = %+v, want %+v", run.Launch, want)
	}
	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

// A launch recorded before the field existed — a real record, whose summary
// spells a credential and a skip — reads as no launch facts, never as facts
// parsed from its prose, and is written back without them.
func TestFromEnvelope_RecordWithoutLaunchReadsAsUnknown(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-with-session.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Launch != nil {
		t.Errorf("Launch = %+v, want none", run.Launch)
	}
	if runstore.ToEnvelope(run).Launch != nil {
		t.Error("ToEnvelope() wrote launch facts nothing recorded")
	}
}

// The member who caused a run survives the round trip. The fixture is a real
// answered question's resumed launch, its paths and credential made no
// workstation's and an anonymised member added, as the API records one.
func TestRoundTrip_Member(t *testing.T) {
	data := readFixture(t, "agent-with-member.json")
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("the schema cannot hold the record: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Member != "ada@example.com" {
		t.Fatalf("Member = %q, want ada@example.com", run.Member)
	}
	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

// A run recorded before the field existed — a real launch — reads as no
// member, never a guessed one, and is written back without the key.
func TestFromEnvelope_RecordWithoutMemberReadsAsNone(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-with-launch.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Member != "" {
		t.Errorf("Member = %q, want none", run.Member)
	}
	if runstore.ToEnvelope(run).Member != nil {
		t.Error("ToEnvelope() wrote a member nothing recorded")
	}
}

// A launch's owner — whose subscription it was billed to — survives the round
// trip beside, never as, the run's member. The fixture is a real work-loop
// lane, its path and credential made no workstation's and an anonymised owner
// added, since no lane recorded one before the field existed.
func TestRoundTrip_LaunchOwner(t *testing.T) {
	data := readFixture(t, "agent-with-owner.json")
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(data, &env); err != nil {
		t.Fatalf("the schema cannot hold the record: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Launch == nil || run.Launch.Owner != "ada@example.com" {
		t.Fatalf("Launch = %+v, want owner ada@example.com", run.Launch)
	}
	if run.Member != "" {
		t.Errorf("Member = %q, want none: a lane's owner did not cause it", run.Member)
	}
	got, err := json.Marshal(runstore.ToEnvelope(run))
	if err != nil {
		t.Fatal(err)
	}
	var gotFields, wantFields map[string]any
	if err := json.Unmarshal(got, &gotFields); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &wantFields); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(gotFields, wantFields) {
		t.Errorf("rewritten record = %v\nwant %v", gotFields, wantFields)
	}
}

// A launch recorded before the field existed — a real one — reads as no
// owner, never a guessed one, and is written back without the key.
func TestFromEnvelope_LaunchWithoutOwnerReadsAsNone(t *testing.T) {
	var env runenvelope.RunEnvelope
	if err := json.Unmarshal(readFixture(t, "agent-with-launch.json"), &env); err != nil {
		t.Fatalf("unmarshal fixture: %v", err)
	}
	run, err := runstore.FromEnvelope(env)
	if err != nil {
		t.Fatalf("FromEnvelope() error = %v", err)
	}
	if run.Launch == nil || run.Launch.Owner != "" {
		t.Fatalf("Launch = %+v, want one with no owner", run.Launch)
	}
	if runstore.ToEnvelope(run).Launch.Owner != nil {
		t.Error("ToEnvelope() wrote an owner nothing recorded")
	}
}

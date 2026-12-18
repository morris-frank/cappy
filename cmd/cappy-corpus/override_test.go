package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// seedDatedRecording puts one recording in custody under pairKey, on the date
// every recording here shares, and answers its content hash: the anchor an
// override names. The intake id is the body's, so two bodies may share a key.
func seedDatedRecording(t *testing.T, root, pairKey, body string) string {
	t.Helper()
	return seedTitledRecording(t, root, pairKey, body, "Soil intelligence weekly", time.Date(2026, 9, 20, 8, 0, 0, 0, time.UTC))
}

// seedTitledRecording is seedDatedRecording under a title and instant of its own.
func seedTitledRecording(t *testing.T, root, pairKey, body, title string, at time.Time) string {
	t.Helper()
	digest := strings.TrimPrefix(contenthash.String(body), "sha256:")[:12]
	result, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("01999999-0000-7000-8000-" + digest),
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindTeams, Locator: "artifact-" + digest},
		ArtifactKind: "recording",
		MediaType:    "video/mp4",
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Association: intakedomain.Association{
			PairKey:             pairKey,
			OccurredAt:          at,
			OccurredAtSource:    intakedomain.DateSourceProvided,
			OccurredAtPrecision: intakedomain.DatePrecisionDateTime,
			Title:               title,
		},
		Body: strings.NewReader(body),
	})
	if err != nil {
		t.Fatalf("seed recording: %v", err)
	}
	return result.Intake.Artifact.ContentHash
}

func runOverride(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	defer handDuring(t)()
	var stdout, stderr bytes.Buffer
	code := execute(args, &stdout, &stderr)
	return code, stdout.String(), stderr.String()
}

// Two recordings no source joined are two meetings until an operator links
// them, and the link shows at once: the verb rebuilds the meeting and the
// index, and the run that wrote the record names it.
func TestExecute_Override_ALinkRebuildsTheMeetingItJoins(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	first := seedDatedRecording(t, root, "19:first-01", "first recording")
	second := seedDatedRecording(t, root, "19:second-02", "second recording")
	if code, _, stderr := runOverride(t, "corpus", "rebuild"); code != exitOK {
		t.Fatalf("reindex = %d; stderr = %s", code, stderr)
	}

	code, stdout, stderr := runOverride(t, "corpus", "override", "link",
		"--anchor", first, "--anchor", second, "--reason", "one call, recorded on two laptops")
	if code != exitOK {
		t.Fatalf("override link = %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	hash := strings.TrimSpace(stdout)
	if !strings.HasPrefix(hash, "sha256:") {
		t.Fatalf("stdout = %q, want the record's hash alone", stdout)
	}
	if !strings.Contains(stderr, "recorded link override") || !strings.Contains(stderr, "rebuilt ") {
		t.Errorf("stderr = %q, want the record and the meeting it rebuilt", stderr)
	}

	current := 0
	for _, row := range projectedRows(t, root) {
		if parts, _ := row["parts"].([]any); len(parts) == 2 {
			current++
		}
	}
	if current != 1 {
		t.Errorf("index = %v, want one row holding both recordings", projectedRows(t, root))
	}
	if document := readDocuments(t, root); !strings.Contains(document, hash) {
		t.Errorf("no stored document names the override %s", hash)
	}

	run := clitest.ReadOnlyRun(t, root)
	if refs := refsOfKind(t, run.Outputs, "meeting-override"); len(refs) != 1 {
		t.Errorf("run outputs = %+v, want the override record", run.Outputs)
	}
}

// A revocation is a second record, and the read-back lists the one in force
// beside the one it revoked; the first stays on disk.
func TestExecute_Override_ARevocationIsReadBackBesideWhatItRevoked(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	first := seedDatedRecording(t, root, "19:first-01", "first recording")
	second := seedDatedRecording(t, root, "19:second-02", "second recording")

	_, link, stderr := runOverride(t, "corpus", "override", "link",
		"--anchor", first, "--anchor", second, "--reason", "one call")
	link = strings.TrimSpace(link)
	if link == "" {
		t.Fatalf("link wrote nothing; stderr = %s", stderr)
	}
	code, separate, stderr := runOverride(t, "corpus", "override", "separate",
		"--anchor", first, "--anchor", second, "--reason", "two calls after all", "--revokes", link)
	if code != exitOK {
		t.Fatalf("override separate = %d; stderr = %s", code, stderr)
	}

	records, err := filepath.Glob(filepath.Join(root, "meetings", "overrides", "*.override.json"))
	if err != nil || len(records) != 2 {
		t.Fatalf("store holds %v, want both records: nothing is edited or deleted", records)
	}

	code, listed, stderr := runOverride(t, "corpus", "overrides")
	if code != exitOK {
		t.Fatalf("overrides = %d; stderr = %s", code, stderr)
	}
	if !strings.Contains(listed, strings.TrimSpace(separate)) || !strings.Contains(listed, "revokes "+link) {
		t.Errorf("overrides = %q, want the separate in force naming the link it revoked", listed)
	}
	if strings.Contains(listed, link+"\tlink") {
		t.Errorf("overrides = %q lists the revoked link as in force", listed)
	}
}

func TestExecute_Override_AnUnknownKindIsExit2(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	code, _, stderr := runOverride(t, "corpus", "override", "merge",
		"--anchor", "sha256:"+strings.Repeat("a", 64), "--anchor", "sha256:"+strings.Repeat("b", 64), "--reason", "x")
	if code != exitInvalidInvocation {
		t.Fatalf("override merge = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr)
	}
	if records, _ := filepath.Glob(filepath.Join(root, "meetings", "overrides", "*")); len(records) != 0 {
		t.Errorf("an unknown kind was written: %v", records)
	}
}

func TestExecute_Override_AConflictingRecordIsExit5(t *testing.T) {
	hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	args := []string{"corpus", "override", "prefer", "--anchor", "sha256:" + strings.Repeat("a", 64), "--reason", "the clean cut"}
	if code, _, stderr := runOverride(t, args...); code != exitOK {
		t.Fatalf("first prefer = %d; stderr = %s", code, stderr)
	}
	if code, _, stderr := runOverride(t, args...); code != exitConflict {
		t.Fatalf("second prefer = %d, want %d; stderr = %s", code, exitConflict, stderr)
	}
}

// rebuiltDocuments is every meeting document the run that wrote the override
// record named rebuilt, concatenated: what that record made of the meetings.
func rebuiltDocuments(t *testing.T, root, record string) string {
	t.Helper()
	for _, run := range clitest.ReadRuns(t, root) {
		if _, wrote := refsOfKind(t, run.Outputs, "meeting-override")[record]; !wrote {
			continue
		}
		var all strings.Builder
		for _, location := range refsOfKind(t, run.Outputs, "meeting-document") {
			data, err := os.ReadFile(location)
			if err != nil {
				t.Fatal(err)
			}
			all.Write(data)
		}
		if all.Len() == 0 {
			t.Fatalf("the run that wrote %s rebuilt no meeting", record)
		}
		return all.String()
	}
	t.Fatalf("no run wrote %s", record)
	return ""
}

// A wrong prefer is taken back with nothing asserted in its place: the
// meeting is rebuilt without it, and the read-back names what was withdrawn.
func TestExecute_Override_AWithdrawnPreferIsDroppedOnRebuild(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	// One call recorded twice, and assembled for the first time by the prefer:
	// the withdraw's rebuild is then a document no earlier run wrote.
	first := seedDatedRecording(t, root, "19:call-01", "first recording")
	second := seedDatedRecording(t, root, "19:call-01", "second recording")
	// The lower hash is canonical by bytes, so preferring the higher one is
	// the prefer that changes the document.
	later := max(first, second)
	code, prefer, stderr := runOverride(t, "corpus", "override", "prefer", "--anchor", later, "--reason", "the clean cut")
	if code != exitOK {
		t.Fatalf("override prefer = %d; stderr = %s", code, stderr)
	}
	prefer = strings.TrimSpace(prefer)
	if !strings.Contains(rebuiltDocuments(t, root, prefer), prefer) {
		t.Fatalf("the prefer %s did not shape the document", prefer)
	}

	code, withdraw, stderr := runOverride(t, "corpus", "override", "withdraw", "--revokes", prefer, "--reason", "the cut was the wrong take")
	if code != exitOK {
		t.Fatalf("override withdraw = %d; stderr = %s", code, stderr)
	}
	withdraw = strings.TrimSpace(withdraw)
	if strings.Contains(rebuiltDocuments(t, root, withdraw), prefer) {
		t.Errorf("the rebuilt document still names the withdrawn prefer %s", prefer)
	}

	_, listed, _ := runOverride(t, "corpus", "overrides")
	if !strings.Contains(listed, withdraw+"\twithdraw") || !strings.Contains(listed, "withdraws "+prefer+" (prefer)") {
		t.Errorf("overrides = %q, want the withdraw naming the prefer it withdrew", listed)
	}
}

func TestExecute_Override_AWithdrawNamingNoHeldRecordIsExit2(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	for name, args := range map[string][]string{
		"no --revokes":     {"corpus", "override", "withdraw", "--reason", "x"},
		"an unheld record": {"corpus", "override", "withdraw", "--revokes", "sha256:" + strings.Repeat("f", 64), "--reason", "x"},
	} {
		if code, _, stderr := runOverride(t, args...); code != exitInvalidInvocation {
			t.Errorf("%s: override withdraw = %d, want %d; stderr = %s", name, code, exitInvalidInvocation, stderr)
		}
	}
	if records, _ := filepath.Glob(filepath.Join(root, "meetings", "overrides", "*")); len(records) != 0 {
		t.Errorf("a withdraw of nothing was written: %v", records)
	}
}

func TestExecute_Override_WithdrawingARevokedRecordIsExit5(t *testing.T) {
	hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	_, prefer, stderr := runOverride(t, "corpus", "override", "prefer", "--anchor", "sha256:"+strings.Repeat("a", 64), "--reason", "the clean cut")
	prefer = strings.TrimSpace(prefer)
	if prefer == "" {
		t.Fatalf("prefer wrote nothing; stderr = %s", stderr)
	}
	withdraw := []string{"corpus", "override", "withdraw", "--revokes", prefer, "--reason", "wrong take"}
	if code, _, stderr := runOverride(t, withdraw...); code != exitOK {
		t.Fatalf("first withdraw = %d; stderr = %s", code, stderr)
	}
	if code, _, stderr := runOverride(t, withdraw...); code != exitConflict {
		t.Fatalf("second withdraw = %d, want %d; stderr = %s", code, exitConflict, stderr)
	}
}

// seedDatelessRecording is a Google Recorder takeout whose name carried no
// year: in custody, and dated by nothing.
func seedDatelessRecording(t *testing.T, root string) (string, string) {
	t.Helper()
	result, err := artifactstore.New(localfs.New(root), nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     "01999999-0000-7000-8000-0000000000d1",
		RunID:        "01999999-0000-7000-8000-00000000000b",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "6 Jul at 14-05.m4a"},
		ArtifactKind: "recording",
		MediaType:    "audio/mp4",
		CapturedAt:   time.Date(2026, 9, 20, 9, 0, 0, 0, time.UTC),
		Body:         strings.NewReader("a takeout recording"),
	})
	if err != nil {
		t.Fatalf("seed recording: %v", err)
	}
	return result.Intake.Artifact.ContentHash, result.Path
}

func indexDates(t *testing.T, root string) []string {
	t.Helper()
	var out []string
	for _, row := range projectedRows(t, root) {
		date, _ := row["date"].(string)
		out = append(out, date+"/"+fmt.Sprint(row["status"]))
	}
	return out
}

// A date files the quarantined capture under the asserted day, an exclude
// takes it out of the index with its bytes still held, and a withdraw of
// either puts the quarantine back.
func TestExecute_Override_ADateOrAnExcludeAnswersAQuarantinedCapture(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	hash, body := seedDatelessRecording(t, root)
	withdraw := func(record string) {
		t.Helper()
		if code, _, stderr := runOverride(t, "corpus", "override", "withdraw", "--revokes", record, "--reason", "asserted on the wrong capture"); code != exitOK {
			t.Fatalf("withdraw = %d; stderr = %s", code, stderr)
		}
		if got := indexDates(t, root); len(got) != 1 || got[0] != "/quarantined" {
			t.Fatalf("after the withdraw index = %v, want the quarantine back", got)
		}
	}

	code, stdout, stderr := runOverride(t, "corpus", "override", "date", "--anchor", hash, "--date", "2025-07-06", "--reason", "Recorder drops the year; it was the July 2025 field day")
	if code != exitOK {
		t.Fatalf("override date = %d; stderr = %s", code, stderr)
	}
	rows := projectedRows(t, root)
	if len(rows) != 1 || rows[0]["date"] != "2025-07-06" || rows[0]["dateSource"] != "operator-asserted" {
		t.Fatalf("index = %v, want the meeting filed on its asserted day", rows)
	}
	withdraw(strings.TrimSpace(stdout))

	code, stdout, stderr = runOverride(t, "corpus", "override", "exclude", "--anchor", hash, "--reason", "a YouTube webinar, not a meeting")
	if code != exitOK {
		t.Fatalf("override exclude = %d; stderr = %s", code, stderr)
	}
	if got := indexDates(t, root); len(got) != 0 {
		t.Fatalf("index = %v, want the excluded capture gone from it", got)
	}
	if _, err := os.Stat(body); err != nil {
		t.Fatalf("the excluded capture's bytes: %v, want them held", err)
	}
	withdraw(strings.TrimSpace(stdout))
}

func TestExecute_Override_ADateWithoutADayIsExit2(t *testing.T) {
	hostedRoot(t)
	if code, _, _ := runOverride(t, "corpus", "override", "date", "--anchor", "sha256:"+strings.Repeat("ab", 32), "--reason", "no year"); code != exitInvalidInvocation {
		t.Fatalf("override date with no --date = %d, want %d", code, exitInvalidInvocation)
	}
}

// An exclusion leaves the projection serve answers, not the index alone: the
// excluded meeting goes, its bytes still held. The notes are cappy's render,
// meeting/app's Republisher, which honours the same overrides.
func TestExecute_Override_AnExcludedMeetingLeavesServe(t *testing.T) {
	root := hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	hash, _ := seedDatelessRecording(t, root)
	if code, _, stderr := runOverride(t, "corpus", "override", "date", "--anchor", hash, "--date", "2025-07-06", "--reason", "the July 2025 field day"); code != exitOK {
		t.Fatalf("override date = %d; stderr = %s", code, stderr)
	}
	if rows, err := meetingRows(context.Background(), io.Discard); err != nil || len(rows) != 1 {
		t.Fatalf("before the exclude serve's rows = %d, %v; want the dated meeting", len(rows), err)
	}

	if code, _, stderr := runOverride(t, "corpus", "override", "exclude", "--anchor", hash, "--reason", "a YouTube webinar, not a meeting"); code != exitOK {
		t.Fatalf("override exclude = %d; stderr = %s", code, stderr)
	}

	if rows, err := meetingRows(context.Background(), io.Discard); err != nil || len(rows) != 0 {
		t.Errorf("serve's rows = %d, %v; want the excluded meeting gone", len(rows), err)
	}
}

// An override naming nothing held is still recorded, its hash alone on
// stdout, and stderr says no meeting was rebuilt rather than staying silent.
func TestExecute_Override_NamingNothingHeldRebuildsNothingAndSaysSo(t *testing.T) {
	hostedRoot(t)
	t.Setenv(envVaultDir, t.TempDir())
	anchor := contenthash.String("a recording custody does not hold")

	code, stdout, stderr := runOverride(t, "corpus", "override", "prefer",
		"--anchor", anchor, "--reason", "the canonical copy, arriving later")
	if code != exitOK {
		t.Fatalf("override prefer = %d, want %d; stderr = %s", code, exitOK, stderr)
	}
	if hash := strings.TrimSpace(stdout); !strings.HasPrefix(hash, "sha256:") || strings.Contains(hash, "\n") {
		t.Errorf("stdout = %q, want the record's hash alone", stdout)
	}
	if !strings.Contains(stderr, "no capture it names is held yet") {
		t.Errorf("stderr = %q, want it to say no meeting was rebuilt", stderr)
	}
}

// On a workstation the verbs that correct the corpus correct hosted custody,
// as corpus search reads it, and write nothing under the local data root.
func TestOnAWorkstationTheCorrectingVerbsWorkOnHostedCustody(t *testing.T) {
	twinRoot, _ := driveTwinCustody(t)
	bucket, _ := hostedCustody(t)
	_ = filepath.WalkDir(twinRoot, func(p string, d os.DirEntry, _ error) error {
		if rel, _ := filepath.Rel(twinRoot, p); d != nil && !d.IsDir() && strings.HasPrefix(rel, "intake") {
			body, _ := os.ReadFile(p)
			bucket.Put("mario/"+filepath.ToSlash(rel), body)
		}
		return nil
	})
	local := os.Getenv("CAPPY_DATA_DIR")
	t.Setenv(envVaultDir, t.TempDir())
	t.Setenv(envBlocklistPepper, "pepper")

	code, hash, stderr := runOverride(t, "corpus", "override", "prefer",
		"--anchor", contenthash.String("held nowhere"), "--reason", "the canonical copy")
	if code != exitOK {
		t.Fatalf("override = %d; stderr = %s", code, stderr)
	}
	if code, listed, stderr := runOverride(t, "corpus", "overrides"); code != exitOK || !strings.Contains(listed, strings.TrimSpace(hash)) {
		t.Errorf("overrides = %d %q, want the hosted record; stderr = %s", code, listed, stderr)
	}
	if code, twins, stderr := runOverride(t, "corpus", "duplicates", "--json"); code != exitOK || !strings.Contains(twins, "onedrive") {
		t.Errorf("duplicates = %d %q, want the hosted twin; stderr = %s", code, twins, stderr)
	}
	if _, err := runPurge(t, "mtg_01JBVA2M4C\n", "--delete"); err != nil {
		t.Fatalf("purge: %v", err)
	}
	var overrides, blocks bool
	for _, key := range bucket.Keys() {
		overrides = overrides || strings.HasPrefix(key, "mario/meetings/overrides/")
		blocks = blocks || strings.HasPrefix(key, "mario/blocklist/")
	}
	if !overrides || !blocks {
		t.Errorf("bucket keys = %v, want the override and the block in hosted custody", bucket.Keys())
	}
	for _, dir := range []string{"meetings", "blocklist"} {
		if exists(filepath.Join(local, dir)) {
			t.Errorf("the local data root holds %s", dir)
		}
	}
}

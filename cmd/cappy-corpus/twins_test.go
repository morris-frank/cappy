package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// driveTwinCustody writes three sidecars copied from real custody, each beside
// stand-in bytes: the Teams recording and its drive copy of "2026-09-22 Ada x
// Ben x Cy", which share a content hash, and a drive recording no Teams
// capture shares bytes with. Only the sidecars decide; the bytes are not read.
func driveTwinCustody(t *testing.T) (root string, keys map[string]string) {
	t.Helper()
	root = hostedRoot(t)
	keys = map[string]string{}
	for name, from := range map[string]string{
		"teams":      filepath.Join("meeting", "same-bytes", "teams-recording"),
		"twin":       filepath.Join("meeting", "same-bytes", "onedrive-recording"),
		"drive-only": filepath.Join("drive-twins", "drive-only"),
	} {
		sidecar, err := os.ReadFile(filepath.Join("..", "..", "testdata", from+".intake.json"))
		if err != nil {
			t.Fatal(err)
		}
		var record struct {
			Source struct{ Kind, Locator string } `json:"source"`
		}
		if err := json.Unmarshal(sidecar, &record); err != nil {
			t.Fatal(err)
		}
		key := filepath.Join(root, "intake", record.Source.Kind, record.Source.Locator+".mp4")
		if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(key, []byte("mp4 "+name), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(key+".intake.json", sidecar, 0o644); err != nil {
			t.Fatal(err)
		}
		keys[name] = key
	}
	return root, keys
}

func readTwins(t *testing.T, stdout []byte) (removed bool, twins []map[string]any) {
	t.Helper()
	var envelope struct {
		Operation string `json:"operation"`
		Data      struct {
			Removed bool             `json:"removed"`
			Twins   []map[string]any `json:"twins"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout, &envelope); err != nil {
		t.Fatalf("unmarshal: %v; stdout = %s", err, stdout)
	}
	if envelope.Operation != "corpus-duplicates" {
		t.Errorf("operation = %q, want corpus-duplicates", envelope.Operation)
	}
	return envelope.Data.Removed, envelope.Data.Twins
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Identical bytes are reported and different bytes are not, and without the
// flag nothing in custody moves.
func TestExecute_Twins_DryRunReportsTheTwinAndDeletesNothing(t *testing.T) {
	root, keys := driveTwinCustody(t)

	var stdout, stderr bytes.Buffer
	if code := executeHosted(t, []string{"corpus", "duplicates", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}

	removed, twins := readTwins(t, stdout.Bytes())
	if removed {
		t.Error("removed = true on a dry run")
	}
	if len(twins) != 1 {
		t.Fatalf("twins = %v, want exactly the one sharing bytes with a Teams capture", twins)
	}
	if mirroredPath(t, fmt.Sprint(twins[0]["drive"])) != keys["twin"] || mirroredPath(t, fmt.Sprint(twins[0]["teams"])) != keys["teams"] {
		t.Errorf("twin = %v, want drive %s beside teams %s", twins[0], keys["twin"], keys["teams"])
	}
	if twins[0]["refetch"] != true {
		t.Errorf("refetch = %v, want true: the real Teams sidecar states no QuickXorHash", twins[0]["refetch"])
	}
	for name, key := range keys {
		if !exists(key) || !exists(key+".intake.json") {
			t.Errorf("the dry run removed the %s capture", name)
		}
	}
	if run := clitest.ReadOnlyRun(t, root); run.Tool != "mario drive-twins" {
		t.Errorf("run tool = %q, want cappy drive-twins", run.Tool)
	}
}

// The flag removes the drive twin's pair, and only it: the Teams capture and a
// drive capture of other bytes stay.
func TestExecute_Twins_RemoveTakesOnlyTheDriveTwin(t *testing.T) {
	root, keys := driveTwinCustody(t)

	var stdout, stderr bytes.Buffer
	if code := executeHosted(t, []string{"corpus", "duplicates", "--delete", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}

	if removed, twins := readTwins(t, stdout.Bytes()); !removed || len(twins) != 1 {
		t.Errorf("removed = %v, twins = %v; want the one twin removed", removed, twins)
	}
	if exists(keys["twin"]) || exists(keys["twin"]+".intake.json") {
		t.Error("the drive twin is still held")
	}
	for _, name := range []string{"teams", "drive-only"} {
		if !exists(keys[name]) || !exists(keys[name]+".intake.json") {
			t.Errorf("--delete took the %s capture", name)
		}
	}
	if run := clitest.ReadOnlyRun(t, root); !strings.Contains(run.Invocation.Summary, "--delete") {
		t.Errorf("run summary = %q, want it to say it removed", run.Invocation.Summary)
	}
}

// teamsDuplicateCustody holds the real Teams recording of "2026-09-22 Ada x
// Ben x Cy" three times under three locators: as captured, cited by the
// one meeting; once more, captured earlier, so the earliest is not the cited;
// and once with other bytes. Each sidecar is the real one with only what the
// case changes rewritten.
func teamsDuplicateCustody(t *testing.T) (keys map[string]string) {
	t.Helper()
	root := hostedRoot(t)
	real, err := os.ReadFile(filepath.Join("..", "..", "testdata", "meeting", "same-bytes", "teams-recording.intake.json"))
	if err != nil {
		t.Fatal(err)
	}
	keys = map[string]string{}
	var citedID, contentHash string
	for _, c := range []struct{ name, locator, intakeID, capturedAt, hash string }{
		{name: "cited"},
		{name: "earlier", locator: "second-locator", intakeID: "01a0cd14-8b37-74e2-9d44-4c2585842b70", capturedAt: "2026-09-23T06:00:00Z"},
		{name: "differs", locator: "third-locator", intakeID: "01a0cd14-8b37-74e2-9d44-4c2585842b71", hash: "sha256:" + strings.Repeat("d", 64)},
	} {
		var record map[string]any
		if err := json.Unmarshal(real, &record); err != nil {
			t.Fatal(err)
		}
		source, artifact := record["source"].(map[string]any), record["artifact"].(map[string]any)
		for field, value := range map[*string]string{&c.locator: source["locator"].(string), &c.intakeID: record["intakeId"].(string), &c.hash: artifact["contentHash"].(string)} {
			if *field == "" {
				*field = value
			}
		}
		source["locator"], record["intakeId"], artifact["contentHash"] = c.locator, c.intakeID, c.hash
		if c.capturedAt != "" {
			record["capturedAt"] = c.capturedAt
		}
		if c.name == "cited" {
			citedID, contentHash = c.intakeID, c.hash
		}
		sidecar, err := json.Marshal(record)
		if err != nil {
			t.Fatal(err)
		}
		key := filepath.Join(root, "intake", "teams", c.name+".mp4")
		if err := os.MkdirAll(filepath.Dir(key), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(key, []byte("mp4 "+c.name), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(key+".intake.json", sidecar, 0o644); err != nil {
			t.Fatal(err)
		}
		keys[c.name] = key
	}

	meetings := meetingdomain.Assemble([]meetingdomain.Capture{meetingCapture("aa", func(c *meetingdomain.Capture) {
		c.IntakeID, c.ContentHash, c.Kind, c.MediaType = citedID, contentHash, meetingdomain.KindRecording, "video/mp4"
	})}, nil, time.UTC)
	document, err := json.Marshal(meetingcontract.ToDocument(meetings[0]))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := docstore.New(localfs.New(root)).Put(context.Background(), document); err != nil {
		t.Fatal(err)
	}
	return keys
}

func readTeamsDuplicates(t *testing.T, stdout []byte) []map[string]any {
	t.Helper()
	var envelope struct {
		Data struct {
			TeamsDuplicates []map[string]any `json:"teamsDuplicates"`
		} `json:"data"`
	}
	if err := json.Unmarshal(stdout, &envelope); err != nil {
		t.Fatalf("unmarshal: %v; stdout = %s", err, stdout)
	}
	return envelope.Data.TeamsDuplicates
}

// Two Teams captures of identical bytes under two locators are one pair, kept
// as the meeting cites it though the other was captured first; other bytes are
// never listed, and the dry run deletes nothing.
func TestExecute_Twins_DryRunReportsTheTeamsDuplicateAndDeletesNothing(t *testing.T) {
	keys := teamsDuplicateCustody(t)

	var stdout, stderr bytes.Buffer
	if code := executeHosted(t, []string{"corpus", "duplicates", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}

	duplicates := readTeamsDuplicates(t, stdout.Bytes())
	if len(duplicates) != 1 {
		t.Fatalf("teamsDuplicates = %v, want exactly the one pair of identical bytes", duplicates)
	}
	if mirroredPath(t, fmt.Sprint(duplicates[0]["duplicate"])) != keys["earlier"] || mirroredPath(t, fmt.Sprint(duplicates[0]["kept"])) != keys["cited"] {
		t.Errorf("pair = %v, want %s removable beside the cited %s", duplicates[0], keys["earlier"], keys["cited"])
	}
	for name, key := range keys {
		if !exists(key) || !exists(key+".intake.json") {
			t.Errorf("the dry run removed the %s capture", name)
		}
	}
}

// The flag removes the duplicate's pair and keeps the cited capture and the
// one of other bytes.
func TestExecute_Twins_RemoveKeepsTheCitedTeamsCapture(t *testing.T) {
	keys := teamsDuplicateCustody(t)

	var stdout, stderr bytes.Buffer
	if code := executeHosted(t, []string{"corpus", "duplicates", "--delete", "--json"}, &stdout, &stderr); code != exitOK {
		t.Fatalf("execute() = %d; stderr = %s", code, stderr.String())
	}

	if duplicates := readTeamsDuplicates(t, stdout.Bytes()); len(duplicates) != 1 {
		t.Errorf("teamsDuplicates = %v, want the one pair removed", duplicates)
	}
	if exists(keys["earlier"]) || exists(keys["earlier"]+".intake.json") {
		t.Error("the Teams duplicate is still held")
	}
	for _, name := range []string{"cited", "differs"} {
		if !exists(keys[name]) || !exists(keys[name]+".intake.json") {
			t.Errorf("--delete took the %s capture", name)
		}
	}
}

// executeHosted is execute with t's custody handed to the bucket around it.
func executeHosted(t *testing.T, args []string, stdout, stderr io.Writer) int {
	defer handDuring(t)()
	return execute(args, stdout, stderr)
}

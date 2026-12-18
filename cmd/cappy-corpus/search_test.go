package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// searchLines is what a corpus search wrote to stdout, one field slice per
// hit: source, title, locator and the line that matched.
func searchLines(t *testing.T, stdout string) [][]string {
	t.Helper()

	var rows [][]string
	for _, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		if line == "" {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) != 4 {
			t.Fatalf("line %q has %d fields, want source, title, locator and line", line, len(fields))
		}
		rows = append(rows, fields)
	}
	return rows
}

func writeSearchConfig(t *testing.T, root, body string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(root, "config.toml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// hostedCustody is hosted custody as a workstation reaches it: the bucket
// config.toml's [fetch] names, read as the operator's own login. The data
// root beside it holds no corpus.
func hostedCustody(t *testing.T) (*gcstest.Bucket, objectstore.Store) {
	t.Helper()
	root := clitest.IsolatedStore(t)
	bucket := gcstest.NewBucket(t, "example-corpus")
	writeFetchBucket(t, root, "example-corpus")
	t.Setenv(envBucket, "")
	t.Setenv(runtime.EnvProfile, "")
	t.Setenv(envGCSBaseURL, bucket.URL)
	t.Setenv(envGCSToken, "fixture-access-token")
	return bucket, prefixedBucketStore("example-corpus", runtime.DefaultPrefix)
}

// custodyMirror stands hosted custody in for a test written against root, on
// a workstation: hand moves root's custody into the bucket, so a verb that
// read or wrote root instead would find nothing, and take writes the bucket
// back for the test's assertions. Runs and config.toml stay local, as they do.
type custodyMirror struct {
	t      *testing.T
	bucket *gcstest.Bucket
	root   string
}

func hostedCustodyOver(t *testing.T, root string) custodyMirror {
	t.Helper()
	bucket := gcstest.NewBucket(t, "example-corpus")
	writeFetchBucket(t, root, "example-corpus")
	t.Setenv(envBucket, "")
	t.Setenv(runtime.EnvProfile, "workstation")
	t.Setenv(envGCSBaseURL, bucket.URL)
	t.Setenv(envGCSToken, "fixture-access-token")
	m := custodyMirror{t: t, bucket: bucket, root: root}
	mirrors.Store(t, m)
	t.Cleanup(func() { mirrors.Delete(t) })
	return m
}

// mirrors is each test's custodyMirror, for the helpers that run a verb:
// runOverride and runPurge hand before it and take after.
var mirrors sync.Map

// hostedRoot is clitest.IsolatedStore whose custody a workstation's corpus verbs
// reach as hosted custody.
func hostedRoot(t *testing.T) string {
	t.Helper()
	root := clitest.IsolatedStore(t)
	hostedCustodyOver(t, root)
	return root
}

// mirroredPath is where t's mirror took a hosted location back to, or the
// location itself.
func mirroredPath(t *testing.T, location string) string {
	m, ok := mirrors.Load(t)
	if !ok {
		return location
	}
	key, hosted := strings.CutPrefix(location, "gs://example-corpus/"+runtime.DefaultPrefix)
	if !hosted {
		return location
	}
	return filepath.Join(m.(custodyMirror).root, filepath.FromSlash(key))
}

// handDuring hands t's custody to the bucket for one verb, if t has a mirror,
// and returns what takes it back.
func handDuring(t *testing.T) func() {
	if m, ok := mirrors.Load(t); ok {
		m.(custodyMirror).hand()
		return m.(custodyMirror).take
	}
	return func() {}
}

func (m custodyMirror) hand() {
	m.t.Helper()
	err := filepath.WalkDir(m.root, func(p string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(m.root, p)
		if rel == "config.toml" || strings.HasPrefix(rel, "runs"+string(filepath.Separator)) {
			return nil
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		m.bucket.Put(runtime.DefaultPrefix+filepath.ToSlash(rel), body)
		return os.Remove(p)
	})
	if err != nil {
		m.t.Fatal(err)
	}
}

func (m custodyMirror) take() {
	m.t.Helper()
	for _, key := range m.bucket.Keys() {
		body, _ := m.bucket.Object(key)
		local := filepath.Join(m.root, filepath.FromSlash(strings.TrimPrefix(key, runtime.DefaultPrefix)))
		if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
			m.t.Fatal(err)
		}
		if err := os.WriteFile(local, body, 0o644); err != nil {
			m.t.Fatal(err)
		}
	}
}

func runSearch(t *testing.T, want int, args ...string) (string, string) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := execute(append([]string{"corpus", "search"}, args...), &stdout, &stderr); code != want {
		t.Fatalf("execute(search %v) = %d, want %d; stderr = %s", args, code, want, stderr.String())
	}
	return stdout.String(), stderr.String()
}

func TestSearchConversationsFindsTheWordsAMessageSaid(t *testing.T) {
	_, store := hostedCustody(t)
	storeConversationIn(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen looked low on plot 4"}`)
	storeConversationIn(t, store, intakedomain.SourceKindHubSpot,
		"hubspot/threads/7/messages/2", `{"text":"invoice attached"}`)

	stdout, _ := runSearch(t, exitOK, "--scope", "conversations", "--query", "nitrogen plot")

	rows := searchLines(t, stdout)
	want := [][]string{{
		"slack", "2026-08-04 09:30 slack/channels/C0TRIALS/messages/1754300000.1",
		"slack/channels/C0TRIALS/messages/1754300000.1", "nitrogen looked low on plot 4",
	}}
	if !reflect.DeepEqual(rows, want) {
		t.Errorf("hits = %q, want %q", rows, want)
	}
}

func TestSearchMeetingsFindsTheNoteAndNamesItsHash(t *testing.T) {
	_, store := hostedCustody(t)
	hash := storeMeetingIn(t, store, meetingCapture("aa"))

	stdout, _ := runSearch(t, exitOK, "--scope", "meetings", "--query", "trial interpretation")

	rows := searchLines(t, stdout)
	if len(rows) != 1 {
		t.Fatalf("hits = %q, want the one meeting", rows)
	}
	if rows[0][0] != "teams" || rows[0][2] != hash || !strings.Contains(rows[0][3], "Soil trial interpretation") {
		t.Errorf("hit = %q, want the teams mark, the document hash and the title line", rows[0])
	}
}

func TestSearchJSONIsOneShapeInTheConsoleEnvelope(t *testing.T) {
	_, store := hostedCustody(t)
	storeConversationIn(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen"}`)

	stdout, _ := runSearch(t, exitOK, "--scope", "conversations", "--query", "nitrogen", "--json")

	envelope, data := payload(t, stdout)
	if envelope["operation"] != "document-search" || envelope["status"] != "ok" {
		t.Errorf("envelope = %v, want document-search's row, ok", envelope)
	}
	if data["scope"] != "conversations" || data["query"] != "nitrogen" {
		t.Errorf("data = %v, want the scope and query as asked", data)
	}
	hits, _ := data["hits"].([]any)
	if len(hits) != 1 {
		t.Fatalf("hits = %v, want one", data["hits"])
	}
	hit, _ := hits[0].(map[string]any)
	for _, key := range []string{"source", "title", "locator", "line"} {
		if _, ok := hit[key]; !ok {
			t.Errorf("hit %v carries no %s", hit, key)
		}
	}

	// A search that matched nothing is an empty list, not null.
	stdout, _ = runSearch(t, exitOK, "--scope", "conversations", "--query", "zzz", "--json")
	if !strings.Contains(stdout, `"hits": []`) {
		t.Errorf("stdout = %s, want an empty hits list", stdout)
	}
}

func TestPublicIsOnlyTheSourcesConfigLists(t *testing.T) {
	store := clitest.IsolatedStore(t)
	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen in slack"}`)
	storeConversation(t, store, intakedomain.SourceKindHubSpot,
		"hubspot/threads/7/messages/2", `{"text":"nitrogen in hubspot"}`)
	storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) { c.Title = "nitrogen meeting" }))
	writeSearchConfig(t, store, "[search]\npublic = [\"hubspot\"]\n")

	stdout, _ := runSearch(t, exitOK, "--scope", "public", "--query", "nitrogen")

	rows := searchLines(t, stdout)
	if len(rows) != 1 || rows[0][0] != "hubspot" {
		t.Errorf("hits = %q, want the hubspot message alone", rows)
	}
}

func TestNothingListedIsNothingPublicAndIsRefused(t *testing.T) {
	clitest.IsolatedStore(t)
	_, stderr := runSearch(t, exitInvalidInvocation, "--scope", "public", "--query", "x")
	if !strings.Contains(stderr, "[search] public") {
		t.Errorf("stderr = %q, want it to name the setting that makes a source public", stderr)
	}
}

func TestASingleOperatorSourceIsNeverPublic(t *testing.T) {
	for _, source := range []string{"teams", "onedrive", "local-file", "nosuch"} {
		t.Run(source, func(t *testing.T) {
			store := clitest.IsolatedStore(t)
			writeSearchConfig(t, store, "[search]\npublic = [\""+source+"\"]\n")
			runSearch(t, exitInvalidInvocation, "--scope", "public", "--query", "x")
		})
	}
}

func TestMeetingsAreSearchedOnlyOnTheWorkstation(t *testing.T) {
	store := clitest.IsolatedStore(t)
	storeMeeting(t, store, meetingCapture("aa"))
	t.Setenv("CAPPY_PROFILE", "job")

	stdout, stderr := runSearch(t, exitInvalidInvocation, "--scope", "meetings", "--query", "trial")
	if stdout != "" || !strings.Contains(stderr, "workstation") {
		t.Errorf("stdout = %q, stderr = %q; want nothing found and the ceiling named", stdout, stderr)
	}
}

func TestAScopeMustBeOneOfTheThree(t *testing.T) {
	clitest.IsolatedStore(t)
	for _, args := range [][]string{
		{"--scope", "graph", "--query", "x"},
		{"--scope", "everything", "--query", "x"},
		{"--scope", "conversations"},
	} {
		runSearch(t, exitInvalidInvocation, args...)
	}
}

func TestACorpusSearchWritesNothing(t *testing.T) {
	bucket, store := hostedCustody(t)
	storeConversationIn(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen"}`)
	storeMeetingIn(t, store, meetingCapture("aa"))
	root := os.Getenv("CAPPY_DATA_DIR")

	before, held := treeOf(t, root), bucket.Generations()
	runSearch(t, exitOK, "--scope", "conversations", "--query", "nitrogen")
	runSearch(t, exitOK, "--scope", "meetings", "--query", "trial")
	if after := treeOf(t, root); !reflect.DeepEqual(before, after) {
		t.Error("a search changed the data root; it must write nothing, not even a run record")
	}
	if after := bucket.Generations(); !reflect.DeepEqual(held, after) {
		t.Error("a search wrote into hosted custody; it must write nothing")
	}
}

// treeOf is every file under root with its bytes' hash, which is what "custody
// is untouched" has to mean: a store whose files are all still there and all
// still say the same thing.
func treeOf(t *testing.T, root string) map[string]string {
	t.Helper()

	tree := map[string]string{}
	err := filepath.WalkDir(root, func(path string, entry os.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		relative, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		sum := sha256.Sum256(data)
		tree[relative] = hex.EncodeToString(sum[:])
		return nil
	})
	if err != nil {
		t.Fatalf("walk store: %v", err)
	}
	return tree
}

// TestEveryScopeReportsOneResultLineOnStderr pins the summary each scope and
// --json write beside their records: the count, the query and the scope.
func TestEveryScopeReportsOneResultLineOnStderr(t *testing.T) {
	for _, tc := range []struct {
		scope string
		json  bool
		setup func(t *testing.T)
	}{
		{scopeConversations, false, func(t *testing.T) {
			_, store := hostedCustody(t)
			storeConversationIn(t, store, intakedomain.SourceKindSlack,
				"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen"}`)
		}},
		{scopeConversations, true, func(t *testing.T) {
			_, store := hostedCustody(t)
			storeConversationIn(t, store, intakedomain.SourceKindSlack,
				"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen"}`)
		}},
		{scopeMeetings, false, func(t *testing.T) {
			_, store := hostedCustody(t)
			storeMeetingIn(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) { c.Title = "nitrogen meeting" }))
		}},
		{scopePublic, false, func(t *testing.T) {
			store := clitest.IsolatedStore(t)
			storeConversation(t, store, intakedomain.SourceKindHubSpot,
				"hubspot/threads/7/messages/2", `{"text":"nitrogen in hubspot"}`)
			writeSearchConfig(t, store, "[search]\npublic = [\"hubspot\"]\n")
		}},
	} {
		t.Run(tc.scope, func(t *testing.T) {
			tc.setup(t)
			args := []string{"--scope", tc.scope, "--query", "nitrogen"}
			if tc.json {
				args = append(args, "--json")
			}
			stdout, stderr := runSearch(t, exitOK, args...)
			if want := `1 hits for "nitrogen" in ` + tc.scope; strings.Count(stderr, want) != 1 {
				t.Errorf("stderr = %q, want %q once", stderr, want)
			}
			if tc.json != strings.HasPrefix(strings.TrimSpace(stdout), "{") {
				t.Errorf("stdout = %q, want a JSON object exactly when --json is asked", stdout)
			}
		})
	}
}

// TestAnInvalidSearchSaysWhatIsWrong pins the words of the two refusals the
// options themselves earn, before any scope is read.
func TestAnInvalidSearchSaysWhatIsWrong(t *testing.T) {
	clitest.IsolatedStore(t)
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--scope", "graph", "--query", "x"}, `--scope "graph" is none of public, meetings or conversations`},
		{[]string{"--scope", "conversations", "--query", "  "}, "--query is required"},
	} {
		stdout, stderr := runSearch(t, exitInvalidInvocation, tc.args...)
		if stdout != "" || !strings.Contains(stderr, tc.want) {
			t.Errorf("search %v: stdout = %q, stderr = %q; want nothing and %q", tc.args, stdout, stderr, tc.want)
		}
	}
}

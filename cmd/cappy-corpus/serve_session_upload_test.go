package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/localsession"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// sessionPost sends s to serve's session route as reader.
func sessionPost(t *testing.T, addr, assertion string, s localsession.Sent) (int, string) {
	t.Helper()
	post, err := localsession.NewUpload(t.Context(), "http://"+addr, s)
	if err != nil {
		t.Fatal(err)
	}
	if assertion != "" {
		post.Header.Set(iap.Header, assertion)
	}
	resp, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	said := make([]byte, 512)
	n, _ := resp.Body.Read(said)
	return resp.StatusCode, strings.TrimSpace(string(said[:n]))
}

// fixtureSession is testdata's Claude Code session as a desk reads it.
func fixtureSession(t *testing.T) localsession.Sent {
	t.Helper()
	dir := filepath.Join("..", "..", "testdata", "agentsession", "claude-code")
	raw, err := os.ReadFile(filepath.Join(dir, "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	described, err := os.ReadFile(filepath.Join(dir, "sidecar.json"))
	if err != nil {
		t.Fatal(err)
	}
	var sidecar agentsessionsidecar.AgentSessionSidecar
	if err := json.Unmarshal(described, &sidecar); err != nil {
		t.Fatal(err)
	}
	sidecar.Capture.LocalFile.ContentHash, sidecar.Capture.LocalFile.Redaction = "", agentsessionsidecar.Redaction{}
	return localsession.Sent{Raw: raw, Sidecar: sidecar, Title: "nitrogen session"}
}

// An agent session is sent by its owner's desk and held redacted, read by
// that owner and a corpus-admin alone: nobody unverified is answered, the
// same bytes again are a conflict, changed bytes a new capture that
// leaves the session's latest alone held, and another
// reader is listed neither the capture nor its note.
func TestServeBehindIAPHoldsAnUploadedSessionForItsOwnerAlone(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[[roster]]\nemail = \"bob@acme.example\"\nentitlements = [\"corpus-admin\"]\n")
	hosted := os.Getenv("CAPPY_DATA_DIR")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada, bob, eve := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "bob@acme.example"), keys.assertion(t, "eve@acme.example")
	session := fixtureSession(t)

	if status, _ := sessionPost(t, addr, "", session); status != http.StatusUnauthorized {
		t.Errorf("an unverified session upload = %d, want 401", status)
	}
	if status, said := sessionPost(t, addr, ada, session); status != http.StatusCreated {
		t.Fatalf("ada's session upload = %d %q, want 201", status, said)
	}
	if status, _ := sessionPost(t, addr, ada, session); status != http.StatusConflict {
		t.Errorf("the same session again = %d, want 409", status)
	}
	session.Raw = append(session.Raw, session.Raw[:strings.IndexByte(string(session.Raw), '\n')+1]...)
	if status, said := sessionPost(t, addr, ada, session); status != http.StatusCreated {
		t.Errorf("the session grown = %d %q, want 201, a new capture", status, said)
	}
	if status, _ := sessionPost(t, addr, ada, session); status != http.StatusConflict {
		t.Errorf("the grown session again = %d, want 409", status)
	}

	described, err := localfs.New(hosted).List(t.Context(), "intake/sessions/")
	if err != nil {
		t.Fatal(err)
	}
	var notes []string
	for _, key := range described {
		if !strings.HasSuffix(key, artifactstore.AgentSessionKey("")) {
			continue
		}
		object, err := localfs.New(hosted).Get(t.Context(), key)
		if err != nil {
			t.Fatal(err)
		}
		var sidecar agentsessionsidecar.AgentSessionSidecar
		if err := json.Unmarshal(object.Data, &sidecar); err != nil {
			t.Fatal(err)
		}
		if r := sidecar.Capture.LocalFile.Redaction; r.Redactor == "" || r.Redactor == "hand" {
			t.Errorf("%s holds no redaction of serve's: %+v", key, sidecar.Capture.LocalFile.Redaction)
		}
		note, err := artifact.ProjectionKey(sidecar.Capture.LocalFile.ContentHash)
		if err != nil {
			t.Fatal(err)
		}
		notes = append(notes, note)
	}
	if len(notes) != 1 {
		t.Fatalf("hosted custody holds %d sessions, want the latest alone: %v", len(notes), described)
	}
	if held, _ := localfs.New(hosted).List(t.Context(), "extractions/"); len(held) != 1 {
		t.Errorf("hosted custody holds notes %v, want the latest capture's alone", held)
	}

	for who, assertion := range map[string]string{"ada": ada, "bob": bob, "eve": eve} {
		reads := who != "eve"
		_, body := readerGet(t, addr, "/v1/custody", assertion)
		if captures, _ := listedCustody(t, body); slices.Contains(captures, "sessions") != reads {
			t.Errorf("%s's custody = %v, want sessions listed %t", who, captures, reads)
		}
		for _, note := range notes {
			status, body := readerGet(t, addr, "/v1/object?key="+note, assertion)
			if (status == http.StatusOK) != reads {
				t.Errorf("%s reading the note %s = %d, want read %t", who, note, status, reads)
			}
			// Where it ran, which Claude Code resumes it from.
			data, _ := body["data"].(map[string]any)
			encoded, _ := data["data"].(string)
			held, _ := base64.StdEncoding.DecodeString(encoded)
			if reads && !strings.Contains(string(held), `cwd: "/Users/operator/code/acme-org/cappy"`) {
				t.Errorf("the note %s does not record where the session ran:\n%s", note, held)
			}
		}
	}
}

// A desk's first push sends thousands of sessions, which the gateway bans as
// a request each: a batch is one request answered session by session, in
// order, a conflict inside it as alone.
func TestServeHoldsABatchOfSessionsAnsweringEachInOrder(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	session := fixtureSession(t)
	grown := session
	grown.Raw = append(slices.Clone(session.Raw), session.Raw[:strings.IndexByte(string(session.Raw), '\n')+1]...)

	post, err := localsession.NewUploads(t.Context(), "http://"+addr, []localsession.Sent{session, session, grown})
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set(iap.Header, keys.assertion(t, "ada@acme.example"))
	resp, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var answered localsession.Outcomes
	if err := json.NewDecoder(resp.Body).Decode(&answered); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the batch = %d, %v; want 200 and its outcomes", resp.StatusCode, err)
	}
	var statuses []int
	for _, o := range answered.Sessions {
		statuses = append(statuses, o.Status)
	}
	if want := []int{http.StatusCreated, http.StatusConflict, http.StatusCreated}; !slices.Equal(statuses, want) {
		t.Errorf("the batch's outcomes = %v (%+v), want %v", statuses, answered.Sessions, want)
	}
}

// A batch past its budget answers its remaining sessions 503, unheld, rather
// than run past Cloud Run's timeout, which would fail the sessions it held and
// have the next push send and redact them again; the first is always held.
func TestServeAnswersABatchPastItsBudgetBusy(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url, batchBudget: time.Nanosecond})
	session := fixtureSession(t)

	post, err := localsession.NewUploads(t.Context(), "http://"+addr, []localsession.Sent{session, session})
	if err != nil {
		t.Fatal(err)
	}
	post.Header.Set(iap.Header, keys.assertion(t, "ada@acme.example"))
	resp, err := http.DefaultClient.Do(post)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var answered localsession.Outcomes
	if err := json.NewDecoder(resp.Body).Decode(&answered); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("the batch = %d, %v; want 200 and its outcomes", resp.StatusCode, err)
	}
	var statuses []int
	for _, o := range answered.Sessions {
		statuses = append(statuses, o.Status)
	}
	if want := []int{http.StatusCreated, http.StatusServiceUnavailable}; !slices.Equal(statuses, want) {
		t.Errorf("the batch's outcomes = %v, want %v", statuses, want)
	}
}

// A session sent while it runs is drawn as running, with no end; the same
// bytes sent once it ended are held already, and its page says it ended.
func TestServeDrawsASessionSentRunningUntilItEnds(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada := keys.assertion(t, "ada@acme.example")
	session := fixtureSession(t)
	session.Running = true

	if status, said := sessionPost(t, addr, ada, session); status != http.StatusCreated {
		t.Fatalf("the running session's upload = %d %q, want 201", status, said)
	}
	page := func() string {
		t.Helper()
		_, body := readerGet(t, addr, "/v1/documents", ada)
		for _, entry := range body["data"].(map[string]any)["documents"].([]any) {
			if entry := entry.(map[string]any); entry["source"] == "sessions" {
				_, _, page := pageGet(t, addr, "/show?locator="+url.QueryEscape(entry["locator"].(string)), ada)
				return page
			}
		}
		t.Fatalf("ada's listing %v holds no session", body)
		return ""
	}
	if got := page(); !strings.Contains(got, "Running when last sent") {
		t.Error("the running session's page does not say it is running")
	}
	session.Running = false
	if status, said := sessionPost(t, addr, ada, session); status != http.StatusConflict {
		t.Fatalf("the same bytes ended = %d %q, want 409", status, said)
	}
	if got := page(); strings.Contains(got, "Running when last sent") {
		t.Error("the ended session's page still says it is running")
	}
}

// A shared worker sends the agent sessions it ran, held as its account's: a
// corpus-admin reads them, the worker itself reads none back.
func TestASharedWorkerUploadsItsSessionsForACorpusAdminAlone(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n\n[serve]\nshared_readers = [\""+sharedWorker+"\"]\n\n[[roster]]\nemail = \"bob@acme.example\"\nentitlements = [\"corpus-admin\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	worker, bob := keys.accountAssertion(t, sharedWorker), keys.assertion(t, "bob@acme.example")

	if status, said := sessionPost(t, addr, worker, fixtureSession(t)); status != http.StatusCreated {
		t.Fatalf("the worker's session upload = %d %q, want 201", status, said)
	}
	for who, assertion := range map[string]string{"bob": bob, "the worker": worker} {
		_, body := readerGet(t, addr, "/v1/custody", assertion)
		if captures, _ := listedCustody(t, body); slices.Contains(captures, "sessions") != (who == "bob") {
			t.Errorf("%s's custody = %v, want sessions listed %t", who, captures, who == "bob")
		}
	}
}

package main

import (
	"errors"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs/gcstest"
)

const sharedWorker = "workbench-runtime@example-project.iam.gserviceaccount.com"

// A shared worker's service account is answered the shareable sources and
// nothing a caller's identity scopes: no meeting, and no Jamie, OneDrive,
// Teams or session capture, even where its roster names a teammate, and no
// route beyond the REST API's reads.
func TestASharedReaderReadsTheShareableSourcesAndNothingIdentityScoped(t *testing.T) {
	store := clitest.IsolatedStore(t)
	ada := func(a *intakedomain.Association) {
		a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}}
	}
	shareable := map[intakedomain.SourceKind]string{}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindFeed, intakedomain.SourceKindZotero, intakedomain.SourceKindSlack, intakedomain.SourceKindHubSpot} {
		shareable[kind] = storeConversation(t, store, kind, string(kind)+"/items/1", `{"text":"shareable `+string(kind)+`"}`, ada)
	}
	refused := map[string]string{}
	for _, kind := range []intakedomain.SourceKind{intakedomain.SourceKindJamie, intakedomain.SourceKindOneDrive, intakedomain.SourceKindTeams, intakedomain.SourceKindSessions, intakedomain.SourceKindLink} {
		refused[string(kind)] = storeConversation(t, store, kind, string(kind)+"/items/1", `{"text":"ada's `+string(kind)+`"}`, ada)
	}
	refused["meeting"] = storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) {
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}}
	}))
	writeSearchConfig(t, store, "[search]\npublic = [\"slack\"]\n\n[serve]\nshared_readers = [\"Workbench-Runtime@example-project.iam.gserviceaccount.com\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	worker := keys.accountAssertion(t, sharedWorker)

	status, body := readerGet(t, addr, "/v1/custody", worker)
	captures, documents := listedCustody(t, body)
	if status != http.StatusOK || strings.Join(captures, ",") != "feed,hubspot,slack,zotero" || len(documents) != 0 {
		t.Fatalf("the shared reader's custody = %d, captures %v, documents %v; want feed, hubspot, slack and zotero alone", status, captures, documents)
	}
	for kind, key := range shareable {
		if status, _ := readerGet(t, addr, "/v1/object?key="+url.QueryEscape(key), worker); status != http.StatusOK {
			t.Errorf("the shared reader fetching its %s capture = %d, want 200", kind, status)
		}
	}
	for what, key := range refused {
		if status, _ := readerGet(t, addr, "/v1/object?key="+url.QueryEscape(key), worker); status != http.StatusNotFound {
			t.Errorf("the shared reader fetching ada's %s = %d, want 404, exactly as an absent one", what, status)
		}
		if status, _ := readerGet(t, addr, "/v1/object?key="+url.QueryEscape(key), keys.assertion(t, "ada@acme.example")); status != http.StatusOK {
			t.Errorf("ada fetching her own %s = %d, want 200, so the refusal above is the rule's", what, status)
		}
	}
	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+refused["meeting"], worker); status != http.StatusNotFound {
		t.Errorf("the shared reader fetching ada's meeting document = %d, want 404", status)
	}

	for name, target := range map[string]string{"an unlisted account": "/v1/custody", "the page": "/"} {
		assertion := worker
		if name == "an unlisted account" {
			assertion = keys.accountAssertion(t, "someone@example-project.iam.gserviceaccount.com")
		}
		if status, _ := readerGet(t, addr, target, assertion); status != http.StatusUnauthorized {
			t.Errorf("%s at %s = %d, want 401", name, target, status)
		}
	}
	if status, _ := uploadPost(t, addr, worker, uploadRequest{Key: "intake/feed/x", Body: strings.NewReader("x")}); status != http.StatusUnauthorized {
		t.Errorf("the shared reader's upload = %d, want 401", status)
	}
}

// The allow-list opens nothing the attendee rule alone may grant.
func TestTheShareableSourcesAreNeverIdentityScopedOnes(t *testing.T) {
	for _, kind := range sharedReaderKinds {
		if slices.Contains(neverPublicKinds, kind) {
			t.Errorf("%s is shareable with a shared reader, and is identity-scoped", kind)
		}
	}
}

// A shared reader clones and fetches the team vault, and its push is refused
// before it reaches the remote.
func TestASharedReaderFetchesTheTeamVaultAndNeverPushes(t *testing.T) {
	keys, addr, bare := startVault(t, "[serve]\nshared_readers = [\""+sharedWorker+"\"]\n")
	remote := "http://" + addr + vaultPath
	seed := filepath.Join(t.TempDir(), "seed")
	ada := extraHeader(keys.assertion(t, "ada@acme.example"))
	for _, args := range [][]string{
		{"-c", ada, "clone", "--quiet", remote, seed},
		{"-C", seed, "commit", "--quiet", "--allow-empty", "-m", "first note"},
		{"-C", seed, "-c", ada, "push", "--quiet", "origin", "HEAD:main"},
	} {
		if out, err := vaultGit(t, "", args...); err != nil {
			t.Fatalf("%v: %v\n%s", args, err, out)
		}
	}

	worker := extraHeader(keys.accountAssertion(t, sharedWorker))
	checkout := filepath.Join(t.TempDir(), "worker")
	if out, err := vaultGit(t, "", "-c", worker, "clone", "--quiet", remote, checkout); err != nil {
		t.Fatalf("the shared reader's clone: %v\n%s", err, out)
	}
	if out, err := vaultGit(t, checkout, "log", "--format=%s", "origin/main"); err != nil || strings.TrimSpace(out) != "first note" {
		t.Errorf("the shared reader's origin/main = %q (%v), want ada's note", out, err)
	}
	if _, err := vaultGit(t, checkout, "commit", "--quiet", "--allow-empty", "-m", "the worker's note"); err != nil {
		t.Fatal(err)
	}
	if out, err := vaultGit(t, checkout, "-c", worker, "push", "origin", "HEAD:main"); err == nil {
		t.Errorf("the shared reader pushed to the team vault:\n%s", out)
	}
	if log, _ := vaultGit(t, bare, "log", "--format=%s", "main"); strings.TrimSpace(log) != "first note" {
		t.Errorf("upstream main = %q after the shared reader's push, want it untouched", log)
	}
}

// A person's address in shared_readers is a mistake in the config, refused
// before anything binds.
func TestSharedReadersNamesServiceAccountsAlone(t *testing.T) {
	_, err := sharedReaders(config.Serve{SharedReaders: []string{sharedWorker, "ada@acme.example"}})
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code() != exitInvalidInvocation {
		t.Errorf("a person in shared_readers = %v, want exit 2", err)
	}
}

// A shared worker installs a pinned cappy from the release mirror as its own
// service account, and the mirror answers no other path, no account serve
// does not name and nobody unverified.
func TestASharedReaderDownloadsCappyFromTheReleaseMirror(t *testing.T) {
	store := clitest.IsolatedStore(t)
	writeSearchConfig(t, store, "[search]\npublic = [\"slack\"]\n\n[serve]\nshared_readers = [\""+sharedWorker+"\"]\n")
	bucket := gcstest.NewBucket(t, "example-dist")
	bucket.Put("cappy/v3.92.0/cappy-linux-amd64", []byte("the linux binary"))
	bucket.Put("cappy/v3.92.0/cappy-darwin-arm64", []byte("a desk's binary"))
	t.Setenv(envDistBucket, "example-dist")
	t.Setenv(envGCSBaseURL, bucket.URL)
	t.Setenv(envGCSToken, "fixture-access-token")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	worker := keys.accountAssertion(t, sharedWorker)

	get := func(target, assertion string) (int, string) {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+target, nil)
		if assertion != "" {
			req.Header.Set(iap.Header, assertion)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = resp.Body.Close() }()
		body, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(body)
	}
	if status, body := get("/dist/cappy/v3.92.0/cappy-linux-amd64", worker); status != http.StatusOK || body != "the linux binary" {
		t.Fatalf("the shared reader's download = %d %q, want 200 and the binary", status, body)
	}
	if status, _ := get("/dist/cappy/v3.92.0/cappy-linux-amd64", keys.assertion(t, "ada@acme.example")); status != http.StatusOK {
		t.Errorf("a teammate's download = %d, want 200", status)
	}
	for target, want := range map[string]int{
		"/dist/cappy/v3.92.0/cappy-darwin-arm64": http.StatusNotFound,
		"/dist/cappy/v3.91.0/cappy-linux-amd64":  http.StatusNotFound,
		"/dist/cappy/main/cappy-linux-amd64":     http.StatusNotFound,
	} {
		if status, _ := get(target, worker); status != want {
			t.Errorf("the shared reader at %s = %d, want %d", target, status, want)
		}
	}
	for name, assertion := range map[string]string{
		"an unlisted account": keys.accountAssertion(t, "someone@example-project.iam.gserviceaccount.com"),
		"nobody":              "",
	} {
		if status, _ := get("/dist/cappy/v3.92.0/cappy-linux-amd64", assertion); status != http.StatusUnauthorized {
			t.Errorf("%s's download = %d, want 401", name, status)
		}
	}
}

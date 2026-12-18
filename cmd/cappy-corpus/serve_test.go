package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/feed"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
)

// startServe runs `cappy-corpus serve`'s listener until the test ends and
// answers the address it bound.
func startServe(t *testing.T) string {
	t.Helper()
	return startServeWith(t, corpusServeOptions{})
}

func startServeWith(t *testing.T, opts corpusServeOptions) string {
	t.Helper()
	t.Setenv(envPort, "0")

	ctx, cancel := context.WithCancel(t.Context())
	ready := make(chan string, 1)
	done := make(chan error, 1)
	opts.ready = ready
	go func() { done <- serveCorpus(ctx, io.Discard, opts) }()

	select {
	case addr := <-ready:
		t.Cleanup(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("a signalled serve returned %v, want a clean drain", err)
			}
		})
		return addr
	case err := <-done:
		cancel()
		t.Fatalf("serve returned before it was listening: %v", err)
	case <-time.After(10 * time.Second):
		cancel()
		t.Fatal("serve never came up")
	}
	return ""
}

// seedPublicAndPrivate stores one public slack message, one hubspot message
// the config does not name, and a meeting — single-operator — all saying
// nitrogen.
func seedPublicAndPrivate(t *testing.T) string {
	t.Helper()
	store := clitest.IsolatedStore(t)
	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen in slack"}`)
	storeConversation(t, store, intakedomain.SourceKindHubSpot,
		"hubspot/threads/7/messages/2", `{"text":"nitrogen in hubspot"}`)
	storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) { c.Title = "nitrogen meeting" }))
	writeSearchConfig(t, store, "[search]\npublic = [\"slack\"]\n")
	return store
}

func restGet(t *testing.T, addr, target string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func TestServeAnswersThePublicScopeOverRESTAndNothingElse(t *testing.T) {
	seedPublicAndPrivate(t)
	addr := startServe(t)

	status, body := restGet(t, addr, "/v1/search?query=nitrogen")
	hits, _ := body["data"].(map[string]any)["hits"].([]any)
	if status != http.StatusOK || len(hits) != 1 || hits[0].(map[string]any)["source"] != "slack" {
		t.Fatalf("status %d, body %v; want the slack message alone", status, body)
	}

	status, body = restGet(t, addr, "/v1/fetch?locator=slack/channels/C0TRIALS/messages/1754300000.1")
	doc, _ := body["data"].(map[string]any)["document"].(map[string]any)
	if status != http.StatusOK || !strings.Contains(doc["markdown"].(string), "nitrogen in slack") {
		t.Errorf("status %d, body %v; want the public message's markdown", status, body)
	}

	// A source the config does not name is not found, exactly as a locator
	// nothing holds is.
	if status, _ := restGet(t, addr, "/v1/fetch?locator=hubspot/threads/7/messages/2"); status != http.StatusNotFound {
		t.Errorf("fetching a non-public capture = %d, want 404", status)
	}
}

// Cloud Run sends h2c with prior knowledge to a port named h2c, and serve
// answers it beside HTTP/1.
func TestServeAnswersH2C(t *testing.T) {
	seedPublicAndPrivate(t)
	addr := startServe(t)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	client := &http.Client{Transport: &http.Transport{Protocols: &protocols}}
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/v1/search?query=nitrogen", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ProtoMajor != 2 {
		t.Errorf("h2c search = %d over %s, want 200 over HTTP/2", resp.StatusCode, resp.Proto)
	}
}

func TestServeBindsLoopbackUnlessTheAddressSaysOtherwise(t *testing.T) {
	if defaultCorpusHTTPAddr != "127.0.0.1" {
		t.Errorf("the default bind is %q; this listener authenticates nobody", defaultCorpusHTTPAddr)
	}
	seedPublicAndPrivate(t)
	t.Setenv(envCorpusHTTPAddr, "")

	host, _, err := net.SplitHostPort(startServe(t))
	if err != nil {
		t.Fatal(err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		t.Errorf("serve bound %q by default, want loopback", host)
	}
}

func TestServeWithNothingPublicIsRefusedBeforeItBinds(t *testing.T) {
	clitest.IsolatedStore(t)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"serve"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("serve with nothing public = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), "[search] public") {
		t.Errorf("stderr = %q, want it to name the setting", stderr.String())
	}
}

func TestServeWritesNothing(t *testing.T) {
	store := seedPublicAndPrivate(t)
	before := treeOf(t, store)
	addr := startServe(t)
	restGet(t, addr, "/v1/search?query=nitrogen")
	restGet(t, addr, "/v1/fetch?locator=slack/channels/C0TRIALS/messages/1754300000.1")
	if after := treeOf(t, store); !reflect.DeepEqual(before, after) {
		t.Error("serving changed the data root; it must write nothing, not even a run record")
	}
}

const (
	testIAPAudience = "/projects/123456789012/global/backendServices/1234567890"
	testIAPPool     = "locations/global/workforcePools/example-pool"
)

// iapKeys stands in for Google's IAP key set: one key, served as its JWKS,
// and assertions signed with it.
type iapKeys struct {
	key *ecdsa.PrivateKey
	url string
}

func newIAPKeys(t *testing.T) *iapKeys {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	point, err := key.PublicKey.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	enc := base64.RawURLEncoding.EncodeToString
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []map[string]string{
			{"kty": "EC", "crv": "P-256", "kid": "k1", "x": enc(point[1:33]), "y": enc(point[33:])},
		}})
	}))
	t.Cleanup(server.Close)
	return &iapKeys{key: key, url: server.URL}
}

func (k *iapKeys) assertion(t *testing.T, email string) string {
	t.Helper()
	return k.sign(t, map[string]any{
		"iss": "https://cloud.google.com/iap", "aud": testIAPAudience, "email": email,
		"workforce_identity": map[string]string{
			"iam_principal":       "principal://iam.googleapis.com/" + testIAPPool + "/subject/" + email,
			"workforce_pool_name": testIAPPool,
		},
		"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(9 * time.Minute).Unix(),
	})
}

// accountAssertion is IAP's assertion for a Google service account: no
// workforce claim, its own address.
func (k *iapKeys) accountAssertion(t *testing.T, email string) string {
	t.Helper()
	return k.sign(t, map[string]any{
		"iss": "https://cloud.google.com/iap", "aud": testIAPAudience, "email": email,
		"iat": time.Now().Add(-time.Minute).Unix(), "exp": time.Now().Add(9 * time.Minute).Unix(),
	})
}

func (k *iapKeys) sign(t *testing.T, claims map[string]any) string {
	t.Helper()
	enc := base64.RawURLEncoding.EncodeToString
	head, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": "k1"})
	body, _ := json.Marshal(claims)
	signed := enc(head) + "." + enc(body)
	digest := sha256.Sum256([]byte(signed))
	r, sv, err := ecdsa.Sign(rand.Reader, k.key, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	sig := make([]byte, 64)
	r.FillBytes(sig[:32])
	sv.FillBytes(sig[32:])
	return signed + "." + enc(sig)
}

func readerGet(t *testing.T, addr, target, assertion string) (int, map[string]any) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if assertion != "" {
		req.Header.Set(iap.Header, assertion)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	var body map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return resp.StatusCode, body
}

func hitTitles(body map[string]any) []string {
	data, _ := body["data"].(map[string]any)
	hits, _ := data["hits"].([]any)
	var titles []string
	for _, hit := range hits {
		titles = append(titles, hit.(map[string]any)["source"].(string)+": "+hit.(map[string]any)["title"].(string))
	}
	return titles
}

// seedTeam stores a public slack message, a hubspot message Ada sent, a
// meeting Ada attended and one only Bob did — all saying nitrogen.
func seedTeam(t *testing.T, public string) (adaMeeting, bobMeeting string) {
	t.Helper()
	store := clitest.IsolatedStore(t)
	storeConversation(t, store, intakedomain.SourceKindSlack,
		"slack/channels/C0TRIALS/messages/1754300000.1", `{"text":"nitrogen in slack"}`)
	storeConversation(t, store, intakedomain.SourceKindHubSpot,
		"hubspot/threads/7/messages/2", `{"text":"nitrogen in hubspot"}`,
		func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "sender"}}
		})
	adaMeeting = storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) {
		c.Title = "nitrogen with ada"
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Handle: "Ada@Acme.example", Role: "attendee"}}
	}))
	bobMeeting = storeMeeting(t, store, meetingCapture("bb", func(c *meetingdomain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af"
		c.OccurredAt = c.OccurredAt.Add(2 * time.Hour)
		c.Title = "nitrogen with bob"
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Role: "attendee"}, {DisplayName: "Bob", Handle: "bob@acme.example", Role: "organizer"}}
	}))
	writeSearchConfig(t, store, public)
	return adaMeeting, bobMeeting
}

func TestServeBehindIAPAnswersEachReaderWhatTheAttendeeRuleGivesThem(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	if status, _ := readerGet(t, addr, "/v1/search?query=nitrogen", ""); status != http.StatusUnauthorized {
		t.Fatalf("an unverified search = %d, want 401", status)
	}

	status, body := readerGet(t, addr, "/v1/search?query=nitrogen", keys.assertion(t, "ada@acme.example"))
	got := strings.Join(hitTitles(body), " | ")
	if status != http.StatusOK || body["data"].(map[string]any)["scope"] != "readable" {
		t.Fatalf("status %d, body %v; want 200 in the readable scope", status, body)
	}
	for _, want := range []string{"slack", "hubspot", "nitrogen with ada"} {
		if !strings.Contains(got, want) {
			t.Errorf("ada's hits %q lack %s", got, want)
		}
	}
	if strings.Contains(got, "bob") {
		t.Errorf("ada's hits %q include bob's meeting; a display name granted a read", got)
	}

	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+adaMeeting, keys.assertion(t, "ada@acme.example")); status != http.StatusOK {
		t.Errorf("ada fetching her meeting = %d, want 200", status)
	}
	if status, _ := readerGet(t, addr, "/v1/fetch?locator="+bobMeeting, keys.assertion(t, "ada@acme.example")); status != http.StatusNotFound {
		t.Errorf("ada fetching bob's meeting = %d, want 404, exactly as an absent one", status)
	}

	// The listing is the same corpus, whole and without its markdown.
	status, body = readerGet(t, addr, "/v1/documents", keys.assertion(t, "ada@acme.example"))
	data, _ := body["data"].(map[string]any)
	listed, _ := data["documents"].([]any)
	var titles []string
	for _, entry := range listed {
		entry := entry.(map[string]any)
		if _, carries := entry["markdown"]; carries {
			t.Errorf("a listed document %v carries its markdown; fetch is for that", entry)
		}
		titles = append(titles, entry["title"].(string))
	}
	joined := strings.Join(titles, " | ")
	if status != http.StatusOK || len(titles) != 3 || !strings.Contains(joined, "nitrogen with ada") || strings.Contains(joined, "bob") {
		t.Errorf("ada's listing = %d %v, want her meeting and the two messages, never bob's meeting", status, titles)
	}

	// Somebody on no roster reads the public sources and nothing else.
	_, body = readerGet(t, addr, "/v1/search?query=nitrogen", keys.assertion(t, "eve@acme.example"))
	if got := hitTitles(body); len(got) != 1 || !strings.HasPrefix(got[0], "slack") {
		t.Errorf("eve's hits = %v, want the public slack message alone", got)
	}
}

func TestServeBehindIAPNeedsNothingPublic(t *testing.T) {
	seedTeam(t, "")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	_, body := readerGet(t, addr, "/v1/search?query=nitrogen", keys.assertion(t, "bob@acme.example"))
	if got := hitTitles(body); len(got) != 1 || !strings.Contains(got[0], "nitrogen with bob") {
		t.Errorf("bob's hits = %v, want his meeting alone", got)
	}
}

func TestServeRefusesABindBeyondLoopbackWithoutIAP(t *testing.T) {
	seedPublicAndPrivate(t)
	t.Setenv(envCorpusHTTPAddr, "0.0.0.0")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"serve"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("serve on 0.0.0.0 without IAP = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), envIAPWorkforcePool) {
		t.Errorf("stderr = %q, want it to name %s", stderr.String(), envIAPWorkforcePool)
	}
}

func TestServeRefusesAnAudienceWithoutAWorkforcePool(t *testing.T) {
	seedPublicAndPrivate(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"serve"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("serve with an audience and no pool = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), envIAPWorkforcePool) {
		t.Errorf("stderr = %q, want it to name %s", stderr.String(), envIAPWorkforcePool)
	}
}

func TestServeRefusesAnEntraTenantInThePublicScope(t *testing.T) {
	seedPublicAndPrivate(t)
	t.Setenv(envEntraTenant, "t")
	t.Setenv(envEntraAudience, "a")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"serve"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("serve with Entra and no pool = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
	if !strings.Contains(stderr.String(), envIAPWorkforcePool) {
		t.Errorf("stderr = %q, want it to name %s", stderr.String(), envIAPWorkforcePool)
	}
}

// The gateway's audience exists only once its backend names this service, so
// the service comes up first with none stated: listening, refusing everybody.
func TestServeBehindIAPWithNoAudienceYetRefusesEverybody(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	if status, _ := readerGet(t, addr, "/v1/search?query=nitrogen", keys.assertion(t, "ada@acme.example")); status != http.StatusUnauthorized {
		t.Errorf("a signed search with no audience stated = %d, want 401", status)
	}
}

func listedCustody(t *testing.T, body map[string]any) (captures, documents []string) {
	t.Helper()
	data, _ := body["data"].(map[string]any)
	for _, capture := range data["captures"].([]any) {
		captures = append(captures, capture.(map[string]any)["source"].(string))
	}
	for _, document := range data["documents"].([]any) {
		documents = append(documents, document.(map[string]any)["hash"].(string))
	}
	slices.Sort(captures)
	return captures, documents
}

// The custody routes are the corpus's rule over bytes: a reader is listed
// and handed only what the attendee rule and [search] public give them, a key
// outside that is 404 exactly as an absent one, and nobody unverified is
// answered at all.
func TestServeBehindIAPHandsEachReaderOnlyTheirCustody(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	for _, target := range []string{"/v1/custody", "/v1/object?key=" + adaMeeting} {
		if status, _ := readerGet(t, addr, target, ""); status != http.StatusUnauthorized {
			t.Errorf("an unverified %s = %d, want 401", target, status)
		}
	}

	ada := keys.assertion(t, "ada@acme.example")
	status, body := readerGet(t, addr, "/v1/custody", ada)
	captures, documents := listedCustody(t, body)
	if status != http.StatusOK || strings.Join(captures, ",") != "hubspot,slack" ||
		len(documents) != 1 || documents[0] != adaMeeting {
		t.Fatalf("ada's custody = %d, captures %v, documents %v; want hubspot and slack, and her meeting alone", status, captures, documents)
	}

	if status, body := readerGet(t, addr, "/v1/object?key="+adaMeeting, ada); status != http.StatusOK || body["data"].(map[string]any)["data"] == "" {
		t.Errorf("ada's meeting document = %d %v, want its bytes", status, body)
	}
	hubspot := "intake/hubspot/"
	for _, entry := range body["data"].(map[string]any)["captures"].([]any) {
		if key := entry.(map[string]any)["key"].(string); strings.HasPrefix(key, hubspot) {
			hubspot = key
		}
	}
	for _, key := range []string{hubspot, hubspot + ".intake.json"} {
		if status, _ := readerGet(t, addr, "/v1/object?key="+key, ada); status != http.StatusOK {
			t.Errorf("ada fetching %s = %d, want 200", key, status)
		}
		if status, _ := readerGet(t, addr, "/v1/object?key="+key, keys.assertion(t, "eve@acme.example")); status != http.StatusNotFound {
			t.Errorf("eve fetching %s = %d, want 404", key, status)
		}
	}
	for _, key := range []string{bobMeeting, "config.toml", "intake/../config.toml"} {
		if status, _ := readerGet(t, addr, "/v1/object?key="+key, ada); status != http.StatusNotFound {
			t.Errorf("ada fetching %s = %d, want 404, exactly as an absent one", key, status)
		}
	}

	_, body = readerGet(t, addr, "/v1/custody", keys.assertion(t, "eve@acme.example"))
	if captures, documents := listedCustody(t, body); strings.Join(captures, ",") != "slack" || len(documents) != 0 {
		t.Errorf("eve's custody = %v and %v, want the public slack message alone", captures, documents)
	}
}

// storeSession holds one agent-session capture of kind under store, its
// agent-session sidecar the fixture at fixture, and returns its key.
func storeSession(t *testing.T, store string, kind intakedomain.SourceKind, fixture string) string {
	t.Helper()
	return storeSessionAs(t, localfs.New(store), kind, fixture, "b1")
}

// storeSessionAs is storeSession into objects, under an intake id ending in
// id, fixture a directory where absolute.
func storeSessionAs(t *testing.T, objects objectstore.Store, kind intakedomain.SourceKind, fixture, id string, with ...func(*intakedomain.Association)) string {
	t.Helper()
	var association intakedomain.Association
	for _, f := range with {
		f(&association)
	}
	dir := fixture
	if !filepath.IsAbs(dir) {
		dir = filepath.Join("..", "..", "testdata", "agentsession", fixture)
	}
	described, err := os.ReadFile(filepath.Join(dir, "sidecar.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := []byte(`{"prompt":"nitrogen"}` + "\n")
	result, err := artifactstore.New(objects, nil).Put(context.Background(), artifactstore.Request{
		IntakeID:     intakedomain.IntakeID("019fda81-83cf-72d1-bd4a-f55b6715f8" + id),
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: kind, Locator: filepath.Base(dir)},
		ArtifactKind: "claude-code",
		MediaType:    sessionMediaType,
		CapturedAt:   time.Date(2026, 9, 16, 11, 0, 0, 0, time.UTC),
		OnChanged:    artifactstore.OnChangedCapture,
		Body:         bytes.NewReader(body),
		AgentSession: described,
		Association:  association,
	})
	if err != nil {
		t.Fatal(err)
	}
	return result.Key
}

func pageGet(t *testing.T, addr, target, assertion string) (int, http.Header, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+target, nil)
	if err != nil {
		t.Fatal(err)
	}
	if assertion != "" {
		req.Header.Set(iap.Header, assertion)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

// The page is the corpus's rule drawn for a browser: nobody unverified is
// answered, another reader sees and downloads only the public sources, and
// each owner their own meeting — never one through [search] public, and never
// anything by a locator or key outside the rule.
func TestServeBehindIAPPageShowsEachReaderOnlyWhatMayReadGrants(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	for _, target := range []string{"/", "/?query=nitrogen", "/show?locator=" + adaMeeting, "/download?locator=" + adaMeeting} {
		if status, _, _ := pageGet(t, addr, target, ""); status != http.StatusUnauthorized {
			t.Errorf("an unverified %s = %d, want 401", target, status)
		}
	}

	readers := []struct {
		who     string
		meeting bool
	}{
		{who: "eve@acme.example"},
		{who: "ada@acme.example", meeting: true},
		{who: "Operator@Example.com"},
	}
	for _, reader := range readers {
		assertion := keys.assertion(t, reader.who)
		status, header, page := pageGet(t, addr, "/", assertion)
		_, _, inbox := pageGet(t, addr, "/inbox", assertion)
		if status != http.StatusOK || !strings.HasPrefix(header.Get("Content-Type"), "text/html") || !strings.Contains(inbox, "C0TRIALS") {
			t.Fatalf("%s's page = %d %s, want HTML listing the public slack message", reader.who, status, header.Get("Content-Type"))
		}
		if got := strings.Contains(page, "nitrogen with ada"); got != reader.meeting {
			t.Errorf("%s's page lists ada's meeting = %t, want %t", reader.who, got, reader.meeting)
		}
		if strings.Contains(page, "nitrogen with bob") || strings.Contains(page, `href="hubspot"`) != (reader.who == "ada@acme.example") {
			t.Errorf("%s's page lists bob's meeting or a hubspot thread the roster does not grant", reader.who)
		}
		if _, _, hits := pageGet(t, addr, "/?query=nitrogen&mode=exact", assertion); strings.Contains(hits, "nitrogen with bob") || strings.Contains(hits, "nitrogen with ada") != reader.meeting {
			t.Errorf("%s's search drew a meeting MayRead does not grant", reader.who)
		}

		wantMeeting := map[bool]int{true: http.StatusOK, false: http.StatusNotFound}
		for target, want := range map[string]int{
			"/show?locator=" + adaMeeting:     wantMeeting[reader.meeting],
			"/download?locator=" + adaMeeting: wantMeeting[reader.meeting],
			"/show?locator=" + bobMeeting:     http.StatusNotFound,
			"/download?locator=" + bobMeeting: http.StatusNotFound,
			"/download?key=config.toml":       http.StatusNotFound,
			"/media?key=config.toml":          http.StatusNotFound,
		} {
			status, header, body := pageGet(t, addr, target, assertion)
			if status != want {
				t.Errorf("%s GET %s = %d, want %d", reader.who, target, status, want)
			}
			if status == http.StatusOK && strings.HasPrefix(target, "/download") &&
				(!strings.HasPrefix(header.Get("Content-Disposition"), "attachment") || body == "") {
				t.Errorf("%s GET %s answered no attachment: %v", reader.who, target, header)
			}
		}
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+"/", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set(iap.Header, keys.assertion(t, "ada@acme.example"))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST / = %d, want 405: the page writes nothing", resp.StatusCode)
	}
}

// uploadPost is one POST to serve's upload route, as reader where an
// assertion is given, answering the status and the words.
func uploadPost(t *testing.T, addr, assertion string, req uploadRequest) (int, string) {
	t.Helper()
	post, err := newUpload(t.Context(), "http://"+addr, req)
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
	said, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, strings.TrimSpace(string(said))
}

// heldObject is an object to upload as a workstation holds it, which can
// be sent more than once.
type heldObject struct {
	key           string
	data, sidecar []byte
}

func (h heldObject) upload() uploadRequest {
	return uploadRequest{Key: h.key, Sidecar: h.sidecar, Body: bytes.NewReader(h.data)}
}

// heldUpload is a capture's key, bytes and sidecar as a workstation holds
// them, read from the scratch custody it was stored in.
func heldUpload(t *testing.T, scratch, key string) heldObject {
	t.Helper()
	objects := localfs.New(scratch)
	data, err := objects.Get(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	sidecar, err := objects.Get(t.Context(), artifactstore.SidecarKey(key))
	if err != nil {
		t.Fatal(err)
	}
	return heldObject{key: key, data: data.Data, sidecar: sidecar.Data}
}

// The upload route is create-only and the uploader's own: nobody unverified
// is answered, an agent session is refused whatever it is, a meeting or
// capture whose roster does not carry the uploader is refused, and a key
// hosted custody already holds is a conflict that overwrites nothing.
func TestServeBehindIAPUploadIsCreateOnlyAndOnlyTheUploadersOwn(t *testing.T) {
	adaMeeting, _ := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	hosted := os.Getenv("CAPPY_DATA_DIR")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada, eve := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "eve@acme.example")

	// What a workstation holds and hosted custody does not.
	scratch := t.TempDir()
	adaOnly := func(c *meetingdomain.Capture) {
		c.IntakeID, c.Title = "019fda81-83cf-72d1-bd4a-f55b6715f8cc", "nitrogen held here"
		c.Participants = []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "attendee"}}
	}
	meeting := storeMeeting(t, scratch, meetingCapture("cc", adaOnly))
	document, err := docstore.NewReader(localfs.New(scratch)).Read(t.Context(), meeting)
	if err != nil {
		t.Fatal(err)
	}
	message := heldUpload(t, scratch, storeConversation(t, scratch, intakedomain.SourceKindHubSpot,
		"hubspot/threads/9/messages/4", `{"text":"held here"}`, func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "sender"}}
		}))
	session := heldUpload(t, scratch, storeSessionAs(t, localfs.New(scratch), intakedomain.SourceKindSessions, "claude-code", "b3"))

	if status, _ := uploadPost(t, addr, "", heldObject{key: meeting, data: document}.upload()); status != http.StatusUnauthorized {
		t.Errorf("an unverified upload = %d, want 401", status)
	}
	if status, said := uploadPost(t, addr, ada, session.upload()); status != http.StatusForbidden || !strings.Contains(said, "agent session") {
		t.Errorf("an agent session's upload = %d %q, want 403 naming the session", status, said)
	}
	if status, _ := uploadPost(t, addr, eve, heldObject{key: meeting, data: document}.upload()); status != http.StatusForbidden {
		t.Errorf("eve uploading ada's meeting = %d, want 403", status)
	}
	if status, _ := uploadPost(t, addr, eve, message.upload()); status != http.StatusForbidden {
		t.Errorf("eve uploading ada's message = %d, want 403", status)
	}
	if held, _ := localfs.New(hosted).List(t.Context(), artifactstore.SidecarKey(session.key)); len(held) != 0 {
		t.Errorf("a refused upload left %v in hosted custody", held)
	}

	for _, held := range []heldObject{{key: meeting, data: document}, message} {
		if status, said := uploadPost(t, addr, ada, held.upload()); status != http.StatusCreated {
			t.Fatalf("ada uploading %s = %d %q, want 201", held.key, status, said)
		}
		if status, said := uploadPost(t, addr, ada, held.upload()); status != http.StatusConflict || !strings.Contains(said, "nothing was overwritten") {
			t.Errorf("ada uploading %s again = %d %q, want 409 in words", held.key, status, said)
		}
	}
	if status, body := readerGet(t, addr, "/v1/object?key="+message.key, ada); status != http.StatusOK || body["data"].(map[string]any)["data"] == "" {
		t.Errorf("the uploaded message read back = %d, want its bytes", status)
	}

	// An existing document's key with other bytes is refused before anything
	// is written: a document is its hash.
	if status, _ := uploadPost(t, addr, ada, heldObject{key: adaMeeting, data: document}.upload()); status != http.StatusBadRequest {
		t.Errorf("other bytes under %s = %d, want 400", adaMeeting, status)
	}
	held, err := docstore.NewReader(localfs.New(hosted)).Read(t.Context(), adaMeeting)
	if err != nil || contenthash.String(string(held)) != adaMeeting {
		t.Errorf("ada's hosted meeting after the refusal = %v, want it untouched", err)
	}
}

// A capture's bytes stream into hosted custody uncapped, read from the
// workstation's file as they are sent, and are hashed on the way: bytes
// other than the sidecar says are refused once they have all arrived, and
// leave the key as they found it.
func TestServeBehindIAPUploadStreamsARecordingPastTheOldCap(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	hosted := os.Getenv("CAPPY_DATA_DIR")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada := keys.assertion(t, "ada@acme.example")

	scratch := t.TempDir()
	long := strings.Repeat("r", 64<<20+1<<20)
	key := storeConversation(t, scratch, intakedomain.SourceKindHubSpot, "hubspot/threads/9/messages/5", long,
		func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "sender"}}
		})
	local := localfs.New(scratch)
	sidecar, err := local.Get(t.Context(), artifactstore.SidecarKey(key))
	if err != nil {
		t.Fatal(err)
	}

	tampered := uploadRequest{Key: key, Sidecar: sidecar.Data, Body: strings.NewReader(strings.Repeat("t", len(long)))}
	if status, said := uploadPost(t, addr, ada, tampered); status != http.StatusBadRequest || !strings.Contains(said, "do not hash") {
		t.Errorf("other bytes under %s = %d %q, want 400 naming the hash", key, status, said)
	}
	if held, _ := localfs.New(hosted).List(t.Context(), key); len(held) != 0 {
		t.Fatalf("a refused upload left %v in hosted custody", held)
	}

	body, err := local.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	if status, said := uploadPost(t, addr, ada, uploadRequest{Key: key, Sidecar: sidecar.Data, Body: body}); status != http.StatusCreated {
		t.Fatalf("ada uploading %d bytes = %d %q, want 201", len(long), status, said)
	}
	held, err := localfs.New(hosted).Get(t.Context(), key)
	if err != nil || len(held.Data) != len(long) {
		t.Errorf("hosted custody holds %d bytes, %v; want %d", len(held.Data), err, len(long))
	}
}

// cloudRunBodyLimit is what Cloud Run accepts of one request's body over
// HTTP/1, which the deployed mario-corpus serves (#774).
const cloudRunBodyLimit = 32 << 20

// cloudRunFront is serve at addr as the workstation reaches it: behind a
// front that refuses a body over cloudRunBodyLimit, as Cloud Run does, and
// verifies the bearer token as IAP does, by handing it on as the assertion.
func cloudRunFront(t *testing.T, addr string) string {
	t.Helper()
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, cloudRunBodyLimit))
		if err != nil {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		sent, err := http.NewRequestWithContext(r.Context(), r.Method, "http://"+addr+r.URL.RequestURI(), bytes.NewReader(body))
		if err != nil {
			t.Error(err)
			return
		}
		sent.Header = r.Header.Clone()
		sent.Header.Set(iap.Header, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		resp, err := http.DefaultClient.Do(sent)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer func() { _ = resp.Body.Close() }()
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	}))
	t.Cleanup(front.Close)
	return front.URL
}

// A recording past both uploadHeldLimit and Cloud Run's body limit reaches
// hosted custody in parts, each under the limit, under the same refusals:
// bytes other than the sidecar says write nothing and leave no part behind,
// and a key already held is a conflict.
func TestServeBehindIAPUploadsARecordingPastCloudRunsBodyLimitInParts(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	hosted := os.Getenv("CAPPY_DATA_DIR")
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	front := cloudRunFront(t, addr)
	// A part's answer waits on 16 MiB crossing two proxies under -race, which a
	// loaded CI runner has taken past httpx's 60s header timeout.
	slow := hostedcustody.WithHTTPClient(httpx.New(httpx.WithResponseHeaderTimeout(5 * time.Minute)))
	custody := corpusCustody{base: front, hosted: hostedcustody.New(front, keys.assertion(t, "ada@acme.example"), slow)}

	scratch := t.TempDir()
	long := strings.Repeat("r", uploadHeldLimit+cloudRunBodyLimit+1)
	key := storeConversation(t, scratch, intakedomain.SourceKindHubSpot, "hubspot/threads/9/messages/6", long,
		func(a *intakedomain.Association) {
			a.Participants = []intakedomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example", Role: "sender"}}
		})
	local := localfs.New(scratch)
	sidecar, err := local.Get(t.Context(), artifactstore.SidecarKey(key))
	if err != nil {
		t.Fatal(err)
	}

	tampered := uploadRequest{Key: key, Sidecar: sidecar.Data, Body: strings.NewReader(strings.Repeat("t", len(long)))}
	if err := custody.upload(t.Context(), tampered); err == nil || !strings.Contains(err.Error(), "do not hash") {
		t.Errorf("other bytes under %s = %v, want a refusal naming the hash", key, err)
	}
	for _, prefix := range []string{key, uploadStagingPrefix} {
		if held, _ := localfs.New(hosted).List(t.Context(), prefix); len(held) != 0 {
			t.Fatalf("a refused upload left %v in hosted custody", held)
		}
	}

	body, err := local.Open(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	if err := custody.upload(t.Context(), uploadRequest{Key: key, Sidecar: sidecar.Data, Body: body}); err != nil {
		t.Fatalf("ada uploading %d bytes: %v", len(long), err)
	}
	held, err := localfs.New(hosted).Get(t.Context(), key)
	if err != nil || string(held.Data) != long {
		t.Errorf("hosted custody holds %d bytes, %v; want the %d sent", len(held.Data), err, len(long))
	}
	if staged, _ := localfs.New(hosted).List(t.Context(), uploadStagingPrefix); len(staged) != 0 {
		t.Errorf("a completed upload left its parts: %v", staged)
	}

	again := uploadRequest{Key: key, Sidecar: sidecar.Data, Body: strings.NewReader(long)}
	if err := custody.upload(t.Context(), again); !errors.Is(err, hostedcustody.ErrHeld) {
		t.Errorf("ada uploading %s again = %v, want ErrHeld", key, err)
	}
}

// seedLibrary stores a feed entry whose summary only its bytes hold and a
// link page on no roster, both saying breeders, under public.
func seedLibrary(t *testing.T, public string) string {
	t.Helper()
	store := clitest.IsolatedStore(t)
	entry, err := feed.Entry{GUID: "g1", Title: "Seed news", Summary: "<p>Breeders &amp; <b>rules</b>.</p>"}.Bytes()
	if err != nil {
		t.Fatal(err)
	}
	for i, doc := range []struct {
		kind              intakedomain.SourceKind
		locator, artifact string
		mediaType, title  string
		body              []byte
	}{
		{intakedomain.SourceKindFeed, "feeds/seed/g1", feed.KindEntry, feed.MediaTypeEntry, "Seed news", entry},
		{intakedomain.SourceKindLink, "https://acme.test/breeders-plan", "page", "text/markdown", "Breeders' plan", []byte("# Breeders' plan\n")},
	} {
		if _, err := artifactstore.New(localfs.New(store), nil).Put(context.Background(), artifactstore.Request{
			IntakeID:     intakedomain.IntakeID(fmt.Sprintf("019fda81-83cf-72d1-bd4a-f55b6715f8b%d", i)),
			RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
			Source:       intakedomain.Source{Kind: doc.kind, Locator: doc.locator},
			ArtifactKind: doc.artifact,
			MediaType:    doc.mediaType,
			CapturedAt:   time.Date(2026, 8, 4, 10, 0, 0, 0, time.UTC),
			Association:  intakedomain.Association{Title: doc.title},
			Body:         bytes.NewReader(doc.body),
		}); err != nil {
			t.Fatal(err)
		}
	}
	writeSearchConfig(t, store, public)
	return store
}

// A library document is served by the conversations' rule: a public feed
// entry is anybody's, its held summary in what fetch answers, and a link
// page on no roster is nobody's.
func TestServeAnswersALibraryDocumentByTheConversationsRule(t *testing.T) {
	seedLibrary(t, "[search]\npublic = [\"feed\"]\n")
	addr := startServe(t)

	status, body := restGet(t, addr, "/v1/search?query=breeders")
	if got := hitTitles(body); status != http.StatusOK || len(got) != 1 || !strings.HasPrefix(got[0], "feed") {
		t.Fatalf("status %d, hits %v; want the feed entry alone", status, got)
	}
	status, body = restGet(t, addr, "/v1/fetch?locator=feeds/seed/g1")
	doc, _ := body["data"].(map[string]any)["document"].(map[string]any)
	if markdown, _ := doc["markdown"].(string); status != http.StatusOK || !strings.Contains(markdown, "Breeders & rules.") {
		t.Errorf("status %d, document %v; want the entry with its held summary", status, doc)
	}
	if status, _ := restGet(t, addr, "/v1/fetch?locator=https://acme.test/breeders-plan"); status != http.StatusNotFound {
		t.Errorf("fetching a non-public link page = %d, want 404", status)
	}
}

// Serve's conversation page draws a Slack channel beside the name the sweep's
// directory snapshot gave it; the capture itself still holds only the id.
func TestServesConversationPageDrawsTheSlackChannelsName(t *testing.T) {
	store := seedPublicAndPrivate(t)
	names := intakedomain.SlackNames{Channels: map[string]string{"C0TRIALS": "trials"}}
	if err := writeSlackDirectory(t.Context(), localfs.New(store), names, time.Now(), ""); err != nil {
		t.Fatal(err)
	}
	addr := startServe(t)

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/show?locator=slack/channels/C0TRIALS/messages/1754300000.1", nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	page, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(page), "#trials (C0TRIALS)") {
		t.Errorf("status %d, page lacks the channel's name beside its id:\n%s", resp.StatusCode, page)
	}
}

// A local file is granted by the attendee rule, as a conversation is: the
// reader it names as a participant finds it on the page and in /search, and
// nobody else does.
func TestServeBehindIAPAnswersALocalFileToItsParticipantsAlone(t *testing.T) {
	seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	if _, err := artifactstore.New(localfs.New(os.Getenv("CAPPY_DATA_DIR")), nil).Put(t.Context(), artifactstore.Request{
		IntakeID:     "019fda81-83cf-72d1-bd4a-f55b6715f8a8",
		RunID:        "019fda81-83cf-72d1-bd4a-f55b6715f8ae",
		Source:       intakedomain.Source{Kind: intakedomain.SourceKindLocalFile, Locator: "notes/greenhouse.md"},
		ArtifactKind: "document",
		MediaType:    "text/markdown",
		CapturedAt:   time.Date(2026, 10, 3, 8, 20, 0, 0, time.UTC),
		Association: intakedomain.Association{
			Title:        "Greenhouse notebook",
			Participants: []intakedomain.Participant{{DisplayName: "Ada Example", Handle: "ada@acme.example", Role: "attendee"}},
		},
		Body: strings.NewReader("# Greenhouse notebook\n\nThe phosphorus plots dried out.\n"),
	}); err != nil {
		t.Fatal(err)
	}
	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	addr := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})

	for _, reader := range []string{"Ada@Acme.example", "eve@acme.example"} {
		want := reader == "Ada@Acme.example"
		assertion := keys.assertion(t, reader)
		_, body := readerGet(t, addr, "/v1/search?query=greenhouse", assertion)
		if got := len(hitTitles(body)) == 1; got != want {
			t.Errorf("%s's hits for the local file's title = %v, want it %t", reader, hitTitles(body), want)
		}
		if _, _, page := pageGet(t, addr, "/inbox", assertion); strings.Contains(page, "Greenhouse notebook") != want {
			t.Errorf("%s's page lists the local file = %t, want %t", reader, !want, want)
		}
	}
}

// --operator is this workstation's own corpus: on loopback, every request is
// CAPPY_API_OPERATOR's and answered all of it, meetings they did not attend
// too, and a request naming any other host is refused, since only a page
// rebinding a name of its own to this address would send one.
func TestServeAsTheOperatorAnswersTheirCorpusOnLoopbackAlone(t *testing.T) {
	adaMeeting, bobMeeting := seedTeam(t, "")
	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})

	status, body := restGet(t, addr, "/v1/search?query=nitrogen")
	got := strings.Join(hitTitles(body), " | ")
	if status != http.StatusOK || !strings.Contains(got, "nitrogen with ada") || !strings.Contains(got, "nitrogen with bob") {
		t.Fatalf("status %d, hits %q; want ada's meeting and bob's", status, got)
	}
	if status, _ := restGet(t, addr, "/v1/fetch?locator="+adaMeeting); status != http.StatusOK {
		t.Errorf("fetching the operator's meeting = %d, want 200", status)
	}
	if status, _ := restGet(t, addr, "/v1/fetch?locator="+bobMeeting); status != http.StatusOK {
		t.Errorf("fetching bob's meeting = %d, want 200", status)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/v1/search?query=nitrogen", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = "rebound.example:" + strings.Split(addr, ":")[1]
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("a request naming another host = %d, want 401", resp.StatusCode)
	}
}

// tailscale serve proxies the operator's own tailnet devices to the loopback
// bind under the machine's ts.net name, stating who in Tailscale-User-Login;
// that login must be the operator's, and the header under any other host is a
// rebinding page's forgery.
func TestServeAsTheOperatorAnswersTheirTailnetLoginThroughTailscaleServe(t *testing.T) {
	seedTeam(t, "")
	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})
	port := strings.Split(addr, ":")[1]

	for _, tc := range []struct {
		host, login string
		want        int
	}{
		{"mac.tailnet.ts.net", "ada@acme.example", http.StatusOK},
		{"mac.tailnet.ts.net", "bob@acme.example", http.StatusUnauthorized},
		{"mac.tailnet.ts.net", "", http.StatusUnauthorized},
		{"rebound.example:" + port, "ada@acme.example", http.StatusUnauthorized},
	} {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/v1/search?query=nitrogen", nil)
		if err != nil {
			t.Fatal(err)
		}
		req.Host = tc.host
		if tc.login != "" {
			req.Header.Set("Tailscale-User-Login", tc.login)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("host %q as %q = %d, want %d", tc.host, tc.login, resp.StatusCode, tc.want)
		}
	}
}

// A loopback serve says where it is, since a workstation's log drops Info.
func TestServeOnLoopbackSaysItsLink(t *testing.T) {
	seedTeam(t, "")
	t.Setenv(envAPIOperator, "ada@acme.example")
	t.Setenv(envPort, "0")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var stderr bytes.Buffer
	ready := make(chan string, 1)
	done := make(chan error, 1)
	go func() { done <- serveCorpus(ctx, &stderr, corpusServeOptions{operator: true, ready: ready}) }()
	addr := <-ready
	cancel()
	<-done
	if !strings.Contains(stderr.String(), "http://"+addr+"/") {
		t.Errorf("stderr %q never names http://%s/", stderr.String(), addr)
	}
}

func TestServeAsTheOperatorNeedsOneAndLoopback(t *testing.T) {
	seedTeam(t, "")
	t.Setenv(envAPIOperator, "")
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"serve"}, &stdout, &stderr); code != exitInvalidInvocation || !strings.Contains(stderr.String(), "--operator") {
		t.Errorf("serve with nothing public = %d, stderr %q; want %d pointing at --operator", code, stderr.String(), exitInvalidInvocation)
	}
	stderr.Reset()
	if code := execute([]string{"serve", "--operator"}, &stdout, &stderr); code != exitInvalidInvocation || !strings.Contains(stderr.String(), envAPIOperator) {
		t.Errorf("--operator with nobody named = %d, stderr %q; want %d naming %s", code, stderr.String(), exitInvalidInvocation, envAPIOperator)
	}
	t.Setenv(envAPIOperator, "ada@acme.example")
	t.Setenv(envCorpusHTTPAddr, "0.0.0.0")
	stderr.Reset()
	if code := execute([]string{"serve", "--operator"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Errorf("--operator beyond loopback = %d, want %d; stderr %q", code, exitInvalidInvocation, stderr.String())
	}
	t.Setenv(envCorpusHTTPAddr, "")
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	stderr.Reset()
	if code := execute([]string{"serve", "--operator"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Errorf("--operator behind IAP = %d, want %d; stderr %q", code, exitInvalidInvocation, stderr.String())
	}
}

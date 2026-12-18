package main

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// The page offers exactly the kinds `cappy-corpus corpus override` takes.
func TestThePagesOverrideKindsAreTheVerbs(t *testing.T) {
	var offered []string
	for _, kind := range corpusapp.OverrideKinds {
		offered = append(offered, kind.Name)
		err := meetingdomain.Override{Kind: meetingdomain.OverrideKind(kind.Name)}.Validate()
		if errors.Is(err, meetingdomain.ErrOverrideKind) {
			t.Errorf("the page offers %q, which the domain does not know", kind.Name)
		}
	}
	for _, kind := range []meetingdomain.OverrideKind{
		meetingdomain.OverrideLink, meetingdomain.OverrideSeparate, meetingdomain.OverridePrefer,
		meetingdomain.OverrideDate, meetingdomain.OverrideExclude, meetingdomain.OverrideWithdraw,
	} {
		if !strings.Contains(" "+strings.Join(offered, " ")+" ", " "+string(kind)+" ") {
			t.Errorf("the page does not offer %s", kind)
		}
	}
}

func overridePost(t *testing.T, addr, target string, form url.Values, assertion string) (int, string) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, "http://"+addr+target, strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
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

// A meeting's page records an override through the verb's use case, after y,
// for a reader behind IAP, only over captures of meetings the attendee rule
// grants them, each record naming them; the page asks no reason, so the
// record says where it came from instead. The public and operator scopes
// offer none.
func TestAnIdentifiedReadersPageRecordsAnOverride(t *testing.T) {
	adaMeeting, _ := seedTeam(t, "[search]\npublic = [\"slack\"]\n")
	t.Setenv(envVaultDir, t.TempDir())
	prefer := url.Values{"meeting": {adaMeeting}, "kind": {"prefer"}, "anchor": {"sha256:" + strings.Repeat("a", 64)}, "confirm": {"y"}}

	public := startServeWith(t, corpusServeOptions{})
	if status, _ := overridePost(t, public, "/override/record", prefer, ""); status != http.StatusNotFound {
		t.Errorf("the public scope's record = %d, want 404", status)
	}

	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	hosted := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	if status, body := overridePost(t, hosted, "/override/record", prefer, keys.assertion(t, "bob@acme.example")); status != http.StatusBadRequest || !strings.Contains(body, "may not read") {
		t.Errorf("bob's record over ada's capture = %d %s, want 400: he may not read her meeting", status, body)
	}
	if status, body := overridePost(t, hosted, "/override/record", prefer, keys.assertion(t, "ada@acme.example")); status != http.StatusCreated {
		t.Fatalf("ada's record over her own capture = %d %s, want 201", status, body)
	}
	data, err := dataStore()
	if err != nil {
		t.Fatal(err)
	}
	inForce, err := overrideWriter{data: data}.InForce(t.Context())
	if err != nil || len(inForce) != 1 || inForce[0].Override.AssertedBy != "ada@acme.example" || inForce[0].Override.Reason != "" {
		t.Fatalf("in force = %+v, %v; want ada's prefer, naming her and the page", inForce, err)
	}
	timed := url.Values{"meeting": {adaMeeting}, "kind": {"date"}, "anchor": prefer["anchor"], "date": {"2026-10-01"}, "time": {"11:05"}, "confirm": {"y"}}
	if status, body := overridePost(t, hosted, "/override/record", timed, keys.assertion(t, "ada@acme.example")); status != http.StatusCreated {
		t.Fatalf("ada's timed date = %d %s, want 201", status, body)
	}
	if inForce, err = (overrideWriter{data: data}).InForce(t.Context()); err != nil || len(inForce) != 2 || inForce[0].Override.Time+inForce[1].Override.Time != "11:05" {
		t.Fatalf("in force = %+v, %v; want the date to carry the page's start", inForce, err)
	}
	if _, _, body := pageGet(t, hosted, "/show?locator="+adaMeeting, keys.assertion(t, "ada@acme.example")); !strings.Contains(body, "by ada@acme.example") {
		t.Errorf("ada's meeting page does not say who asserted the override")
	}
	t.Setenv(envIAPAudience, "")
	t.Setenv(envIAPWorkforcePool, "")

	// --operator's loopback page offers none: its data root holds no
	// meetings corpus, and the reader's form behind IAP is the one.
	t.Setenv(envAPIOperator, "ada@acme.example")
	operator := startServeWith(t, corpusServeOptions{operator: true})
	if status, _ := overridePost(t, operator, "/override/record", prefer, ""); status != http.StatusNotFound {
		t.Errorf("the operator's record = %d, want 404", status)
	}
}

// The page's override writes what `cappy-corpus corpus override` writes: the
// record, the run that names it, and the meeting rebuilt; a second copy is
// refused.
func TestOverrideWriterRecordsTheRunAndRebuildsTheMeeting(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	first := seedDatedRecording(t, root, "19:first-01", "first recording")
	second := seedDatedRecording(t, root, "19:second-02", "second recording")
	if code, _, stderr := runOverride(t, "corpus", "rebuild"); code != exitOK {
		t.Fatalf("reindex = %d; stderr = %s", code, stderr)
	}

	ctx := context.Background()
	port := overrideWriter{data: localfs.New(root), via: "cappy-corpus serve override"}
	link := meetingapp.Assertion{Kind: meetingdomain.OverrideLink, Anchors: []string{first, second}, Reason: "one call, two laptops"}
	recorded, err := port.Assert(ctx, link)
	if err != nil {
		t.Fatalf("Assert() = %v", err)
	}
	if recorded.Override.RunID == "" {
		t.Error("the record carries no run")
	}

	joined := 0
	for _, row := range projectedRows(t, root) {
		if parts, _ := row["parts"].([]any); len(parts) == 2 {
			joined++
		}
	}
	if joined != 1 {
		t.Errorf("index = %v, want one row holding both recordings", projectedRows(t, root))
	}
	if refs := refsOfKind(t, clitest.ReadOnlyRun(t, root).Outputs, "meeting-override"); len(refs) != 1 {
		t.Errorf("the run does not name the override record")
	}

	inForce, err := port.InForce(ctx)
	if err != nil || len(inForce) != 1 || inForce[0].Override.Hash != recorded.Override.Hash {
		t.Errorf("InForce() = %+v, %v; want the one record", inForce, err)
	}
	if _, err := port.Assert(ctx, link); !errors.Is(err, meetingapp.ErrOverrideInForce) {
		t.Errorf("a second copy = %v, want ErrOverrideInForce", err)
	}
}

// A withdraw writes what `cappy-corpus corpus override withdraw` writes: the
// withdraw, the run naming it, and the meeting rebuilt without the withdrawn
// record; withdrawing it twice is refused.
func TestOverrideWriterRecordsAWithdrawsRun(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	first := seedDatedRecording(t, root, "19:call-01", "first recording")
	second := seedDatedRecording(t, root, "19:call-01", "second recording")

	ctx := context.Background()
	port := overrideWriter{data: localfs.New(root), via: "cappy-corpus serve override"}
	prefer, err := port.Assert(ctx, meetingapp.Assertion{Kind: meetingdomain.OverridePrefer, Anchors: []string{max(first, second)}, Reason: "the clean cut"})
	if err != nil {
		t.Fatalf("prefer: Assert() = %v", err)
	}
	withdraw := meetingapp.Assertion{Kind: meetingdomain.OverrideWithdraw, Revokes: prefer.Override.Hash, Reason: "the wrong take"}
	recorded, err := port.Assert(ctx, withdraw)
	if err != nil {
		t.Fatalf("withdraw: Assert() = %v", err)
	}
	if recorded.Override.RunID == "" {
		t.Error("the withdraw carries no run")
	}
	if strings.Contains(rebuiltDocuments(t, root, recorded.Override.Hash), prefer.Override.Hash) {
		t.Errorf("the rebuilt document still names the withdrawn prefer %s", prefer.Override.Hash)
	}
	if _, err := port.Assert(ctx, withdraw); !errors.Is(err, meetingapp.ErrOverrideRevoked) {
		t.Errorf("a second withdraw = %v, want ErrOverrideRevoked", err)
	}
}

// A meeting page reads the override records from the bucket once: warm, it
// reads none, and a record written through this serve is drawn on the next
// read without one (P2).
func TestThePageHoldsTheOverrideRecords(t *testing.T) {
	root := clitest.IsolatedStore(t)
	t.Setenv(envVaultDir, t.TempDir())
	first := seedDatedRecording(t, root, "19:first-01", "first recording")
	second := seedDatedRecording(t, root, "19:second-02", "second recording")
	if code, _, stderr := runOverride(t, "corpus", "rebuild"); code != exitOK {
		t.Fatalf("reindex = %d; stderr = %s", code, stderr)
	}
	ctx := t.Context()
	if _, err := (overrideWriter{data: localfs.New(root), via: "test"}).Assert(ctx, meetingapp.Assertion{
		Kind: meetingdomain.OverrideLink, Anchors: []string{first, second}, Reason: "one call, two laptops",
	}); err != nil {
		t.Fatal(err)
	}

	data := &countingStore{Store: localfs.New(root)}
	page := pageOverrides{port: overrideWriter{data: data, via: "cappy-corpus serve override", held: &vaultListings{}}}
	if held, err := page.InForce(ctx); err != nil || len(held) != 1 {
		t.Fatalf("cold InForce = %+v, %v; want the link", held, err)
	}
	before := data.reads()
	if held, err := page.InForce(ctx); err != nil || len(held) != 1 {
		t.Fatalf("warm InForce = %+v, %v; want the link", held, err)
	}
	if read := data.reads() - before; read != 0 {
		t.Errorf("a warm read made %d bucket reads, want 0", read)
	}

	if _, err := page.port.Assert(ctx, meetingapp.Assertion{Kind: meetingdomain.OverrideExclude, Anchors: []string{second}, Reason: "not a meeting"}); err != nil {
		t.Fatal(err)
	}
	before = data.reads()
	held, err := page.InForce(ctx)
	if err != nil || len(held) != 2 {
		t.Fatalf("InForce after a write = %+v, %v; want the link and the exclude", held, err)
	}
	if read := data.reads() - before; read != 0 {
		t.Errorf("the read after a write made %d bucket reads, want 0", read)
	}
}

package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/web"
)

// mergeRequest sends one request to the review as assertion's reader, or as
// nobody, never following a redirect, with header's fields beside.
func mergeRequest(t *testing.T, method, addr, target string, form url.Values, assertion string, header http.Header) (int, string) {
	t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequestWithContext(t.Context(), method, "http://"+addr+target, body)
	if err != nil {
		t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	}
	if assertion != "" {
		req.Header.Set(iap.Header, assertion)
	}
	for key, values := range header {
		req.Header[key] = values
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	read, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(read)
}

var pairFields = regexp.MustCompile(`name="a" value="([^"]+)"><input type="hidden" name="b" value="([^"]+)"`)

// offered is every pair a drawn page offers, as its a and b.
func offered(body string) [][2]string {
	var out [][2]string
	for _, match := range pairFields.FindAllStringSubmatch(body, -1) {
		out = append(out, [2]string{match[1], match[2]})
	}
	return out
}

// twoRecordings is two recordings no source joined, one title and one
// instant, assembled and indexed, under --operator: the review's pair.
func twoRecordings(t *testing.T) (addr, root string) {
	t.Helper()
	root = clitest.IsolatedStore(t)
	vault := t.TempDir()
	t.Setenv(envVaultDir, vault)
	first := seedDatedRecording(t, root, "19:first-01", "first recording")
	second := seedDatedRecording(t, root, "19:second-02", "second recording")
	if _, _, err := rebuildAffected(t.Context(), localfs.New(root), vault, []string{first, second}); err != nil {
		t.Fatalf("assemble: %v", err)
	}
	t.Setenv(envAPIOperator, "ada@acme.example")
	return startServeWith(t, corpusServeOptions{operator: true}), root
}

func inForceKinds(t *testing.T, root string) []meetingdomain.OverrideKind {
	t.Helper()
	entries, err := overrideWriter{data: localfs.New(root)}.InForce(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var kinds []meetingdomain.OverrideKind
	for _, entry := range entries {
		if k := entry.Override.Kind; (k == meetingdomain.OverrideLink || k == meetingdomain.OverrideSeparate) && (entry.Override.Reason != "" || entry.Override.AssertedBy == "") {
			t.Errorf("record = %+v, want its reader's, with no stock reason", entry.Override)
		}
		kinds = append(kinds, entry.Override.Kind)
	}
	return kinds
}

func decide(pair [2]string, key string) url.Values {
	return url.Values{"a": {pair[0]}, "b": {pair[1]}, "decision": {key}}
}

// y is the one confirmation: it records a link through the verb's use case,
// the meetings it joins are rebuilt into one, and the pair is gone.
func TestMergeReviewYLinksThePairThroughTheOverrides(t *testing.T) {
	addr, root := twoRecordings(t)
	status, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil)
	pairs := offered(body)
	if status != http.StatusOK || len(pairs) != 1 || !strings.Contains(body, "same title") {
		t.Fatalf("page = %d with %v; want the one pair, its signals named:\n%s", status, pairs, body)
	}

	status, _ = mergeRequest(t, http.MethodPost, addr, mergeReviewPath+"/decide", decide(pairs[0], "y"), "", nil)
	if status != http.StatusSeeOther {
		t.Fatalf("y = %d, want 303 back to the review", status)
	}
	if kinds := inForceKinds(t, root); len(kinds) != 1 || kinds[0] != meetingdomain.OverrideLink {
		t.Fatalf("in force = %v, want the one link", kinds)
	}
	joined := 0
	for _, row := range projectedRows(t, root) {
		if parts, _ := row["parts"].([]any); len(parts) == 2 {
			joined++
		}
	}
	if joined != 1 {
		t.Errorf("index = %v, want one meeting holding both recordings", projectedRows(t, root))
	}
	if _, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath+"?said=merged", nil, "", nil); len(offered(body)) != 0 || !strings.Contains(body, "Merged: a link override is recorded") {
		t.Errorf("after y the page still offers %v, or does not say so:\n%s", offered(body), body)
	}
}

// Granular's call filed through serve with no key is dated by its filer's
// assertion alone, and y beside the Teams meeting of that day links them:
// the link applies, the two are rebuilt into one, and the pair is gone.
func TestMergeReviewYLinksAKeylessFilingToTheCallOfItsDay(t *testing.T) {
	root := clitest.IsolatedStore(t)
	vault := t.TempDir()
	t.Setenv(envVaultDir, vault)
	data := localfs.New(root)
	teamsCall := seedDatedRecording(t, root, "19:weekly-01", "teams recording")
	if _, _, err := rebuildAffected(t.Context(), data, vault, []string{teamsCall}); err != nil {
		t.Fatalf("assemble: %v", err)
	}
	if _, _, err := fileUnheldTranscript(t.Context(), data, vault, "call.txt", []byte("Robin: the north field\nSam: is wet\n"), "2026-09-20", "", "ada@acme.example"); err != nil {
		t.Fatalf("file: %v", err)
	}
	t.Setenv(envAPIOperator, "ada@acme.example")
	addr := startServeWith(t, corpusServeOptions{operator: true})

	_, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil)
	pairs := offered(body)
	if len(pairs) != 1 || strings.Contains(body, `data-key="y" disabled`) {
		t.Fatalf("pairs = %v, want the one, y offered:\n%s", pairs, body)
	}
	if status, body := mergeRequest(t, http.MethodPost, addr, mergeReviewPath+"/decide", decide(pairs[0], "y"), "", nil); status != http.StatusSeeOther {
		t.Fatalf("y = %d, want 303:\n%s", status, body)
	}
	kinds := inForceKinds(t, root)
	if !slices.Contains(kinds, meetingdomain.OverrideLink) {
		t.Fatalf("in force = %v, want the link beside the filing's date", kinds)
	}
	joined := 0
	for _, row := range projectedRows(t, root) {
		if parts, _ := row["parts"].([]any); len(parts) == 2 && row["date"] == "2026-09-20" {
			joined++
		}
	}
	if joined != 1 {
		t.Errorf("index = %v, want one meeting on the call's day holding the recording and the filing", projectedRows(t, root))
	}
	if _, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil); len(offered(body)) != 0 {
		t.Errorf("after y the page still offers %v", offered(body))
	}
}

// n keeps them apart, recorded as a separate, and the pair is never offered
// again; s records nothing, so a skipped pair is still there.
func TestMergeReviewNRecordsTheSeparateAndSuppressesThePair(t *testing.T) {
	addr, root := twoRecordings(t)
	_, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil)
	pairs := offered(body)
	if len(pairs) != 1 {
		t.Fatalf("pairs = %v, want one", pairs)
	}
	if status, _ := mergeRequest(t, http.MethodPost, addr, mergeReviewPath+"/decide", decide(pairs[0], "s"), "", nil); status != http.StatusBadRequest || len(inForceKinds(t, root)) != 0 {
		t.Fatalf("a posted skip = %d, recording %v; want 400 and nothing", status, inForceKinds(t, root))
	}
	if status, _ := mergeRequest(t, http.MethodPost, addr, mergeReviewPath+"/decide", decide(pairs[0], "n"), "", nil); status != http.StatusSeeOther {
		t.Fatalf("n = %d, want 303", status)
	}
	if kinds := inForceKinds(t, root); len(kinds) != 1 || kinds[0] != meetingdomain.OverrideSeparate {
		t.Fatalf("in force = %v, want the one separate", kinds)
	}
	if _, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil); len(offered(body)) != 0 || !strings.Contains(body, "No pair is waiting") {
		t.Errorf("after n the page offers %v:\n%s", offered(body), body)
	}
	if status, body := mergeRequest(t, http.MethodPost, addr, mergeReviewPath+"/decide", decide(pairs[0], "y"), "", nil); status != http.StatusConflict || !strings.Contains(body, "no longer up for review") {
		t.Errorf("deciding it again = %d, want 409 in words:\n%s", status, body)
	}
}

// The public scope knows nobody to ask; behind IAP a reader is shown and
// decides only a pair whose meetings they both attended, and nothing posts
// from another origin.
func TestMergeReviewAnswersOnlyAReaderWhoAttendedBoth(t *testing.T) {
	store := clitest.IsolatedStore(t)
	writeSearchConfig(t, store, "[search]\npublic = [\"slack\"]\n")
	both := []meetingdomain.Participant{{DisplayName: "Ada", Handle: "ada@acme.example"}, {DisplayName: "Bob", Handle: "bob@acme.example"}}
	storeMeeting(t, store, meetingCapture("aa", func(c *meetingdomain.Capture) { c.Title = "Budget"; c.Participants = both }))
	storeMeeting(t, store, meetingCapture("bb", func(c *meetingdomain.Capture) {
		c.IntakeID = "019fda81-83cf-72d1-bd4a-f55b6715f8af"
		c.OccurredAt = c.OccurredAt.Add(3 * time.Hour)
		c.Title = "Budget"
		c.Participants = []meetingdomain.Participant{{DisplayName: "Bob", Handle: "bob@acme.example"}}
	}))

	public := startServeWith(t, corpusServeOptions{})
	if status, body := mergeRequest(t, http.MethodGet, public, mergeReviewPath, nil, "", nil); status != http.StatusForbidden || !strings.Contains(body, "knows neither") {
		t.Errorf("the public scope's review = %d, want 403 in words:\n%s", status, body)
	}

	keys := newIAPKeys(t)
	t.Setenv(envIAPAudience, testIAPAudience)
	t.Setenv(envIAPWorkforcePool, testIAPPool)
	t.Setenv(envCorpusHTTPAddr, "127.0.0.1")
	hosted := startServeWith(t, corpusServeOptions{iapKeysURL: keys.url})
	ada, bob := keys.assertion(t, "ada@acme.example"), keys.assertion(t, "bob@acme.example")

	_, body := mergeRequest(t, http.MethodGet, hosted, mergeReviewPath, nil, bob, nil)
	pairs := offered(body)
	if len(pairs) != 1 {
		t.Fatalf("bob attended both and is offered %v:\n%s", pairs, body)
	}
	if _, body := mergeRequest(t, http.MethodGet, hosted, mergeReviewPath, nil, ada, nil); len(offered(body)) != 0 {
		t.Errorf("ada attended one and is offered %v", offered(body))
	}
	if status, body := mergeRequest(t, http.MethodPost, hosted, mergeReviewPath+"/decide", decide(pairs[0], "n"), ada, nil); status != http.StatusForbidden || !strings.Contains(body, "attended both") {
		t.Errorf("ada deciding it = %d, want 403 in words:\n%s", status, body)
	}
	elsewhere := http.Header{"Sec-Fetch-Site": {"cross-site"}, "Origin": {"https://elsewhere.example"}}
	if status, _ := mergeRequest(t, http.MethodPost, hosted, mergeReviewPath+"/decide", decide(pairs[0], "n"), bob, elsewhere); status != http.StatusForbidden {
		t.Errorf("a post from another origin = %d, want 403", status)
	}
	if len(inForceKinds(t, store)) != 0 {
		t.Fatalf("a refused decision recorded %v", inForceKinds(t, store))
	}
	if status, body := mergeRequest(t, http.MethodPost, hosted, mergeReviewPath+"/decide", decide(pairs[0], "n"), bob, nil); status != http.StatusSeeOther {
		t.Fatalf("bob's n = %d, want 303:\n%s", status, body)
	}
	if kinds := inForceKinds(t, store); len(kinds) != 1 || kinds[0] != meetingdomain.OverrideSeparate {
		t.Errorf("in force = %v, want bob's separate", kinds)
	}
}

// The keys are the page's: each pair a form whose buttons carry y, n and s,
// one script loaded from the review's own route, and that script moving on j
// and k, pressing y and n through the form, skipping on s, and leaving a
// modified key or a typed field alone. A pair a link could not join offers
// no y.
func TestMergeReviewBindsItsKeys(t *testing.T) {
	addr, _ := twoRecordings(t)
	_, body := mergeRequest(t, http.MethodGet, addr, mergeReviewPath, nil, "", nil)
	for _, want := range []string{
		`<button class="control control-primary" name="decision" value="y" data-key="y">`,
		`<button class="control control-secondary" name="decision" value="n" data-key="n">`,
		`<button class="control control-secondary" type="button" data-key="s">`,
		`data-pair id="pair-0"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if strings.Count(body, "<script") != 1 || !strings.Contains(body, `<script src="/merge-review/page.js" defer></script>`) {
		t.Errorf("the page does not load its one script alone:\n%s", body)
	}

	status, script := mergeRequest(t, http.MethodGet, addr, mergeReviewPath+"/page.js", nil, "", nil)
	if status != http.StatusOK {
		t.Fatalf("script = %d", status)
	}
	for _, want := range []string{
		`case "j":`, `case "k":`, `case "y":`, `case "n":`, `case "s":`,
		"requestSubmit(button)", ":not([disabled])", "event.ctrlKey || event.metaKey || event.altKey",
		`closest("input, textarea, select, [contenteditable]")`, "pair.hidden = true", "!sent",
		`case "u":`, `role", "status"`, `setAttribute("aria-disabled", "true")`,
	} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}

	var drawn strings.Builder
	view := mergeReviewView{Asked: true, Pairs: []mergePair{{Signals: []string{"same day"}}}}
	if err := mergeReviewTemplate.Execute(&drawn, view); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(drawn.String(), `data-key="y" disabled>`) || !strings.Contains(drawn.String(), "not dated on one day") {
		t.Errorf("an unlinkable pair offers y:\n%s", drawn.String())
	}
}

// The merge review and the admin page draw the shared light sheet, as every
// Cappy page does: a sheet following a dark system, under tokens.css's fixed
// light body, drew dark cards under dark text. The focused pair, the one y
// and n act on, is ringed in an ink, and a disabled y is a ground, never an
// opacity its label reads through.
func TestMergeReviewAndAdminDrawTheSharedSheet(t *testing.T) {
	shared := string(web.Shared("cappy-corpus"))
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)
	review, admin := httptest.NewRecorder(), httptest.NewRecorder()
	mergeReview{}.draw(review, req, http.StatusOK, mergeReviewView{Asked: true, Pairs: []mergePair{{Signals: []string{"same day"}}}})
	corpusAdmin{}.draw(admin, req, http.StatusOK, adminView{})
	for name, body := range map[string]string{"merge review": review.Body.String(), "admin": admin.Body.String()} {
		if !strings.Contains(body, shared) || strings.Contains(body, "prefers-color-scheme") {
			t.Errorf("the %s does not draw the shared light sheet alone", name)
		}
	}
	for _, page := range []string{"serve_merge_review.html", "serve_admin.html"} {
		if source, err := os.ReadFile(page); err != nil || strings.Contains(string(source), "opacity") {
			t.Errorf("%s dims something by opacity (%v)", page, err)
		}
	}
	if !strings.Contains(review.Body.String(), `.pair.focus{outline:3px solid var(--brand-text);`) {
		t.Error("the focused pair is not ringed in the brand's text ink")
	}
	if !strings.Contains(admin.Body.String(), `<button class="control control-primary">`) {
		t.Error("the admin page's buttons are not the shared controls")
	}
}

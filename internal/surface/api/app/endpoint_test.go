package app_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/platform/web"
	"github.com/morris-frank/cappy/internal/surface/api/app"
)

// fake answers every port and remembers the last call, so a test states only
// what it expects to reach a port.
type fake struct {
	call   string
	caller string
	args   []string
	audio  string
	want   app.Want
	as     app.SaveAs
	err    error
	// library is what backlog-mine reads, through agentrun's own use case.
	library library
	// tokens is what the account-token rows keep, through agentrun's own
	// use cases.
	tokens tokenStore
	// wrote is the caller and arguments each call was last reached with,
	// kept apart from args, which the page's reads after a write overwrite.
	wrote map[string][]string
	// reads answers a read row by name in place of the echo, and calls is
	// every row answer reached, in order.
	reads map[string]app.Answer
	calls []string
	// errs fails one row's port by name, where err would fail them all.
	errs map[string]error
	// dismissals is each question-dismiss reached, as caller|question.
	dismissals []string
	// pacings is each loop-set-pace reached, as caller|change|hold.
	pacings []string
}

// tokenStore is a Claude token store held in memory, by secret id.
type tokenStore map[string]secrets.Value

var tokenStoredAt = time.Date(2026, 10, 11, 9, 30, 0, 0, time.UTC)

func (s tokenStore) Put(_ context.Context, id string, v secrets.Value) error { s[id] = v; return nil }
func (s tokenStore) Delete(_ context.Context, id string) error               { delete(s, id); return nil }
func (s tokenStore) Created(_ context.Context, id string) (time.Time, error) {
	if _, ok := s[id]; !ok {
		return time.Time{}, secrets.ErrNotFound
	}
	return tokenStoredAt, nil
}

func (f *fake) ShowClaudeToken(ctx context.Context, caller string) (agentrun.StoredClaudeToken, error) {
	return agentrun.ShowClaudeToken(ctx, f.tokenStore(), caller)
}

func (f *fake) SetClaudeToken(ctx context.Context, caller string, token secrets.Value) error {
	f.call, f.caller = "account-token-set", caller
	err := agentrun.SetClaudeToken(ctx, f.tokenStore(), caller, token)
	if err != nil {
		// cappy-worker's port says a malformed token is a refusal.
		err = fmt.Errorf("%w: %w", app.ErrRefused, err)
	}
	return err
}

func (f *fake) DeleteClaudeToken(ctx context.Context, caller string) error {
	f.call, f.caller = "account-token-delete", caller
	return agentrun.DeleteClaudeToken(ctx, f.tokenStore(), caller)
}

func (f *fake) PushQuota(_ context.Context, caller, reading string) (app.Answer, error) {
	f.call, f.caller, f.args = "quota-push", caller, []string{reading}
	return app.Answer{Summary: "kept"}, f.err
}

func (f *fake) tokenStore() tokenStore {
	if f.tokens == nil {
		f.tokens = tokenStore{}
	}
	return f.tokens
}

// library is a saved-task library held in memory; nothing writes it.
type library []savedtask.Task

func (l library) Save(savedtask.Task) error                { return nil }
func (l library) List() ([]savedtask.Task, error)          { return l, nil }
func (l library) Get(string) (savedtask.Task, bool, error) { return savedtask.Task{}, false, nil }
func (l library) Delete(string) error                      { return nil }

type noVerdicts struct{}

func (noVerdicts) Verdicts(context.Context) (map[string]agentrun.TaskVerdict, error) { return nil, nil }

func (f *fake) answer(call, caller string, args ...string) (app.Answer, error) {
	f.call, f.caller, f.args = call, caller, args
	f.calls = append(f.calls, call)
	if f.wrote == nil {
		f.wrote = map[string][]string{}
	}
	f.wrote[call] = append([]string{caller}, args...)
	if f.err != nil {
		return app.Answer{}, f.err
	}
	if err := f.errs[call]; err != nil {
		return app.Answer{}, err
	}
	if a, ok := f.reads[call]; ok {
		return a, nil
	}
	return app.Answer{Summary: call + " done", Data: map[string]any{"args": args}}, nil
}

func (f *fake) Runs(context.Context) (app.Answer, error)      { return f.answer("account-runs", "") }
func (f *fake) Status(context.Context) (app.Answer, error)    { return f.answer("workspace-show", "") }
func (f *fake) Quota(context.Context) (app.Answer, error)     { return f.answer("account-show", "") }
func (f *fake) Tasks(context.Context) (app.Answer, error)     { return f.answer("backlog-list", "") }
func (f *fake) Questions(context.Context) (app.Answer, error) { return f.answer("question-list", "") }
func (f *fake) Board(context.Context) (app.Answer, error)     { return f.answer("board", "") }
func (f *fake) AgentSessions(context.Context) (app.Answer, error) {
	return f.answer("session-list", "")
}

func (f *fake) Mine(ctx context.Context, caller string) (app.Answer, error) {
	f.call, f.caller = "backlog-mine", caller
	tasks, err := agentrun.MineTasks(ctx, f.library, noVerdicts{}, caller)
	return app.Answer{Summary: fmt.Sprintf("%d task(s)", len(tasks)), Data: map[string]any{"tasks": tasks}}, err
}

func (f *fake) Transcript(_ context.Context, session string) (app.Answer, error) {
	return f.answer("transcript", "", session)
}

func (f *fake) Speak(_ context.Context, caller, text string) (app.Audio, error) {
	f.call, f.caller, f.args = "speech-say", caller, []string{text}
	return app.Audio{Bytes: []byte("RIFF-speech"), Format: "wav"}, f.err
}

func (f *fake) Explain(_ context.Context, caller, text string) (app.Audio, error) {
	f.call, f.caller, f.args = "speech-narrate", caller, []string{text}
	return app.Audio{Bytes: []byte("RIFF-explained"), Format: "wav", Script: "the script"}, f.err
}

func (f *fake) Dialogue(_ context.Context, caller, text string) (app.Audio, error) {
	f.call, f.caller, f.args = "speech-dialogue", caller, []string{text}
	return app.Audio{Bytes: []byte("RIFF-dialogue"), Format: "wav"}, f.err
}

func (f *fake) Revoice(_ context.Context, caller, text string) (app.Audio, error) {
	f.call, f.caller, f.args = "speech-revoice", caller, []string{text}
	return app.Audio{Bytes: []byte("RIFF-revoiced"), Format: "wav"}, f.err
}

func (f *fake) SetSpeechModel(_ context.Context, caller, model string) (app.Answer, error) {
	f.call, f.caller, f.args = "speech-model-set", caller, []string{model}
	return app.Answer{Summary: "speech speaks with " + model}, f.err
}

func (f *fake) Save(_ context.Context, caller, task string, as app.SaveAs) (app.Answer, error) {
	f.as = as
	return f.answer("backlog-add", caller, task)
}

func (f *fake) SaveBatch(_ context.Context, caller string, lines []string, as app.SaveAs) (app.Answer, error) {
	f.as = as
	return f.answer("backlog-add batch", caller, lines...)
}

func (f *fake) Delete(_ context.Context, caller, task string) (app.Answer, error) {
	return f.answer("delete", caller, task)
}

func (f *fake) Launch(_ context.Context, caller, task string) (app.Answer, error) {
	return f.answer("launch", caller, task)
}

func (f *fake) Schedule(_ context.Context, caller, task, when string) (app.Answer, error) {
	return f.answer("schedule", caller, task, when)
}

func (f *fake) Unschedule(_ context.Context, caller, task string) (app.Answer, error) {
	return f.answer("unschedule", caller, task)
}

func (f *fake) Answer(_ context.Context, caller, question, answer string) (app.Answer, error) {
	return f.answer("answer", caller, question, answer)
}

func (f *fake) Dismiss(_ context.Context, caller, question string) (app.Answer, error) {
	f.dismissals = append(f.dismissals, caller+"|"+question)
	return f.answer("dismiss", caller, question)
}

func (f *fake) Resume(_ context.Context, caller, session, message string) (app.Answer, error) {
	return f.answer("resume", caller, session, message)
}

func (f *fake) Review(_ context.Context, caller, repository string, number int) (app.Answer, error) {
	return f.answer("workspace-review", caller, repository, fmt.Sprint(number))
}

func (f *fake) Overview(_ context.Context, caller string) (app.Answer, error) {
	return f.answer("workspace-summarize", caller)
}

func (f *fake) Research(_ context.Context, caller, question string) (app.Answer, error) {
	return f.answer("workspace-research", caller, question)
}

func (f *fake) Locate(_ context.Context, caller, session string) (app.Answer, error) {
	return f.answer("locate", caller, session)
}

func (f *fake) RemoveWorktree(_ context.Context, caller, repository, branch string) (app.Answer, error) {
	return f.answer("remove", caller, repository, branch)
}

func (f *fake) DeleteBranch(_ context.Context, caller, repository, branch string) (app.Answer, error) {
	return f.answer("branch", caller, repository, branch)
}

func (f *fake) Pacing(_ context.Context, caller string, change app.PacingChange, hold string) (app.Answer, error) {
	f.pacings = append(f.pacings, caller+"|"+string(change)+"|"+hold)
	return f.answer("loop-set-pace", caller, string(change), hold)
}

func (f *fake) Dictate(_ context.Context, caller string, want app.Want, rec app.Recording) (app.Dictated, error) {
	body, _ := io.ReadAll(rec.Body)
	f.call, f.caller, f.want, f.audio = "recording-clean", caller, want, string(body)
	if f.err != nil {
		return app.Dictated{}, f.err
	}
	if want == app.WantText {
		return app.Dictated{Destination: app.WantText, Text: "the words", Provenance: &provenance.Block{Claim: provenance.Inferred, Model: "m"}}, nil
	}
	return app.Dictated{Destination: app.WantTask, Applied: true, Text: "the words", Detail: "saved t1"}, nil
}

func (f *fake) ReleaseFile(_ context.Context, name string) (io.ReadCloser, int64, error) {
	f.call, f.args = "release", []string{name}
	if f.err != nil {
		return nil, 0, f.err
	}
	return io.NopCloser(strings.NewReader("the bytes of " + name)), -1, nil
}

func ports(f *fake) app.Ports {
	return app.Ports{
		Reads: f, Library: f, Questions: f, Sessions: f, Workspace: f, Loop: f, Dictation: f, Speech: f, Releases: f,
		Tokens: f, Quotas: f, Events: app.NewBroker(16),
	}
}

// operatorRoster grants operator@example.com, the caller most tests send as,
// every row.
func operatorRoster(t *testing.T) app.Roster {
	t.Helper()
	roster, err := app.NewRoster([]app.Member{{Email: "operator@example.com", Entitlements: []app.Entitlement{app.EntitlementOperator}}})
	if err != nil {
		t.Fatal(err)
	}
	return roster
}

func serve(t *testing.T, f *fake, identifier app.Identifier) http.Handler {
	t.Helper()
	return serveRoster(t, f, identifier, operatorRoster(t))
}

func serveRoster(t *testing.T, f *fake, identifier app.Identifier, roster app.Roster) http.Handler {
	t.Helper()
	endpoint, err := app.New(console.Default(), ports(f), identifier, roster, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	return endpoint.Handler()
}

func do(h http.Handler, method, path, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, "http://localhost"+path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestAWriteReachesItsPortWithTheCallerAndTheRowsArguments(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodPost, "/v1/question-answer", "application/json", `{"question":"q1","answer":"yes, merge it"}`)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if f.call != "answer" || f.caller != "operator@example.com" || strings.Join(f.args, "|") != "q1|yes, merge it" {
		t.Errorf("the port heard %s from %q with %v", f.call, f.caller, f.args)
	}
	var envelope struct {
		Operation, Status, Summary string
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Operation != "question-answer" || envelope.Summary != "answer done" {
		t.Errorf("envelope = %+v", envelope)
	}
}

// backlog-mine answers the verified caller's own tasks, whatever the request
// says about whose: never another owner's, never a shared one.
func TestBacklogMineNeverAnswersAnotherOwnersTaskOrASharedOne(t *testing.T) {
	f := &fake{library: library{
		{ID: "mine", Origin: savedtask.OriginAPI.By("operator@example.com")},
		{ID: "theirs", Origin: savedtask.OriginAPI.By("other@example.com")},
		{ID: "shared", Origin: savedtask.OriginAPI.By("operator@example.com"), Shared: true},
	}}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodGet, "/v1/backlog-mine?caller=other@example.com", "", "")
	if rec.Code != http.StatusOK || f.caller != "operator@example.com" {
		t.Fatalf("backlog-mine = %d (%s), read for %q", rec.Code, rec.Body, f.caller)
	}
	var got struct {
		Data struct {
			Tasks []struct{ ID string } `json:"tasks"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Data.Tasks) != 1 || got.Data.Tasks[0].ID != "mine" {
		t.Errorf("backlog-mine answered %s, want the caller's own task alone", rec.Body)
	}
}

func TestAnUnverifiedRequestIsRefusedBeforeAnyRoute(t *testing.T) {
	f := &fake{}
	h := serve(t, f, refuseAll{})

	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/v1/account-runs"},
		{http.MethodPost, "/v1/backlog-delete"},
		{http.MethodGet, "/v1/events"},
	} {
		if rec := do(h, tt.method, tt.path, "application/json", `{"task":"t"}`); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s = %d, want 401", tt.method, tt.path, rec.Code)
		}
	}
	if f.call != "" {
		t.Errorf("an unverified request reached %s", f.call)
	}
}

// A lookup is a GET of one thing named by the path, answered in the
// envelope, and a session the worker no longer knows is a 404 in words.
func TestASessionIsLocatedByAGetNamingItInThePath(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodGet, "/v1/session-locate/abc", "", "")
	if rec.Code != http.StatusOK || f.call != "locate" || len(f.args) != 1 || f.args[0] != "abc" {
		t.Fatalf("status = %d, call %s %v", rec.Code, f.call, f.args)
	}
	f.err = fmt.Errorf("%w: no session abc", app.ErrNotFound)
	rec = do(h, http.MethodGet, "/v1/session-locate/abc", "", "")
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "no session abc") {
		t.Errorf("an unknown session = %d %s, want 404 in words", rec.Code, rec.Body)
	}
}

func TestAReleaseFileIsItsBytesNamedByThePath(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodGet, "/v1/release/SHA256SUMS", "", "")
	if rec.Code != http.StatusOK || rec.Body.String() != "the bytes of SHA256SUMS" {
		t.Fatalf("status = %d, body %q", rec.Code, rec.Body)
	}
	if got := rec.Header().Get("Content-Type"); got != "application/octet-stream" {
		t.Errorf("content type = %q", got)
	}

	f.err = fmt.Errorf("%w: no cappy-plan9-mips", app.ErrNotFound)
	if rec := do(h, http.MethodGet, "/v1/release/cappy-plan9-mips", "", ""); rec.Code != http.StatusNotFound {
		t.Errorf("a file the release lacks = %d, want 404", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/v1/release", "", ""); rec.Code != http.StatusNotFound && rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("no file named = %d", rec.Code)
	}
}

func TestATranscriptIsReadByTheSessionThePathNames(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodGet, "/v1/session-show/s-1", "", "")
	if rec.Code != http.StatusOK || f.call != "transcript" || len(f.args) != 1 || f.args[0] != "s-1" {
		t.Fatalf("status = %d, call %q %v; body %s", rec.Code, f.call, f.args, rec.Body)
	}
	if !strings.Contains(rec.Body.String(), `"operation":"session-show"`) {
		t.Errorf("the answer is not session-transcript's envelope: %s", rec.Body)
	}
	if rec := do(h, http.MethodPost, "/v1/session-show/s-1", "application/json", "{}"); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("a POST of a read = %d, want 405", rec.Code)
	}
}

type refuseAll struct{}

func (refuseAll) Identify(*http.Request) (string, error) { return "", errors.New("no assertion") }

func TestAnOperatorNobodyConfiguredVerifiesNobody(t *testing.T) {
	if _, err := app.Operator("").Identify(httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/", nil)); err == nil {
		t.Error("an empty operator named a caller")
	}
}

func TestAnOperatorAnswersOnlyARequestNamingThisMachine(t *testing.T) {
	h := serve(t, &fake{}, app.Operator("operator@example.com"))
	for host, want := range map[string]int{
		"rebound.example:7777": http.StatusUnauthorized,
		"127.0.0.1:7777":       http.StatusOK,
		"localhost:7777":       http.StatusOK,
		"[::1]:7777":           http.StatusOK,
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+host+"/v1/account-runs", nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Errorf("GET /v1/account-runs naming %s = %d, want %d", host, rec.Code, want)
		}
	}
}

func TestAWriteIsAPostAndAReadIsAGet(t *testing.T) {
	h := serve(t, &fake{}, app.Operator("operator@example.com"))

	if rec := do(h, http.MethodGet, "/v1/backlog-delete", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET on a write = %d, want 405", rec.Code)
	}
	if rec := do(h, http.MethodPost, "/v1/account-runs", "", ""); rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST on a read = %d, want 405", rec.Code)
	}
	if rec := do(h, http.MethodGet, "/v1/account-runs", "", ""); rec.Code != http.StatusOK {
		t.Errorf("GET on a read = %d, want 200", rec.Code)
	}
}

func TestABodyThatDoesNotNameTheRowsArgumentsIsAnInvalidRequest(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	for name, body := range map[string]string{
		"missing":     `{"question":"q1"}`,
		"empty":       `{"question":"q1","answer":"  "}`,
		"unknown":     `{"question":"q1","answer":"yes","force":"true"}`,
		"not json":    `answer=yes`,
		"not strings": `{"question":1,"answer":"yes"}`,
	} {
		if rec := do(h, http.MethodPost, "/v1/question-answer", "application/json", body); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", name, rec.Code)
		}
	}
	if f.call != "" {
		t.Errorf("an invalid request reached %s", f.call)
	}
}

func TestPacingAndReviewAreRefusedBeforeTheirPortWhenMalformed(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"faster"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("an unknown pacing change = %d, want 400", rec.Code)
	}
	if rec := do(h, http.MethodPost, "/v1/workspace-review", "application/json", `{"repository":"o/r","pull-request":"twelve"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a pull request that is no number = %d, want 400", rec.Code)
	}
	if f.call != "" {
		t.Errorf("a malformed request reached %s", f.call)
	}
	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"lift"}`); rec.Code != http.StatusOK || f.args[0] != "lift" {
		t.Errorf("lift = %d, heard %v", rec.Code, f.args)
	}
}

// A hold is the one change that carries words: the integrator's own
// `hold <minutes> <why>`, handed on whole. Any other change carrying words
// is refused before the port.
func TestAPacingHoldCarriesItsLengthAndWhyAndNothingElseCarriesWords(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"lift 90"}`); rec.Code != http.StatusBadRequest || f.call != "" {
		t.Errorf("a lift with words = %d reaching %q, want 400 and nothing", rec.Code, f.call)
	}
	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"hold 90 at lunch"}`); rec.Code != http.StatusOK ||
		f.args[0] != "hold" || f.args[1] != "90 at lunch" {
		t.Errorf("hold = %d, heard %v", rec.Code, f.args)
	}
	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"hold"}`); rec.Code != http.StatusOK ||
		f.args[0] != "hold" || f.args[1] != "" {
		t.Errorf("a bare hold = %d, heard %v", rec.Code, f.args)
	}
}

func TestARefusalIsSaidAndAFailureIsNot(t *testing.T) {
	for _, tt := range []struct {
		err   error
		code  int
		words string
	}{
		{fmt.Errorf("%w: feat/x: 2 commits are not pushed", app.ErrRefused), http.StatusConflict, "2 commits are not pushed"},
		{fmt.Errorf("%w: no task t9", app.ErrNotFound), http.StatusNotFound, "no task t9"},
		{fmt.Errorf("%w: no OpenRouter key", app.ErrUnavailable), http.StatusServiceUnavailable, "no OpenRouter key"},
		{errors.New("open /home/someone/.local/share/mario: permission denied"), http.StatusInternalServerError, "the operation failed"},
	} {
		h := serve(t, &fake{err: tt.err}, app.Operator("operator@example.com"))
		rec := do(h, http.MethodPost, "/v1/workspace-remove-worktree", "application/json", `{"repository":"o/r","branch":"feat/x"}`)
		if rec.Code != tt.code || !strings.Contains(rec.Body.String(), tt.words) {
			t.Errorf("%v: %d %s, want %d naming %q", tt.err, rec.Code, rec.Body, tt.code, tt.words)
		}
		if tt.code == http.StatusInternalServerError && strings.Contains(rec.Body.String(), "/home/") {
			t.Errorf("a failure's own words reached the caller: %s", rec.Body)
		}
	}
}

func TestARecordingIsTheBodyAndTheResultNamesItsDestination(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodPost, "/v1/recording-clean", "audio/wav", "RIFF....")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if f.want != app.WantText || f.audio != "RIFF...." {
		t.Errorf("the port heard %q wanting %q", f.audio, f.want)
	}
	var envelope struct {
		Data struct {
			Destination string
			Applied     bool
			Text        string
			Provenance  provenance.Block
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Data.Destination != "text" || envelope.Data.Applied || envelope.Data.Text != "the words" {
		t.Errorf("a dictation came back as %+v; it is the desk's to apply, as text", envelope.Data)
	}
	if envelope.Data.Provenance.Claim != provenance.Inferred || envelope.Data.Provenance.Model != "m" {
		t.Errorf("provenance = %+v, want the corrected words' block", envelope.Data.Provenance)
	}

	if rec := do(h, http.MethodPost, "/v1/recording-decide", "", ""); rec.Code != http.StatusBadRequest {
		t.Errorf("an empty recording = %d, want 400", rec.Code)
	}
}

func TestSaveTakesWords(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	if rec := do(h, http.MethodPost, "/v1/backlog-add", "application/json", `{"task":"fix the thing"}`); rec.Code != http.StatusOK || f.call != "backlog-add" {
		t.Errorf("typed words: %d, heard %s", rec.Code, f.call)
	}
}

// A save is its caller's unless the body asks for it to be shared, starts
// whenever unless it asks for idle, is drafted unless it asks for raw, and
// merged unless it asks for review: booleans beside the words or the batch,
// and only booleans.
func TestSaveIsSharedIdleRawOrReviewOnlyWhenAsked(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	for body, want := range map[string]app.SaveAs{
		`{"task":"fix the thing"}`:                               {},
		`{"task":"fix the thing","shared":true}`:                 {Shared: true},
		`{"task":"fix the thing","shared":false}`:                {},
		`{"task":"fix the thing","idle":true}`:                   {Idle: true},
		`{"task":"fix the thing","shared":true,"idle":true}`:     {Shared: true, Idle: true},
		`{"tasks":["fix the flake"],"shared":true}`:              {Shared: true},
		`{"tasks":["fix the flake"],"idle":true}`:                {Idle: true},
		`{"tasks":["fix the flake"],"idle":true,"shared":false}`: {Idle: true},
		`{"task":"fix the thing","raw":true}`:                    {Raw: true},
		`{"task":"fix the thing","review":true}`:                 {Review: true},
		`{"tasks":["fix the flake"],"raw":true}`:                 {Raw: true},
		`{"tasks":["fix the flake"],"review":true,"raw":false}`:  {Review: true},
	} {
		f.as = app.SaveAs{Shared: !want.Shared, Idle: !want.Idle, Raw: !want.Raw, Review: !want.Review}
		if rec := do(h, http.MethodPost, "/v1/backlog-add", "application/json", body); rec.Code != http.StatusOK || f.as != want {
			t.Errorf("%s = %d, saved as %+v; want 200 and %+v", body, rec.Code, f.as, want)
		}
	}
	for _, body := range []string{
		`{"task":"fix the thing","shared":"yes"}`, `{"tasks":["one"],"shared":1}`,
		`{"task":"fix the thing","idle":"yes"}`, `{"tasks":["one"],"idle":"true"}`,
		`{"task":"fix the thing","raw":"yes"}`, `{"tasks":["one"],"review":1}`,
	} {
		f.call = ""
		if rec := do(h, http.MethodPost, "/v1/backlog-add", "application/json", body); rec.Code != http.StatusBadRequest || f.call != "" {
			t.Errorf("%s = %d, heard %q; want 400 and nothing saved", body, rec.Code, f.call)
		}
	}
	for _, body := range []string{`{"task":"x","shared":true}`, `{"task":"x","idle":true}`, `{"task":"x","raw":true}`, `{"task":"x","review":true}`} {
		f.call = ""
		if rec := do(h, http.MethodPost, "/v1/backlog-delete", "application/json", body); rec.Code != http.StatusBadRequest || f.call != "" {
			t.Errorf("%s on backlog-delete = %d, heard %q; want 400", body, rec.Code, f.call)
		}
	}
}

// The scratch pad's shape: several lines under "tasks", handed on whole for
// the worker to draft as one set; a list with nothing in it, or a field beside
// it, is the caller's mistake.
func TestSaveTakesABatchOfLines(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodPost, "/v1/backlog-add", "application/json", `{"tasks":["fix the flake","","cap the audit"]}`)
	if rec.Code != http.StatusOK || f.call != "backlog-add batch" || len(f.args) != 3 || f.args[2] != "cap the audit" {
		t.Errorf("a batch: %d, heard %s with %q", rec.Code, f.call, f.args)
	}
	for _, body := range []string{`{"tasks":["  "]}`, `{"tasks":"one"}`, `{"tasks":["one"],"task":"two"}`} {
		f.call = ""
		if rec := do(h, http.MethodPost, "/v1/backlog-add", "application/json", body); rec.Code != http.StatusBadRequest || f.call != "" {
			t.Errorf("%s = %d, heard %q; want 400 and nothing saved", body, rec.Code, f.call)
		}
	}
}

// A desk holds no speech key, so speak and explain answer with the audio
// itself, which the desk plays: the bytes ride the envelope as base64.
func TestSpeechAnswersWithTheAudioTheDeskPlays(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodPost, "/v1/speech-narrate", "application/json", `{"text":"the notes"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body)
	}
	if f.call != "speech-narrate" || f.args[0] != "the notes" {
		t.Errorf("the port heard %s with %v", f.call, f.args)
	}
	var envelope struct {
		Data struct {
			Audio  []byte
			Format string
			Script string
		}
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if string(envelope.Data.Audio) != "RIFF-explained" || envelope.Data.Format != "wav" || envelope.Data.Script != "the script" {
		t.Errorf("the answer carried %+v", envelope.Data)
	}
	if rec := do(h, http.MethodPost, "/v1/speech-say", "application/json", `{"text":"hello"}`); rec.Code != http.StatusOK || f.call != "speech-say" {
		t.Errorf("speak: %d, heard %s", rec.Code, f.call)
	}
}

// transcribe and dictate are recordings whose words come back and go nowhere
// else: a transcript raw, a dictation corrected.
func TestTranscribeAndDictateAnswerWithTheWords(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	for path, want := range map[string]app.Want{"/v1/recording-transcribe": app.WantTranscript, "/v1/recording-clean": app.WantText} {
		if rec := do(h, http.MethodPost, path, "audio/wav", "RIFF"); rec.Code != http.StatusOK || f.want != want {
			t.Errorf("%s: %d, heard %q", path, rec.Code, f.want)
		}
	}
}

func TestTheBoardIsOneRead(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))
	rec := do(h, http.MethodGet, "/v1/board", "", "")
	if rec.Code != http.StatusOK || f.call != "board" {
		t.Errorf("board: %d, heard %s", rec.Code, f.call)
	}
	// It names the caller it is for, so a desk finds its own seat by owner.
	var got struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil || got.Data[app.BoardCaller] != "operator@example.com" {
		t.Errorf("board data %v (%v), want its caller", got.Data, err)
	}
}

func TestNewRefusesACatalogueThatDisagreesWithTheRoutes(t *testing.T) {
	var ops []console.Operation
	for _, op := range console.Default().Operations() {
		if op.Name != "events" {
			ops = append(ops, op)
		}
	}
	short, err := console.New(ops)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.New(short, ports(&fake{}), app.Operator("o@example.com"), app.Roster{}, nil); err == nil || !strings.Contains(err.Error(), "events") {
		t.Errorf("New = %v, want a refusal naming the uncatalogued route", err)
	}
}

func TestNewRefusesAnUnboundPort(t *testing.T) {
	p := ports(&fake{})
	p.Workspace = nil
	if _, err := app.New(console.Default(), p, app.Operator("o@example.com"), app.Roster{}, nil); err == nil {
		t.Error("New accepted an endpoint with a port nothing answers")
	}
	if _, err := app.New(console.Default(), ports(&fake{}), nil, app.Roster{}, nil); err == nil {
		t.Error("New accepted an endpoint that identifies nobody")
	}
}

// A route renamed with its operation answers only at its current name: the
// former names' one release of grace is spent.
func TestAFormerRouteIsNotAnswered(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))
	if rec := do(h, http.MethodPost, "/v1/task-delete", "application/json", `{"task":"t1"}`); rec.Code != http.StatusNotFound || f.call != "" {
		t.Errorf("POST /v1/task-delete = %d, reached %q; want 404 and no port", rec.Code, f.call)
	}
}

// The worker serves no dashboard: `/` answers 404 to a caller it verified,
// as any path no route claims does, and a post there reaches no port.
func TestTheWorkerServesNoPageAtTheRoot(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		req := httptest.NewRequestWithContext(context.Background(), method, "http://localhost/", strings.NewReader("task=t"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s / = %d, want 404", method, rec.Code)
		}
	}
	if f.call != "" {
		t.Errorf("a request to / reached %s", f.call)
	}
}

// asserted is an identifier believing a test header, so two people can call
// one endpoint.
type asserted struct{}

func (asserted) Identify(r *http.Request) (string, error) {
	if who := r.Header.Get("X-Asserted"); who != "" {
		return who, nil
	}
	return "", errors.New("no assertion")
}

// as sends a request as who, a form to the token page or JSON to a row.
func as(h http.Handler, who, method, path, contentType, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequestWithContext(context.Background(), method, "http://localhost"+path, strings.NewReader(body))
	req.Header.Set("X-Asserted", who)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if method == http.MethodPost {
		req.Header.Set("Origin", "http://localhost")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

const (
	formType   = "application/x-www-form-urlencoded"
	theirToken = "sk-ant-oat01-THEIRS-aaaaaaaaaaaaaaaaaaaaaaaa"
	ourToken   = "sk-ant-oat01-OURS-bbbbbbbbbbbbbbbbbbbbbbbbbbbb"
)

// employees is a roster holding nobody by name and every address at
// example.com as an employee.
func employees() app.Roster {
	return app.Roster{}.WithEmployees("example.com")
}

// held is owner's token in f, by agentrun's secret id for the address.
func held(f *fake, owner string) secrets.Value {
	return f.tokens[map[string]string{
		"a@example.com": "mario-worker-claude-token-a_40example_2ecom",
	}[owner]]
}

// A set stores under the address the identifier asserted, and a body naming
// anybody else is refused before any store.
func TestATokenIsStoredUnderTheAssertedEmailOnly(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, asserted{}, employees())

	if rec := as(h, "a@example.com", http.MethodPost, "/v1/account-token-set", "application/json", `{"token":"`+theirToken+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("account-token-set = %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, "a@example.com", http.MethodPost, "/token", formType, "token="+ourToken+"&owner=b%40example.com"); rec.Code != http.StatusOK {
		t.Fatalf("POST /token = %d %s", rec.Code, rec.Body)
	}
	if rec := as(h, "a@example.com", http.MethodPost, "/v1/account-token-set", "application/json",
		`{"token":"`+theirToken+`","owner":"b@example.com"}`); rec.Code != http.StatusBadRequest {
		t.Errorf("a set naming another owner = %d, want 400", rec.Code)
	}
	if len(f.tokens) != 1 || held(f, "a@example.com") != ourToken {
		t.Errorf("held %d token(s), want the caller's latest alone", len(f.tokens))
	}
}

// Neither a row's answer, the page, nor a log line spells a token, stored or
// refused.
func TestNoResponseOrLogCarriesTheToken(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	prev := slog.Default()
	slog.SetDefault(logger)
	t.Cleanup(func() { slog.SetDefault(prev) })

	f := &fake{}
	endpoint, err := app.New(console.Default(), ports(f), asserted{}, employees(), logger)
	if err != nil {
		t.Fatal(err)
	}
	h := endpoint.Handler()
	const malformed = "sk-ant-api03-a-key-and-not-a-setup-token"

	var bodies []string
	for _, rec := range []*httptest.ResponseRecorder{
		as(h, "a@example.com", http.MethodPost, "/v1/account-token-set", "application/json", `{"token":"`+ourToken+`"}`),
		as(h, "a@example.com", http.MethodPost, "/token", formType, "token="+ourToken),
		as(h, "a@example.com", http.MethodGet, "/v1/account-token-show", "", ""),
		as(h, "a@example.com", http.MethodGet, "/token", "", ""),
		as(h, "a@example.com", http.MethodPost, "/v1/account-token-set", "application/json", `{"token":"`+malformed+`"}`),
		as(h, "a@example.com", http.MethodPost, "/token", formType, "token="+malformed),
	} {
		bodies = append(bodies, rec.Body.String())
	}
	if !strings.Contains(bodies[1], "stored") || !strings.Contains(bodies[3], "since 11 October 2026") ||
		!strings.Contains(bodies[5], "not a Claude OAuth token") {
		t.Errorf("the page did not say stored, since when, or the refusal: %q", bodies)
	}
	for _, secret := range []string{ourToken, malformed, "OURS-bbbb", "a-key-and-not"} {
		for i, body := range bodies {
			if strings.Contains(body, secret) {
				t.Errorf("response %d carries the token: %s", i, body)
			}
		}
		if strings.Contains(logs.String(), secret) {
			t.Errorf("a log line carries the token: %s", logs.String())
		}
	}
}

func TestDeleteRemovesTheToken(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, asserted{}, employees())
	set := func() {
		if rec := as(h, "a@example.com", http.MethodPost, "/token", formType, "token="+ourToken); rec.Code != http.StatusOK {
			t.Fatalf("POST /token = %d %s", rec.Code, rec.Body)
		}
	}

	set()
	if rec := as(h, "a@example.com", http.MethodPost, "/token/delete", formType, ""); rec.Code != http.StatusBadRequest || held(f, "a@example.com") == "" {
		t.Errorf("an unconfirmed delete = %d, held %v: want 400 and the token kept", rec.Code, held(f, "a@example.com") != "")
	}
	if rec := as(h, "a@example.com", http.MethodPost, "/token/delete", formType, "confirm=yes"); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "no token stored") {
		t.Errorf("a confirmed delete = %d %s", rec.Code, rec.Body)
	}
	set()
	if rec := as(h, "a@example.com", http.MethodPost, "/v1/account-token-delete", "", ""); rec.Code != http.StatusOK {
		t.Errorf("account-token-delete = %d %s", rec.Code, rec.Body)
	}
	if len(f.tokens) != 0 {
		t.Errorf("%d token(s) held after delete", len(f.tokens))
	}
}

func TestOnePersonNeitherSeesNorReplacesAnothersToken(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, asserted{}, employees())
	if rec := as(h, "a@example.com", http.MethodPost, "/v1/account-token-set", "application/json", `{"token":"`+ourToken+`"}`); rec.Code != http.StatusOK {
		t.Fatalf("a's set = %d %s", rec.Code, rec.Body)
	}

	if rec := as(h, "b@example.com", http.MethodGet, "/v1/account-token-show?owner=a@example.com", "", ""); !strings.Contains(rec.Body.String(), `"stored":false`) {
		t.Errorf("b's show = %s, want none stored", rec.Body)
	}
	if rec := as(h, "b@example.com", http.MethodGet, "/token", "", ""); !strings.Contains(rec.Body.String(), "no token stored") {
		t.Errorf("b's page = %s, want none stored", rec.Body)
	}
	as(h, "b@example.com", http.MethodPost, "/token", formType, "token="+theirToken)
	as(h, "b@example.com", http.MethodPost, "/token/delete", formType, "confirm=yes")
	if held(f, "a@example.com") != ourToken {
		t.Error("b replaced or deleted a's token")
	}
}

func TestTheTokenPageAnswersNobodyUnverifiedAndNoForeignPost(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, asserted{}, employees())
	if rec := as(h, "", http.MethodGet, "/token", "", ""); rec.Code != http.StatusUnauthorized {
		t.Errorf("GET /token unverified = %d, want 401", rec.Code)
	}
	for _, path := range []string{"/token", "/token/delete"} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "http://localhost"+path, strings.NewReader("token="+ourToken+"&confirm=yes"))
		req.Header.Set("X-Asserted", "a@example.com")
		req.Header.Set("Content-Type", formType)
		req.Header.Set("Origin", "https://elsewhere.example")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("a cross-origin POST %s = %d, want 403", path, rec.Code)
		}
	}
	if f.call != "" {
		t.Errorf("a refused request reached %s", f.call)
	}
}

// Each worker page's tab is named for the page, then cappy-worker, under
// cappy-worker's mark.
func TestEachWorkerPagesHeadCarriesItsTitleAndFavicon(t *testing.T) {
	h := serveRoster(t, &fake{}, asserted{}, employees())
	icon := `<link rel="icon" href="data:image/svg&#43;xml;base64,`
	for path, title := range map[string]string{"/token": "Claude token | cappy-worker"} {
		head, _, _ := strings.Cut(as(h, "a@example.com", http.MethodGet, path, "", "").Body.String(), "</head>")
		if !strings.Contains(head, "<title>"+title+"</title>") || !strings.Contains(head, icon) {
			t.Errorf("GET %s's head lacks its title %q or cappy-worker's favicon:\n%s", path, title, head)
		}
	}
}

// Each worker page draws on the shared Cappy sheet branded cappy-worker's.
func TestEachWorkerPageDrawsTheSharedSheet(t *testing.T) {
	h := serveRoster(t, &fake{}, asserted{}, employees())
	for _, path := range []string{"/token"} {
		body := as(h, "a@example.com", http.MethodGet, path, "", "").Body.String()
		if !strings.Contains(body, string(web.Shared("cappy-worker"))) {
			t.Errorf("GET %s does not draw the shared sheet", path)
		}
	}
}

// The token page is drawn in the shared Cappy frame: the caller and their
// token page in its header, and a rail that is the link to the corpus at the
// origin the composition root was told, and nothing else — no Worker entry,
// the worker serving no page for one to lead to.
func TestTheTokenPageIsDrawnInTheSharedFrameLinkingOnlyTheCorpus(t *testing.T) {
	endpoint, err := app.New(console.Default(), ports(&fake{}), asserted{}, employees(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	h := endpoint.WithNav(web.Nav{Corpus: "https://corpus.example.com/"}).Handler()
	body := as(h, "a@example.com", http.MethodGet, "/token", "", "").Body.String()
	_, rail, _ := strings.Cut(body, `<div class="shell-rail">`)
	rail, _, _ = strings.Cut(rail, "</nav>")
	if !strings.Contains(rail, `<li><a href="https://corpus.example.com/">Corpus</a></li>`) || strings.Count(rail, "<a ") != 1 || strings.Contains(rail, "Worker") {
		t.Errorf("GET /token's rail is not the corpus link alone:\n%s", rail)
	}
	if !strings.Contains(body, `<span class="shell-context"><span class="who">a@example.com</span><a href="/token">Claude token</a></span>`) ||
		!strings.Contains(body, `<details class="shell-menu"><summary>Menu</summary>`) {
		t.Errorf("GET /token's header lacks the caller, their token page or the phone's menu:\n%s", body)
	}
	// Told no corpus, the worker draws none rather than guessing.
	body = as(serveRoster(t, &fake{}, asserted{}, employees()), "a@example.com", http.MethodGet, "/token", "", "").Body.String()
	_, rail, _ = strings.Cut(body, `<div class="shell-rail">`)
	if rail, _, _ = strings.Cut(rail, "</nav>"); strings.Contains(rail, "<a ") {
		t.Errorf("a worker told no corpus links one:\n%s", rail)
	}
}

// Each worker page's header draws animated cappy beside the wordmark, its
// small mark left to the favicon.
func TestEachWorkerPagesHeaderDrawsAnimatedCappy(t *testing.T) {
	h := serveRoster(t, &fake{}, asserted{}, employees())
	for _, path := range []string{"/token"} {
		body := as(h, "a@example.com", http.MethodGet, path, "", "").Body.String()
		_, header, _ := strings.Cut(body, `<header class="shell-header">`)
		header, _, _ = strings.Cut(header, "</header>")
		if !strings.Contains(header, `<span class="cappy-animated"><img class="character" src="data:image/gif;base64,`) || !strings.Contains(header, "Mario") || strings.Contains(header, `class="mark"`) {
			t.Errorf("GET %s's header is not animated cappy beside the wordmark:\n%s", path, header)
		}
	}
}

// Research is the question's one string, handed to the port as typed.
func TestResearchHandsTheQuestionToItsPort(t *testing.T) {
	f := &fake{}
	h := serve(t, f, app.Operator("operator@example.com"))

	rec := do(h, http.MethodPost, "/v1/workspace-research", "application/json", `{"question":"who sells biologicals in Kenya?"}`)
	if rec.Code != http.StatusOK || f.call != "workspace-research" || len(f.args) != 1 || f.args[0] != "who sells biologicals in Kenya?" {
		t.Fatalf("research = %d (%s), the port heard %q %v", rec.Code, rec.Body, f.call, f.args)
	}
}

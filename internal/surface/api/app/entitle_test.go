package app_test

import (
	"net/http"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/surface/api/app"
)

// team is the operator, a teammate holding speech, and one holding the work
// loop.
func team(t *testing.T) app.Roster {
	t.Helper()
	roster, err := app.NewRoster([]app.Member{
		{Email: "operator@example.com", Entitlements: []app.Entitlement{app.EntitlementOperator}},
		{Email: "Speaker@Example.com", Entitlements: []app.Entitlement{app.EntitlementSpeech}},
		{Email: "looper@example.com", Entitlements: []app.Entitlement{app.EntitlementWorkLoop}},
	})
	if err != nil {
		t.Fatal(err)
	}
	return roster
}

func TestAnEntitledCallerReachesTheRow(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, app.Operator("speaker@example.com"), team(t))

	rec := do(h, http.MethodPost, "/v1/speech-say", "application/json", `{"text":"hello"}`)
	if rec.Code != http.StatusOK || f.call != "speech-say" || f.caller != "speaker@example.com" {
		t.Fatalf("speak = %d (%s), the port heard %q from %q", rec.Code, rec.Body, f.call, f.caller)
	}
}

func TestAnUnentitledCallerIsRefused403InWordsBeforeThePort(t *testing.T) {
	f := &fake{}
	h := serveRoster(t, f, app.Operator("speaker@example.com"), team(t))

	rec := do(h, http.MethodPost, "/v1/backlog-start", "application/json", `{"task":"t1"}`)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("backlog-start = %d, want 403", rec.Code)
	}
	if body := rec.Body.String(); !strings.Contains(body, "not entitled: backlog-start") {
		t.Errorf("the refusal said %s, want it in words naming the row", body)
	}
	if f.call != "" {
		t.Errorf("an unentitled request reached %s", f.call)
	}
}

// Deny by default: a row the table names for nobody is the operator's, and a
// verified caller the roster does not name reaches nothing, a read included.
func TestARowWithNoEntitlementIsTheOperatorsAlone(t *testing.T) {
	roster := team(t)
	for _, row := range []string{"workspace-summarize", "workspace-review", "workspace-research"} {
		if roster.Entitled("speaker@example.com", row) || roster.Entitled("looper@example.com", row) {
			t.Errorf("%s reached a member the table names it for nobody", row)
		}
		if !roster.Entitled("operator@example.com", row) {
			t.Errorf("%s did not reach the operator", row)
		}
	}
	for _, op := range console.Default().For(console.SurfaceAPI) {
		if roster.Entitled("stranger@example.com", op.Name) {
			t.Errorf("%s reached a verified caller the roster does not name", op.Name)
		}
	}
	if (app.Roster{}).Entitled("operator@example.com", "account-runs") {
		t.Error("an empty roster entitled somebody")
	}

	f := &fake{}
	h := serveRoster(t, f, app.Operator("looper@example.com"), roster)
	if rec := do(h, http.MethodPost, "/v1/workspace-summarize", "application/json", ``); rec.Code != http.StatusForbidden || f.call != "" {
		t.Errorf("overview from the work loop's holder = %d and reached %q, want 403 and nothing", rec.Code, f.call)
	}
}

func TestTheWorkLoopHoldsTasksLaunchesResumesAnswersPacingWorktreesAndBranches(t *testing.T) {
	roster := team(t)
	for _, row := range []string{
		"backlog-add", "backlog-delete", "backlog-start", "backlog-schedule", "backlog-unschedule",
		"session-continue", "question-answer", "question-dismiss", "loop-set-pace", "workspace-remove-worktree", "workspace-delete-branch",
	} {
		if !roster.Entitled("looper@example.com", row) {
			t.Errorf("the work loop's holder was refused %s", row)
		}
		if roster.Entitled("speaker@example.com", row) {
			t.Errorf("speech alone reached %s", row)
		}
	}
	for _, row := range []string{"speech-say", "speech-narrate", "recording-transcribe", "recording-clean"} {
		if !roster.Entitled("speaker@example.com", row) || roster.Entitled("looper@example.com", row) {
			t.Errorf("%s is speech's, and only speech's", row)
		}
	}
}

func TestARosterRefusesWhatWouldBeASilentGrantOrRefusal(t *testing.T) {
	for name, members := range map[string][]app.Member{
		"unknown entitlement": {{Email: "a@example.com", Entitlements: []app.Entitlement{"admin"}}},
		"email twice":         {{Email: "a@example.com"}, {Email: "A@example.com"}},
		"nobody":              {{Entitlements: []app.Entitlement{app.EntitlementSpeech}}},
	} {
		if _, err := app.NewRoster(members); err == nil {
			t.Errorf("%s: the roster was accepted", name)
		}
	}
}

// An employee the roster does not name holds the employee's defaults by their
// verified address's domain: saving a task, speech and the desk's upgrade,
// never the loop. A domain match is exact, and a roster row still wins.
func TestAnEmployeeTheRosterDoesNotNameHoldsTheDefaults(t *testing.T) {
	roster, err := app.NewRoster([]app.Member{
		{Email: "operator@acme.example", Entitlements: []app.Entitlement{app.EntitlementOperator}},
		{Email: "restricted@acme.example", Entitlements: []app.Entitlement{app.EntitlementSpeech}},
	})
	if err != nil {
		t.Fatal(err)
	}
	roster = roster.WithEmployees("Acme.example")
	for _, row := range []string{"backlog-add", "backlog-mine", "speech-say", "speech-narrate", "recording-transcribe", "recording-clean", "release"} {
		if !roster.Entitled("new.hire@acme.example", row) {
			t.Errorf("an employee with no roster row was refused %s", row)
		}
	}
	for _, row := range []string{"loop-set-pace", "backlog-start", "backlog-delete", "backlog-list", "workspace-remove-worktree", "workspace-summarize", "events"} {
		if roster.Entitled("new.hire@acme.example", row) {
			t.Errorf("an employee with no roster row reached %s", row)
		}
	}
	for _, caller := range []string{"guest@example.com", "someone@acme.example.example.com", "someone@notacme.example", ""} {
		if roster.Entitled(caller, "backlog-add") {
			t.Errorf("%q, not an employee, was entitled", caller)
		}
	}
	if roster.Entitled("restricted@acme.example", "backlog-add") || !roster.Entitled("restricted@acme.example", "speech-say") {
		t.Error("an employee's roster row did not decide for them")
	}
	if !roster.Entitled("operator@acme.example", "loop-set-pace") {
		t.Error("the operator lost a row to the employee's defaults")
	}
	if (app.Roster{}).WithEmployees("").Entitled("@", "backlog-add") {
		t.Error("an unset employee domain recognised somebody")
	}

	f := &fake{}
	h := serveRoster(t, f, app.Operator("new.hire@acme.example"), roster)
	if rec := do(h, http.MethodGet, "/v1/backlog-mine", "", ""); rec.Code != http.StatusOK || f.call != "backlog-mine" {
		t.Errorf("an employee's own tasks = %d (%s) and reached %q, want 200 and the port", rec.Code, rec.Body, f.call)
	}
	f.call = ""
	rec := do(h, http.MethodPost, "/v1/backlog-start", "application/json", `{"task":"t1"}`)
	if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "not entitled: backlog-start") || f.call != "" {
		t.Errorf("an employee's launch = %d (%s) and reached %q, want 403 in words and nothing", rec.Code, rec.Body, f.call)
	}
	if rec := do(h, http.MethodPost, "/v1/loop-set-pace", "application/json", `{"change":"hold"}`); rec.Code != http.StatusForbidden || f.call != "" {
		t.Errorf("pacing from an employee = %d and reached %q, want 403 and nothing", rec.Code, f.call)
	}
}

// A pushed reading steers the rotation, so it is the operator's and a
// corpus-admin's alone: deny by default, the work loop and an employee
// included.
func TestOnlyTheOperatorAndACorpusAdminPushAQuotaReading(t *testing.T) {
	roster, err := app.NewRoster([]app.Member{
		{Email: "operator@example.com", Entitlements: []app.Entitlement{app.EntitlementOperator}},
		{Email: "admin@example.com", Entitlements: []app.Entitlement{app.EntitlementCorpusAdmin}},
		{Email: "looper@example.com", Entitlements: []app.Entitlement{app.EntitlementWorkLoop, app.EntitlementSpeech}},
	})
	if err != nil {
		t.Fatal(err)
	}
	roster = roster.WithEmployees("example.com")
	const body = `{"reading":"{\"account\":\"mara@acme.example\"}"}`
	for caller, want := range map[string]int{
		"operator@example.com": http.StatusOK,
		"admin@example.com":    http.StatusOK,
		"looper@example.com":   http.StatusForbidden,
		"someone@example.com":  http.StatusForbidden,
		"stranger@else.org":    http.StatusForbidden,
	} {
		f := &fake{}
		rec := do(serveRoster(t, f, app.Operator(caller), roster), http.MethodPost, "/v1/quota-push", "application/json", body)
		if rec.Code != want {
			t.Errorf("%s: quota-push = %d (%s), want %d", caller, rec.Code, rec.Body, want)
		}
		heard := f.call == "quota-push"
		switch {
		case heard != (want == http.StatusOK):
			t.Errorf("%s: the port heard %q", caller, f.call)
		case heard && (f.caller != caller || f.args[0] != `{"account":"mara@acme.example"}`):
			t.Errorf("%s: the port heard %q from %q", caller, f.args, f.caller)
		}
	}
}

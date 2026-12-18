package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// usageEndpoint is Anthropic's usage and token endpoints: every login is
// answered testdata/claude-usage's real answer, and a refresh is counted and
// refused, so a test sees whether one was tried.
type usageEndpoint struct {
	*httptest.Server
	asks, grants atomic.Int32
}

func newUsageEndpoint(t *testing.T) *usageEndpoint {
	t.Helper()
	body, err := os.ReadFile(filepath.Join("..", "..", "testdata", "claude-usage", "spend-room.json"))
	if err != nil {
		t.Fatal(err)
	}
	u := &usageEndpoint{}
	u.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/token" {
			u.grants.Add(1)
			http.Error(w, "no", http.StatusServiceUnavailable)
			return
		}
		u.asks.Add(1)
		_, _ = w.Write(body)
	}))
	t.Cleanup(u.Close)
	return u
}

// profile writes one login under home's ~/.claude-profiles as Claude Code
// does off macOS: the account in .claude.json, the token beside it.
func profile(t *testing.T, home, name string, expires time.Time) string {
	t.Helper()
	dir := filepath.Join(home, claudeProfilesDir, name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	account := `{"oauthAccount":{"emailAddress":"` + name + `@acme.example"}}`
	login := `{"claudeAiOauth":{"accessToken":"a-` + name + `","refreshToken":"r-` + name + `","expiresAt":` +
		strconv.FormatInt(expires.UnixMilli(), 10) + `}}`
	for file, body := range map[string]string{".claude.json": account, ".credentials.json": login} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// The desk measures one reading per account it holds a login for, and the
// login Claude Code has active, expired, is left to Claude Code: no refresh
// is tried with it.
func TestTheDeskMeasuresEachProfileAndNeverRefreshesTheActiveOne(t *testing.T) {
	home, endpoint := t.TempDir(), newUsageEndpoint(t)
	profile(t, home, "fraser", time.Now().Add(time.Hour))
	profile(t, home, "milo", time.Now().Add(time.Hour))
	active := profile(t, home, "mara", time.Now().Add(-time.Hour))
	usage := deskUsage(t.Context(), envOf(map[string]string{"CLAUDE_CONFIG_DIR": active}), home)
	usage.Keychain, usage.Client = nil, endpoint.Client()
	usage.UsageURL, usage.TokenURL = endpoint.URL+"/usage", endpoint.URL+"/token"

	readings, err := usage.Usage(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]agentrun.AccountUsage{}
	for _, u := range readings {
		got[u.Account] = u
	}
	for _, account := range []string{"fraser@acme.example", "milo@acme.example"} {
		if u := got[account]; u.Status != "ok" || !u.Quota.Known() {
			t.Errorf("%s = %+v, want a reading", account, u)
		}
	}
	if u := got["mara@acme.example"]; u.Quota.Known() || !strings.Contains(u.Status, "Claude Code's to refresh") {
		t.Errorf("the active login = %+v, want it unmeasured and left to Claude Code", u)
	}
	if len(readings) != 3 || endpoint.grants.Load() != 0 || endpoint.asks.Load() != 2 {
		t.Errorf("%d readings, %d refreshes, %d asks; want 3, none and 2", len(readings), endpoint.grants.Load(), endpoint.asks.Load())
	}
}

// measured is a usage source answering readings as they are.
type measured []agentrun.AccountUsage

func (m measured) Usage(context.Context) ([]agentrun.AccountUsage, error) { return m, nil }

var deskNow = time.Date(2026, 11, 23, 9, 30, 0, 0, time.UTC)

func deskReadings() measured {
	return measured{
		{Account: "fraser@acme.example", Status: "ok", Quota: domain.Quota{
			ReadAt: deskNow,
			Windows: []domain.QuotaWindow{
				{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.37, ResetsAt: deskNow.Add(92 * time.Minute)},
				{Name: "seven_day", Kind: domain.QuotaWeekly, Utilization: 0.5, ResetsAt: deskNow.Add(72 * time.Hour)},
			},
			Spend: domain.Spend{Used: 12, Limit: 100, Currency: "EUR"},
		}},
		{Account: "mara@acme.example", Status: "expired, and the active account is Claude Code's to refresh"},
	}
}

// What leaves the desk is one reading per measured account, and of it only
// the quota: the account, each window's use and reset, when and that the desk
// read it. An unmeasured account is not pushed, never as zero.
func TestTheDeskPushesQuotaAndNothingElse(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("quota-push", map[string]any{"kept": true})
	lines, failed, err := pushQuotas(t.Context(), f.worker, deskReadings())
	if err != nil || failed != 0 || len(lines) != 2 {
		t.Fatalf("push = %q, %d failed, %v", lines, failed, err)
	}
	calls := f.calls("quota-push")
	if len(calls) != 1 {
		t.Fatalf("%d posts, want one for the one measured account", len(calls))
	}
	var body map[string]string
	if err := json.Unmarshal(calls[0].body, &body); err != nil || len(body) != 1 {
		t.Fatalf("body %s: want only the reading, %v", calls[0].body, err)
	}
	var sent map[string]any
	if err := json.Unmarshal([]byte(body["reading"]), &sent); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{
		"account": "fraser@acme.example", "readAt": "2026-11-23T09:30:00Z", "source": "desk",
		"windows": []any{
			map[string]any{"name": "five_hour", "kind": "session", "utilization": 0.37, "resetsAt": "2026-11-23T11:02:00Z"},
			map[string]any{"name": "seven_day", "kind": "weekly", "utilization": 0.5, "resetsAt": "2026-11-26T09:30:00Z"},
		},
	}
	got, _ := json.Marshal(sent)
	wanted, _ := json.Marshal(want)
	if string(got) != string(wanted) {
		t.Errorf("sent %s\nwant %s", got, wanted)
	}
	if !strings.Contains(lines[1], "unmeasured, not pushed") {
		t.Errorf("the unmeasured account's line = %q", lines[1])
	}
}

// A worker not answering ends the tick with an error and nothing else; the
// next tick asks again and pushes.
func TestAnUnreachableWorkerFailsTheTickQuietlyAndTheNextRetries(t *testing.T) {
	f := newFakeWorker(t)
	f.answer("quota-push", map[string]any{"kept": true})
	down := mustWorker(t, "http://127.0.0.1:1", "")
	if _, _, err := pushQuotas(t.Context(), down, deskReadings()); err == nil {
		t.Fatal("a worker not answering pushed")
	}
	if _, failed, err := pushQuotas(t.Context(), f.worker, deskReadings()); err != nil || failed != 0 || len(f.calls("quota-push")) != 1 {
		t.Fatalf("the next tick = %d failed, %v, %d posts; want it pushed", failed, err, len(f.calls("quota-push")))
	}
}

// A worker refusing one reading fails that account alone.
func TestARefusedReadingFailsThatAccountAlone(t *testing.T) {
	f := newFakeWorker(t)
	f.refuse("quota-push", http.StatusBadRequest, "the reading is not a quota reading")
	lines, failed, err := pushQuotas(t.Context(), f.worker, deskReadings())
	if err != nil || failed != 1 || !strings.Contains(lines[0], "not pushed") {
		t.Fatalf("push = %q, %d failed, %v", lines, failed, err)
	}
}

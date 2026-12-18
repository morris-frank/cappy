package adapter_test

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

var usageNow = time.Date(2026, 10, 3, 16, 0, 0, 0, time.UTC)

// anthropic is the usage and token endpoints: usage answers the fixture named
// by the bearer token (testdata/claude-usage, captured from the real endpoint
// on 2026-10-03), and the token endpoint answers grant.
type anthropic struct {
	*httptest.Server
	grants atomic.Int32
	grant  func(w http.ResponseWriter, refresh string)
	// asks counts usage requests, and limited answers them 429 as the real
	// endpoint does a token polled too often.
	asks    atomic.Int32
	limited atomic.Bool
}

func newAnthropic(t *testing.T) *anthropic {
	t.Helper()
	a := &anthropic{}
	a.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/oauth/usage":
			a.asks.Add(1)
			if a.limited.Load() {
				http.Error(w, "{}", http.StatusTooManyRequests)
				return
			}
			if r.Header.Get("anthropic-beta") != "oauth-2025-04-20" {
				http.Error(w, "no beta", http.StatusBadRequest)
				return
			}
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			if strings.Contains(token, "no-profile-scope") {
				w.WriteHeader(http.StatusForbidden)
				_, _ = w.Write([]byte(`{"error":{"type":"permission_error","message":"OAuth token does not meet scope requirement user:profile","details":{"error_code":"oauth_scope_insufficient"}}}`))
				return
			}
			if token == "forbidden" {
				http.Error(w, "{}", http.StatusForbidden)
				return
			}
			body, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "claude-usage", token+".json"))
			if err != nil {
				http.Error(w, "unknown token", http.StatusUnauthorized)
				return
			}
			_, _ = w.Write(body)
		case "/v1/oauth/token":
			a.grants.Add(1)
			var req map[string]string
			_ = json.NewDecoder(r.Body).Decode(&req)
			if req["grant_type"] != "refresh_token" || req["client_id"] != adapter.ClaudeCodeClientID {
				http.Error(w, "bad grant", http.StatusBadRequest)
				return
			}
			a.grant(w, req["refresh_token"])
		}
	}))
	t.Cleanup(a.Close)
	return a
}

func (a *anthropic) source(profiles ...domain.Profile) *adapter.ClaudeUsage {
	return &adapter.ClaudeUsage{
		Profiles: profiles,
		Client:   a.Client(),
		UsageURL: a.URL + "/api/oauth/usage",
		TokenURL: a.URL + "/v1/oauth/token",
		LockWait: 300 * time.Millisecond,
		Now:      func() time.Time { return usageNow },
	}
}

// loggedIn writes a profile directory's .credentials.json as Claude Code does
// off macOS, beside a field cappy must carry through untouched.
func loggedIn(t *testing.T, account, access, refresh string, expires time.Time) domain.Profile {
	t.Helper()
	dir := filepath.Join(t.TempDir(), account)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	writeCredential(t, dir, access, refresh, expires)
	return domain.Profile{Dir: dir, Account: account + "@acme.example"}
}

func writeCredential(t *testing.T, dir, access, refresh string, expires time.Time) {
	t.Helper()
	body := `{"claudeAiOauth":{"accessToken":"` + access + `","refreshToken":"` + refresh +
		`","expiresAt":` + jsonInt(expires.UnixMilli()) + `,"scopes":["user:inference"],"subscriptionType":"team"},"mcpOAuth":{"kept":"as is"}}`
	if err := os.WriteFile(filepath.Join(dir, ".credentials.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

func jsonInt(n int64) string { b, _ := json.Marshal(n); return string(b) }

func readCredential(t *testing.T, dir string) map[string]map[string]any {
	t.Helper()
	body, err := os.ReadFile(filepath.Join(dir, ".credentials.json"))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func only(t *testing.T, src app.UsageSource) app.AccountUsage {
	t.Helper()
	usage, err := src.Usage(context.Background())
	if err != nil || len(usage) != 1 {
		t.Fatalf("Usage = %+v, %v; want one account", usage, err)
	}
	return usage[0]
}

func TestClaudeUsageReadsTheRealResponse(t *testing.T) {
	a := newAnthropic(t)
	u := only(t, a.source(loggedIn(t, "mara", "spend-capped", "r", usageNow.Add(time.Hour))))
	if u.Account != "mara@acme.example" || u.Status != "ok" || !u.Quota.ReadAt.Equal(usageNow) {
		t.Fatalf("usage = %+v, want an ok reading taken now", u)
	}
	w := u.Quota.Windows
	if len(w) != 3 || w[0].Name != "five_hour" || w[0].Utilization != 0.04 || w[1].Name != "seven_day" || w[1].Utilization != 0.14 {
		t.Fatalf("windows = %+v, want 5h 4%% and 7d 14%%", w)
	}
	if w[2].Name != "seven_day_fable" || w[2].Model != "Fable" || w[2].Kind != domain.QuotaWeekly {
		t.Fatalf("scoped = %+v, want the weekly Fable window", w[2])
	}
	if want := time.Date(2026, 10, 3, 18, 30, 0, 480452000, time.UTC); !w[0].ResetsAt.Equal(want) {
		t.Fatalf("5h resets %s, want %s", w[0].ResetsAt, want)
	}
	if s := u.Quota.Spend; s.Used != 100 || s.Limit != 100 || s.Currency != "EUR" || !s.Capped() {
		t.Fatalf("spend = %+v, want 100.00 of 100.00 EUR, capped", s)
	}
	room := only(t, a.source(loggedIn(t, "frank", "spend-room", "r", usageNow.Add(time.Hour))))
	if s := room.Quota.Spend; s.Used != 5.39 || s.Limit != 10 || s.Capped() {
		t.Fatalf("spend = %+v, want 5.39 of 10.00", s)
	}
	if a.grants.Load() != 0 {
		t.Fatal("a token that has not expired was refreshed")
	}
}

// Spend the endpoint does not state is unread, never zero spent.
func TestAbsentSpendIsUnread(t *testing.T) {
	var body map[string]any
	raw, _ := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "claude-usage", "spend-room.json"))
	_ = json.Unmarshal(raw, &body)
	body["extra_usage"] = nil
	q, err := adapter.ParseClaudeUsage(mustJSON(t, body))
	if err != nil || !q.Known() || q.Spend != (domain.Spend{}) {
		t.Fatalf("quota = %+v, %v; want windows and no spend", q, err)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// An expired login is refreshed under Claude Code's own locks, and the rotated
// refresh token is written back so the CLI is not logged out.
func TestAnExpiredLoginIsRefreshedAndWrittenBack(t *testing.T) {
	a := newAnthropic(t)
	a.grant = func(w http.ResponseWriter, refresh string) {
		if refresh != "r-old" {
			http.Error(w, `{"error":"invalid_grant"}`, http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"access_token":"spend-room","refresh_token":"r-new","expires_in":28800,"scope":"user:inference user:profile"}`))
	}
	p := loggedIn(t, "frank", "stale", "r-old", usageNow.Add(-time.Minute))
	u := only(t, a.source(p))
	if u.Status != "ok" || !u.Quota.Known() {
		t.Fatalf("usage = %+v, want a reading with the refreshed token", u)
	}
	got := readCredential(t, p.Dir)
	oauth := got["claudeAiOauth"]
	if oauth["accessToken"] != "spend-room" || oauth["refreshToken"] != "r-new" || oauth["subscriptionType"] != "team" {
		t.Fatalf("credential = %v, want the rotated tokens written back over the rest", oauth)
	}
	if exp := int64(oauth["expiresAt"].(float64)); exp != usageNow.Add(8*time.Hour).UnixMilli() {
		t.Fatalf("expiresAt = %d, want eight hours on", exp)
	}
	if got["mcpOAuth"]["kept"] != "as is" {
		t.Fatalf("credential = %v, want every other field carried through", got)
	}
	for _, lock := range []string{filepath.Join(p.Dir, ".oauth_refresh.lock"), p.Dir + ".lock"} {
		if _, err := os.Stat(lock); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s left behind: %v", lock, err)
		}
	}
}

// The login Claude Code has active is its own to refresh, never cappy's.
func TestTheActiveLoginIsNeverRefreshed(t *testing.T) {
	a := newAnthropic(t)
	p := loggedIn(t, "mara", "stale", "r", usageNow.Add(-time.Minute))
	src := a.source(p)
	src.ActiveDir = p.Dir + string(filepath.Separator)
	u := only(t, src)
	if a.grants.Load() != 0 || u.Status != "expired, and the active account is Claude Code's to refresh" {
		t.Fatalf("usage = %+v after %d grants, want unmeasured and no refresh", u, a.grants.Load())
	}
}

// The active login's account under another profile directory is a login of
// its own, with its own keychain item and refresh token: refreshing it signs
// nobody out, so it is measured like any other.
func TestTheActiveAccountUnderAnotherDirectoryIsRefreshed(t *testing.T) {
	a := newAnthropic(t)
	a.grant = func(w http.ResponseWriter, _ string) {
		_, _ = w.Write([]byte(`{"access_token":"spend-room","refresh_token":"r-new","expires_in":28800}`))
	}
	p := loggedIn(t, "mara", "stale", "r", usageNow.Add(-time.Minute))
	src := a.source(p)
	src.ActiveDir = t.TempDir()
	if u := only(t, src); a.grants.Load() != 1 || u.Status != "ok" {
		t.Fatalf("usage = %+v after %d grants, want one refresh and a reading", u, a.grants.Load())
	}
}

// invalid_grant is a dead login: unmeasured with a reason, and never asked again
// until somebody logs in afresh.
func TestARefusedGrantQuarantinesTheLogin(t *testing.T) {
	a := newAnthropic(t)
	a.grant = func(w http.ResponseWriter, _ string) {
		http.Error(w, `{"error":"invalid_grant","error_description":"refresh token revoked"}`, http.StatusBadRequest)
	}
	p := loggedIn(t, "fraser", "stale", "r-dead", usageNow.Add(-time.Minute))
	src := a.source(p)
	for range 2 {
		u := only(t, src)
		if u.Status != "the login is dead (invalid_grant): log in again" {
			t.Fatalf("usage = %+v, want a dead login", u)
		}
	}
	if a.grants.Load() != 1 {
		t.Fatalf("grants = %d, want one: a dead login is quarantined", a.grants.Load())
	}
	writeCredential(t, p.Dir, "stale", "r-fresh-login", usageNow.Add(-time.Minute))
	_, _ = src.Usage(context.Background())
	if a.grants.Load() != 2 {
		t.Fatal("a new login was not tried")
	}
}

// A login past its refreshTokenExpiresAt, or one Claude Code has emptied, is
// ended: said so with when or why, and no refresh is sent (worker, 2026-11-23).
func TestAnEndedLoginSaysSoWithoutARefresh(t *testing.T) {
	a := newAnthropic(t)
	p := loggedIn(t, "kim", "stale", "r", usageNow.Add(-time.Hour))
	end := jsonInt(usageNow.Add(-time.Minute).UnixMilli())
	body := `{"claudeAiOauth":{"accessToken":"stale","refreshToken":"r","expiresAt":1,"refreshTokenExpiresAt":` + end + `}}`
	if err := os.WriteFile(filepath.Join(p.Dir, ".credentials.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	want := "the login ended " + usageNow.Add(-time.Minute).UTC().Format("2 Jan 15:04 MST") + ": log in again"
	if u := only(t, a.source(p)); u.Status != want || a.grants.Load() != 0 {
		t.Fatalf("usage = %+v after %d grants, want %q and none", u, a.grants.Load(), want)
	}
	body = `{"claudeAiOauth":{"accessToken":"","refreshToken":"","expiresAt":0,"loginEnded":"time_limit"}}`
	if err := os.WriteFile(filepath.Join(p.Dir, ".credentials.json"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := only(t, a.source(p)); u.Status != "the login ended (time_limit): log in again" {
		t.Fatalf("usage = %+v, want the ended login", u)
	}
}

// A profile's setup-token is asked with, and its expired login neither read
// nor refreshed; one that is not a token is unmeasured in words.
func TestAProfilesSetupTokenIsAskedWith(t *testing.T) {
	a := newAnthropic(t)
	p := loggedIn(t, "kim", "stale", "r", usageNow.Add(-time.Hour))
	if err := os.WriteFile(filepath.Join(p.Dir, adapter.ProfileTokenFile), []byte("sk-ant-oat01-spend-room-with-twenty-chars\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := a.source(p)
	_ = only(t, src)
	if a.grants.Load() != 0 || a.asks.Load() != 1 {
		t.Fatalf("grants = %d, asks = %d; want the token asked with and no refresh", a.grants.Load(), a.asks.Load())
	}
	if err := os.WriteFile(filepath.Join(p.Dir, adapter.ProfileTokenFile), []byte("not a token"), 0o600); err != nil {
		t.Fatal(err)
	}
	if u := only(t, src); u.Status != "the stored setup-token is unreadable: log in again" {
		t.Fatalf("usage = %+v, want the bad token named", u)
	}
}

// A live holder's lock is waited on and never stolen; a stale one is taken.
func TestARefreshWaitsOnClaudeCodesLock(t *testing.T) {
	a := newAnthropic(t)
	a.grant = func(w http.ResponseWriter, _ string) {
		_, _ = w.Write([]byte(`{"access_token":"spend-room","expires_in":28800}`))
	}
	p := loggedIn(t, "frank", "stale", "r", usageNow.Add(-time.Minute))
	held := filepath.Join(p.Dir, ".oauth_refresh.lock")
	if err := os.Mkdir(held, 0o700); err != nil {
		t.Fatal(err)
	}
	u := only(t, a.source(p))
	if a.grants.Load() != 0 || u.Status != "the login is being refreshed by Claude Code" {
		t.Fatalf("usage = %+v, want a wait that gives up without refreshing", u)
	}
	if _, err := os.Stat(held); err != nil {
		t.Fatal("a live holder's lock was removed")
	}
	old := time.Now().Add(-2 * time.Minute)
	if err := os.Chtimes(held, old, old); err != nil {
		t.Fatal(err)
	}
	if u := only(t, a.source(p)); u.Status != "ok" || a.grants.Load() != 1 {
		t.Fatalf("usage = %+v, want a stale lock taken over and the login refreshed", u)
	}
}

type keychain struct {
	value string
	err   error
	wrote string
}

func (k *keychain) Read(context.Context, string) (string, bool, error) {
	return k.value, k.value != "", k.err
}

func (k *keychain) Write(_ context.Context, _, value string) error {
	k.wrote = value
	return nil
}

// A keychain that will not answer is unmeasured, said in words, and a profile
// with nothing stored anywhere says that.
func TestAnUnreadableKeychainIsUnmeasured(t *testing.T) {
	a := newAnthropic(t)
	src := a.source(domain.Profile{Dir: t.TempDir(), Account: "a@x"})
	src.Keychain = &keychain{err: errors.New("security: timed out")}
	if u := only(t, src); u.Status != "the keychain did not answer" {
		t.Fatalf("usage = %+v", u)
	}
	src.Keychain = &keychain{}
	if u := only(t, src); u.Status != "no login stored" {
		t.Fatalf("usage = %+v", u)
	}
}

// A login read from the keychain is written back to the keychain.
func TestAKeychainLoginIsWrittenBackThere(t *testing.T) {
	a := newAnthropic(t)
	a.grant = func(w http.ResponseWriter, _ string) {
		_, _ = w.Write([]byte(`{"access_token":"spend-room","refresh_token":"r-new","expires_in":28800}`))
	}
	kc := &keychain{value: `{"claudeAiOauth":{"accessToken":"stale","refreshToken":"r","expiresAt":1}}`}
	src := a.source(domain.Profile{Dir: t.TempDir(), Account: "a@x"})
	src.Keychain = kc
	if u := only(t, src); u.Status != "ok" || !strings.Contains(kc.wrote, `"r-new"`) {
		t.Fatalf("usage = %+v, wrote %q", u, kc.wrote)
	}
}

func TestARefusedUsageReadSaysSo(t *testing.T) {
	a := newAnthropic(t)
	if u := only(t, a.source(loggedIn(t, "milo", "forbidden", "r", usageNow.Add(time.Hour)))); u.Status != "usage refused: HTTP 403" {
		t.Fatalf("usage = %+v", u)
	}
}

type storedTokens []app.OwnerToken

func (s storedTokens) OwnerTokens(context.Context) ([]app.OwnerToken, error) { return s, nil }

// A stored token is asked with as it is, never refreshed: read where the
// endpoint answers it, unmeasured in words where it refuses its scope.
func TestAStoredTokenIsAskedWithAndARefusalSaysSo(t *testing.T) {
	a := newAnthropic(t)
	src := a.source()
	src.Owners = storedTokens{{Owner: "mara@acme.example", Token: "spend-capped"}, {Owner: "ada@acme.example", Token: "forbidden"}}
	usage, err := src.Usage(context.Background())
	if err != nil || len(usage) != 2 {
		t.Fatalf("Usage = %+v, %v; want both owners", usage, err)
	}
	if u := usage[0]; u.Account != "mara@acme.example" || u.Status != "ok" || !u.Quota.Known() {
		t.Errorf("mara = %+v, want a reading", u)
	}
	if u := usage[1]; u.Status != "stored token: usage refused: HTTP 403" || u.Quota.Known() {
		t.Errorf("ada = %+v, want unmeasured in words", u)
	}
	if a.grants.Load() != 0 {
		t.Error("a stored token was refreshed")
	}
}

// Claude Code keys a profile's keychain item by its directory: the first
// eight hex of its SHA-256, measured against a real profile's item on
// 2026-10-03 and pinned here under a fictional home.
func TestTheKeychainServiceIsClaudeCodes(t *testing.T) {
	if got := adapter.KeychainService("/Users/operator/.claude-profiles/frank"); got != "Claude Code-credentials-aeabdc95" {
		t.Fatalf("service = %q", got)
	}
}

func TestClaudeProfileReadsTheAccount(t *testing.T) {
	got, err := adapter.ClaudeProfile{}.Account(context.Background(), profile("fraser"))
	if err != nil || got != "fraser@acme.example" {
		t.Fatalf("Account = %q, %v", got, err)
	}
	if got, err := (adapter.ClaudeProfile{}).Account(context.Background(), profile("fresh")); err != nil || got != "" {
		t.Fatalf("a profile nobody logged in to = %q, %v; want no account", got, err)
	}
	if got, err := (adapter.ClaudeProfile{}).Account(context.Background(), t.TempDir()); err != nil || got != "" {
		t.Fatalf("a directory with no .claude.json = %q, %v; want no account", got, err)
	}
}

func profile(name string) string {
	return filepath.Join("..", "..", "..", "testdata", "claude-profile", name)
}

// The usage endpoint answers a token polled too often 429, and every launch,
// refill and board asks: a reading under a minute old is not asked again, and
// a refused ask keeps the last reading, its age its own, past its resets too,
// where Quota.AsOf draws each window empty.
func TestAReadingIsReusedAndOutlivesARateLimit(t *testing.T) {
	a := newAnthropic(t)
	cache := t.TempDir()
	now := usageNow
	src := func() *adapter.ClaudeUsage {
		s := a.source(loggedIn(t, "mara", "spend-capped", "r", usageNow.Add(30*24*time.Hour)))
		s.Cache, s.Now = cache, func() time.Time { return now }
		return s
	}
	first := only(t, src())
	now = now.Add(30 * time.Second)
	if again := only(t, src()); a.asks.Load() != 1 || !again.Quota.ReadAt.Equal(first.Quota.ReadAt) {
		t.Fatalf("asks = %d, reading %+v: a reading 30s old was asked again", a.asks.Load(), again)
	}
	a.limited.Store(true)
	now = usageNow.Add(10 * time.Minute)
	if kept := only(t, src()); kept.Status != "ok" || !kept.Quota.ReadAt.Equal(usageNow) || len(kept.Quota.Windows) != 3 {
		t.Fatalf("limited = %+v, want the last reading, taken at %s", kept, usageNow)
	}
	now = usageNow.Add(3 * time.Hour)
	if kept := only(t, src()); kept.Status != "ok" || !kept.Quota.ReadAt.Equal(usageNow) {
		t.Fatalf("limited past MaxReadingAge, before the weekly reset = %+v, want the last reading", kept)
	}
	now = time.Date(2026, 10, 9, 12, 0, 0, 0, time.UTC)
	if kept := only(t, src()); kept.Status != "ok" || !kept.Quota.ReadAt.Equal(usageNow) {
		t.Fatalf("limited past every reset = %+v, want the last reading, which AsOf draws empty", kept)
	}
}

// writeDesk puts a reading a desk pushed into the cache, as the worker's
// endpoint does.
func writeDesk(t *testing.T, cache, account string, q domain.Quota) {
	t.Helper()
	q.Source = domain.SourceDesk
	if err := os.WriteFile(filepath.Join(cache, account+".json"), mustJSON(t, q), 0o600); err != nil {
		t.Fatal(err)
	}
}

func deskReading(readAt time.Time) domain.Quota {
	return domain.Quota{ReadAt: readAt, Windows: []domain.QuotaWindow{
		{Name: "five_hour", Kind: domain.QuotaSession, Utilization: 0.2, ResetsAt: readAt.Add(2 * time.Hour)},
		{Name: "seven_day", Kind: domain.QuotaWeekly, Utilization: 0.6, ResetsAt: readAt.Add(72 * time.Hour)},
	}}
}

// A setup-token lacks the user:profile scope, which the endpoint refuses 403
// oauth_scope_insufficient for good: that token is never asked again, and the
// account shows the desk's reading where one holds.
func TestATokenThatCannotReadUsageIsAskedOnce(t *testing.T) {
	a := newAnthropic(t)
	cache := t.TempDir()
	p := loggedIn(t, "kim", "unused", "r", usageNow.Add(time.Hour))
	if err := os.WriteFile(filepath.Join(p.Dir, adapter.ProfileTokenFile), []byte("sk-ant-oat01-no-profile-scope-twenty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := a.source(p)
	src.Cache = cache
	if u := only(t, src); u.Status != "this token cannot read usage (setup-token)" || u.Quota.Known() {
		t.Fatalf("usage = %+v, want the scope named and no reading", u)
	}
	writeDesk(t, cache, "kim@acme.example", deskReading(usageNow.Add(-2*time.Hour)))
	u := only(t, src)
	if a.asks.Load() != 1 {
		t.Fatalf("asks = %d, want the refused token never asked again", a.asks.Load())
	}
	if u.Status != "ok" || u.Quota.Source != domain.SourceDesk || !u.Quota.ReadAt.Equal(usageNow.Add(-2*time.Hour)) {
		t.Fatalf("usage = %+v, want the desk's reading", u)
	}
}

// The refusal outlives the process: every cappy-worker command builds its own
// ClaudeUsage, and a second over the same Cache does not ask with the refused
// token again, while a new setup-token is asked. The Cache keeps the token's
// fingerprint, never the token.
func TestATokenThatCannotReadUsageIsAskedOnceAcrossProcesses(t *testing.T) {
	a := newAnthropic(t)
	cache := t.TempDir()
	p := loggedIn(t, "kim", "unused", "r", usageNow.Add(time.Hour))
	token := filepath.Join(p.Dir, adapter.ProfileTokenFile)
	if err := os.WriteFile(token, []byte("sk-ant-oat01-no-profile-scope-twenty\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		src := a.source(p)
		src.Cache = cache
		if u := only(t, src); u.Status != "this token cannot read usage (setup-token)" {
			t.Fatalf("usage = %+v, want the scope named", u)
		}
	}
	if a.asks.Load() != 1 {
		t.Fatalf("asks = %d over two processes, want one", a.asks.Load())
	}
	err := filepath.WalkDir(cache, func(path string, d fs.DirEntry, err error) error {
		if b, _ := os.ReadFile(path); err == nil && !d.IsDir() && (strings.Contains(path, "no-profile-scope") || strings.Contains(string(b), "no-profile-scope")) {
			t.Errorf("%s holds the token", path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(token, []byte("sk-ant-oat01-no-profile-scope-other\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	src := a.source(p)
	src.Cache = cache
	only(t, src)
	if a.asks.Load() != 2 {
		t.Fatalf("asks = %d, want a new token asked", a.asks.Load())
	}
}

// A desk reading newer than this process's own last one answers a refused ask.
func TestANewerDeskReadingAnswersARefusedAsk(t *testing.T) {
	a := newAnthropic(t)
	cache := t.TempDir()
	src := a.source(loggedIn(t, "milo", "forbidden", "r", usageNow.Add(time.Hour)))
	src.Cache = cache
	writeDesk(t, cache, "milo@acme.example", deskReading(usageNow.Add(-30*time.Minute)))
	if u := only(t, src); u.Status != "ok" || u.Quota.Source != domain.SourceDesk {
		t.Fatalf("usage = %+v, want the desk's reading", u)
	}
}

// Claude Code keeps its item under $USER, so that is the account read and
// written back, in Claude Code's own form (platform/keychain's
// WriteAsClaudeCode).
func TestTheKeychainAccountIsClaudeCodesUser(t *testing.T) {
	t.Setenv("USER", "operator")

	got := adapter.KeychainItem("Claude Code-credentials-aeabdc95")
	if got.Service != "Claude Code-credentials-aeabdc95" || got.Account != "operator" {
		t.Errorf("KeychainItem() = %#v, want the service under account operator", got)
	}
}

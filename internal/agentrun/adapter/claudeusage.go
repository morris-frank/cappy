package adapter

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/keychain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// ClaudeUsage implements app.UsageSource in process: for each profile it reads
// the login Claude Code stored, refreshes it only when it has expired, and asks
// the usage endpoint what the account has left. The reversal that made this
// cappy's to do is app's rotation.go. A refreshed token is written back where
// Claude Code keeps it, the keychain or <dir>/.credentials.json; an
// invalid_grant quarantines that refresh token; a keychain that does not
// answer leaves the login unmeasured, never waited on.
//
// The reference it reimplements is claude-swap 0.24.1: oauth.py (the refresh
// grant, invalid_grant as a dead lineage, the usage request and its parse),
// claude_locks.py (Claude Code's proper-lockfile locks) and switcher.py (never
// refreshing the account Claude Code has active). Where this differs it is
// narrower: no 401-then-refresh retry, and a transient refresh failure is
// unmeasured rather than tried with the expired token.
type ClaudeUsage struct {
	// Profiles are the directories to measure; the first naming an account is
	// the one read, as it is the one a launch runs under.
	Profiles []domain.Profile
	// Owners are the people's stored setup-tokens, each asked with as it is
	// and never refreshed, after the profiles; nil holds none. A token whose
	// scope the endpoint refuses is unmeasured in its words, never zero.
	Owners app.OwnerTokens
	// ActiveDir is the profile directory Claude Code has active here
	// (CLAUDE_CONFIG_DIR, else the default one), whose login is the CLI's to
	// refresh and never cappy's. A directory and not an account: the same
	// account logged in under another directory is a login of its own, with
	// its own keychain item and refresh token.
	ActiveDir string
	// Keychain is where macOS Claude Code keeps a login, nil where it keeps
	// only <dir>/.credentials.json. A login not in the keychain is read from
	// that file, as Claude Code does.
	Keychain Keychain
	// Client is the HTTP client, httpx's when nil.
	Client *http.Client
	// UsageURL and TokenURL are Anthropic's when empty.
	UsageURL, TokenURL string
	// LockWait bounds the wait on each of Claude Code's locks, claudeLockWait
	// when zero.
	LockWait time.Duration
	// Cache is the directory each account's last reading is kept in, shared
	// by every cappy-worker process; empty asks every time and keeps nothing.
	Cache string
	// Now is the reading's clock, time.Now when nil.
	Now func() time.Time

	// recording serialises Record's read and replace.
	recording sync.Mutex
	mu        sync.Mutex
	// dead is each directory's refused refresh token, by fingerprint: the
	// quarantine, lifted by a new login rather than by time.
	dead map[string]string
	// noScope is each token fingerprint refused errNoUsageScope, never asked
	// again; unscoped() keeps it in the Cache for every later process.
	noScope map[string]bool
}

// ClaudeCodeClientID is Claude Code's own OAuth client: a refresh is Claude
// Code's grant, made on its behalf, and only its client may make it.
const ClaudeCodeClientID = "9d1c250a-e61b-44d9-88ed-5944d1962f5e"

const (
	claudeUsageURL = "https://api.anthropic.com/api/oauth/usage"
	claudeTokenURL = "https://platform.claude.com/v1/oauth/token"
	// claudeBeta is the header the usage endpoint answers an OAuth token on.
	claudeBeta = "oauth-2025-04-20"
	// claudeExpiryMargin treats a token about to expire as expired, so a
	// reading is never taken on one that dies mid-request.
	claudeExpiryMargin = 5 * time.Minute
	// claudeLockStale is Claude Code's own: a credential lock younger than a
	// minute belongs to a live holder and is never taken over.
	claudeLockStale = 60 * time.Second
	claudeLockTouch = 3 * time.Second
	claudeLockWait  = 9 * time.Second
	// claudeRequestTimeout bounds each exchange, well inside the lock's
	// staleness, since the refresh runs under it as Claude Code's does.
	claudeRequestTimeout = 10 * time.Second
)

func (c *ClaudeUsage) Usage(ctx context.Context) ([]app.AccountUsage, error) {
	seen := map[string]bool{}
	var out []app.AccountUsage
	read := func(account, prefix string, measure func() (domain.Quota, error)) {
		key := strings.ToLower(account)
		if seen[key] {
			return
		}
		seen[key] = true
		u := app.AccountUsage{Account: account, Status: "ok"}
		var err error
		if u.Quota, err = c.cached(account, measure); err != nil {
			u.Status = prefix + err.Error()
		}
		out = append(out, u)
	}
	for _, p := range c.Profiles {
		if p.Account != "" && p.Unread == "" {
			read(p.Account, "", func() (domain.Quota, error) { return c.measure(ctx, p) })
		}
	}
	if c.Owners == nil {
		return out, nil
	}
	owners, err := c.Owners.OwnerTokens(ctx)
	if err != nil {
		return out, nil
	}
	for _, t := range owners {
		read(t.Owner, "stored token: ", func() (domain.Quota, error) { return c.ask(ctx, string(t.Token)) })
	}
	return out, nil
}

// measure is one profile's reading, or why there is none in words a phone's
// line holds.
func (c *ClaudeUsage) measure(ctx context.Context, p domain.Profile) (domain.Quota, error) {
	if token, err := (ClaudeProfile{}).Token(ctx, p.Dir); err != nil {
		return domain.Quota{}, errors.New("the stored setup-token is unreadable: log in again")
	} else if token != "" {
		return c.ask(ctx, string(token))
	}
	cred, err := c.read(ctx, p.Dir)
	if err != nil {
		return domain.Quota{}, err
	}
	if cred.expired(c.now()) {
		if c.ActiveDir != "" && filepath.Clean(p.Dir) == filepath.Clean(c.ActiveDir) {
			return domain.Quota{}, errors.New("expired, and the active account is Claude Code's to refresh")
		}
		if cred, err = c.refresh(ctx, p.Dir); err != nil {
			return domain.Quota{}, err
		}
	}
	return c.ask(ctx, cred.oauth.AccessToken)
}

// claudeUsageReuse is how long a reading answers instead of a new ask. The
// endpoint answers a token polled too often 429 (measured 2026-10-04, with
// every launch, refill and board asking), and a minute is well inside
// MaxReadingAge.
const claudeUsageReuse = time.Minute

// cached is measure behind the Cache: an own reading under claudeUsageReuse
// old is answered without asking, and a refused ask falls back to the last
// reading — this process's or one a desk pushed, whichever was written last —
// its ReadAt and Source its own, while Quota.AsOf still holds it.
func (c *ClaudeUsage) cached(account string, measure func() (domain.Quota, error)) (domain.Quota, error) {
	if c.Cache == "" {
		return measure()
	}
	path := filepath.Join(c.Cache, strings.ToLower(account)+".json")
	var last domain.Quota
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &last) == nil && last.Known() {
		if last.Source == "" && c.now().Sub(last.ReadAt) < claudeUsageReuse {
			return last, nil
		}
	}
	q, err := measure()
	if err != nil {
		if _, holds := last.AsOf(c.now()); holds {
			return last, nil
		}
		return q, err
	}
	if b, err := json.Marshal(q); err == nil && os.MkdirAll(c.Cache, 0o700) == nil {
		_ = atomicfile.Replace(path, b, 0o600)
	}
	return q, nil
}

// Record keeps a reading taken elsewhere (q.Source says where) as account's
// last in the Cache, where cached() finds it, unless the reading kept there is
// as new or newer: an older push never replaces a newer reading, whoever took
// either. It answers whether q was kept. Pushes are serialised here; a
// measurement cached() writes meanwhile is newer by construction, and the
// next ask replaces a push that slipped past it.
func (c *ClaudeUsage) Record(account string, q domain.Quota) (bool, error) {
	if c.Cache == "" {
		return false, errors.New("no usage cache to keep a reading in")
	}
	if !q.Known() || account == "" || strings.ContainsAny(account, `/\`) {
		return false, fmt.Errorf("no reading of %q to keep", account)
	}
	c.recording.Lock()
	defer c.recording.Unlock()
	path := filepath.Join(c.Cache, strings.ToLower(account)+".json")
	var last domain.Quota
	if b, err := os.ReadFile(path); err == nil && json.Unmarshal(b, &last) == nil && !last.ReadAt.Before(q.ReadAt) {
		return false, nil
	}
	b, err := json.Marshal(q)
	if err != nil {
		return false, err
	}
	if err := os.MkdirAll(c.Cache, 0o700); err != nil {
		return false, err
	}
	return true, atomicfile.Replace(path, b, 0o600)
}

// credential is a stored login: the whole document, kept so a write-back
// carries every field cappy does not read, and where it came from.
type credential struct {
	doc      map[string]json.RawMessage
	oauth    claudeOAuth
	keychain bool
}

type claudeOAuth struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    int64  `json:"expiresAt"`
	// RefreshTokenExpiresAt is when the login itself ends: past it a refresh
	// is refused invalid_grant, so none is sent. LoginEnded is Claude Code's
	// word for a login it has already emptied, such as "time_limit".
	RefreshTokenExpiresAt int64  `json:"refreshTokenExpiresAt"`
	LoginEnded            string `json:"loginEnded"`
}

func (c credential) expired(now time.Time) bool {
	return c.oauth.ExpiresAt != 0 && !now.Add(claudeExpiryMargin).Before(time.UnixMilli(c.oauth.ExpiresAt))
}

func (c *ClaudeUsage) read(ctx context.Context, dir string) (credential, error) {
	var cred credential
	var body []byte
	if c.Keychain != nil {
		value, found, err := c.Keychain.Read(ctx, KeychainService(dir))
		if err != nil {
			return cred, errors.New("the keychain did not answer")
		}
		body, cred.keychain = []byte(value), found
	}
	if !cred.keychain {
		var err error
		body, err = os.ReadFile(filepath.Join(dir, ".credentials.json"))
		if errors.Is(err, fs.ErrNotExist) {
			return cred, errors.New("no login stored")
		}
		if err != nil {
			return cred, errors.New("the login file is unreadable")
		}
	}
	if json.Unmarshal(body, &cred.doc) != nil || json.Unmarshal(cred.doc["claudeAiOauth"], &cred.oauth) != nil {
		return cred, errors.New("the stored login holds no token")
	}
	if cred.oauth.LoginEnded != "" {
		return cred, fmt.Errorf("the login ended (%s): log in again", cred.oauth.LoginEnded)
	}
	if cred.oauth.AccessToken == "" {
		return cred, errors.New("the stored login holds no token")
	}
	return cred, nil
}

// refresh rotates dir's login under Claude Code's two credential locks, in its
// order, re-reading it there: a CLI that refreshed while this waited has
// already written a live token, and refreshing its successor would only
// rotate the lineage again.
func (c *ClaudeUsage) refresh(ctx context.Context, dir string) (credential, error) {
	for _, lock := range []string{filepath.Join(dir, ".oauth_refresh.lock"), dir + ".lock"} {
		release, err := holdLock(ctx, lock, c.lockWait())
		if err != nil {
			return credential{}, err
		}
		defer release()
	}
	cred, err := c.read(ctx, dir)
	if err != nil || !cred.expired(c.now()) {
		return cred, err
	}
	fp := fingerprint(cred.oauth.RefreshToken)
	if c.quarantined(dir, fp) {
		return cred, errDeadLogin
	}
	if cred.oauth.RefreshToken == "" {
		return cred, errors.New("expired, with no refresh token")
	}
	if end := cred.oauth.RefreshTokenExpiresAt; end != 0 && !c.now().Before(time.UnixMilli(end)) {
		return cred, fmt.Errorf("the login ended %s: log in again", time.UnixMilli(end).UTC().Format("2 Jan 15:04 MST"))
	}
	grant, err := c.grant(ctx, cred.oauth.RefreshToken)
	if errors.Is(err, errDeadLogin) {
		c.quarantine(dir, fp)
	}
	if err != nil {
		return cred, err
	}
	if err := c.write(ctx, dir, cred, grant); err != nil {
		// The old refresh token is spent, so the CLI is now logged out here:
		// that is the operator's to know, not a reading's to hide.
		return cred, fmt.Errorf("refreshed but not saved, log in again: %w", err)
	}
	cred.oauth.AccessToken = grant.AccessToken
	return cred, nil
}

var errDeadLogin = errors.New("the login is dead (invalid_grant): log in again")

type tokenGrant struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int64  `json:"expires_in"`
	Scope        string `json:"scope"`
}

func (c *ClaudeUsage) grant(ctx context.Context, refresh string) (tokenGrant, error) {
	var grant tokenGrant
	body, _ := json.Marshal(map[string]string{"grant_type": "refresh_token", "refresh_token": refresh, "client_id": ClaudeCodeClientID})
	status, answer, err := c.exchange(ctx, http.MethodPost, or(c.TokenURL, claudeTokenURL), bytes.NewReader(body), 1<<16,
		"Content-Type", "application/json")
	if err != nil {
		return grant, errors.New("refresh failed: the token endpoint did not answer")
	}
	switch {
	// Dead only when the server itself refused the grant, as oauth.py has it:
	// a misread transient costs a retry, a misread dead login a quarantine.
	case (status == 400 || status == 401 || status == 403) &&
		(bytes.Contains(answer, []byte("invalid_grant")) || bytes.Contains(answer, []byte("invalid_client"))):
		return grant, errDeadLogin
	case status != http.StatusOK:
		return grant, fmt.Errorf("refresh failed: HTTP %d", status)
	}
	if json.Unmarshal(answer, &grant) != nil || grant.AccessToken == "" || grant.ExpiresIn <= 0 {
		return grant, errors.New("refresh failed: the token endpoint answered no token")
	}
	return grant, nil
}

// write puts the rotated login back where it was read, changing only what the
// grant stated.
func (c *ClaudeUsage) write(ctx context.Context, dir string, cred credential, grant tokenGrant) error {
	var oauth map[string]json.RawMessage
	if err := json.Unmarshal(cred.doc["claudeAiOauth"], &oauth); err != nil {
		return err
	}
	set := func(key string, v any) { oauth[key], _ = json.Marshal(v) }
	set("accessToken", grant.AccessToken)
	set("expiresAt", c.now().Add(time.Duration(grant.ExpiresIn)*time.Second).UnixMilli())
	if grant.RefreshToken != "" {
		set("refreshToken", grant.RefreshToken)
	}
	if grant.Scope != "" {
		set("scopes", strings.Fields(grant.Scope))
	}
	cred.doc["claudeAiOauth"], _ = json.Marshal(oauth)
	body, err := json.Marshal(cred.doc)
	if err != nil {
		return err
	}
	if cred.keychain {
		return c.Keychain.Write(ctx, KeychainService(dir), string(body))
	}
	return atomicfile.Replace(filepath.Join(dir, ".credentials.json"), body, 0o600)
}

// errNoUsageScope is a token the endpoint refused oauth_scope_insufficient: a
// setup-token, minted without user:profile, which no retry will change.
var errNoUsageScope = errors.New("this token cannot read usage (setup-token)")

func (c *ClaudeUsage) ask(ctx context.Context, token string) (domain.Quota, error) {
	fp := fingerprint(token)
	if c.unscoped(fp, false) {
		return domain.Quota{}, errNoUsageScope
	}
	status, body, err := c.exchange(ctx, http.MethodGet, or(c.UsageURL, claudeUsageURL), nil, 1<<20,
		"Authorization", "Bearer "+token, "anthropic-beta", claudeBeta)
	if err != nil {
		return domain.Quota{}, errors.New("the usage endpoint did not answer")
	}
	if status == http.StatusForbidden && bytes.Contains(body, []byte("oauth_scope_insufficient")) {
		c.unscoped(fp, true)
		return domain.Quota{}, errNoUsageScope
	}
	if status != http.StatusOK {
		return domain.Quota{}, fmt.Errorf("usage refused: HTTP %d", status)
	}
	q, err := ParseClaudeUsage(body)
	if err != nil {
		return domain.Quota{}, errors.New("the usage answer is unreadable")
	}
	q.ReadAt = c.now()
	return q, nil
}

// exchange is one request to an endpoint, bounded by claudeRequestTimeout,
// header its key and value pairs: the status and at most limit bytes of the
// answer, or an error where the endpoint did not answer.
func (c *ClaudeUsage) exchange(ctx context.Context, method, url string, body io.Reader, limit int64, header ...string) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, claudeRequestTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return 0, nil, err
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp, err := c.client().Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	answer, err := io.ReadAll(io.LimitReader(resp.Body, limit))
	return resp.StatusCode, answer, err
}

type usageWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}

type claudeUsageBody struct {
	FiveHour   *usageWindow `json:"five_hour"`
	SevenDay   *usageWindow `json:"seven_day"`
	ExtraUsage *struct {
		IsEnabled     bool     `json:"is_enabled"`
		MonthlyLimit  *float64 `json:"monthly_limit"`
		UsedCredits   *float64 `json:"used_credits"`
		Currency      string   `json:"currency"`
		DecimalPlaces *int     `json:"decimal_places"`
	} `json:"extra_usage"`
	Limits []struct {
		Kind     string   `json:"kind"`
		Percent  *float64 `json:"percent"`
		ResetsAt string   `json:"resets_at"`
		Scope    *struct {
			Model *struct {
				DisplayName string `json:"display_name"`
			} `json:"model"`
		} `json:"scope"`
	} `json:"limits"`
}

// ParseClaudeUsage reads the usage endpoint's answer (testdata/claude-usage):
// the 5-hour and 7-day windows, each per-model weekly limit, and the spend
// where it is enabled and both its figures are stated — otherwise unread,
// never zero.
func ParseClaudeUsage(body []byte) (domain.Quota, error) {
	var b claudeUsageBody
	if err := json.Unmarshal(body, &b); err != nil {
		return domain.Quota{}, err
	}
	var q domain.Quota
	window := func(name string, kind domain.QuotaWindowKind, model string, pct *float64, resets string) {
		if pct == nil {
			return
		}
		reset, _ := time.Parse(time.RFC3339Nano, resets)
		q.Windows = append(q.Windows, domain.QuotaWindow{Name: name, Kind: kind, Model: model, Utilization: *pct / 100, ResetsAt: reset.UTC()})
	}
	if w := b.FiveHour; w != nil {
		window("five_hour", domain.QuotaSession, "", w.Utilization, w.ResetsAt)
	}
	if w := b.SevenDay; w != nil {
		window("seven_day", domain.QuotaWeekly, "", w.Utilization, w.ResetsAt)
	}
	for _, l := range b.Limits {
		if l.Kind == "weekly_scoped" && l.Scope != nil && l.Scope.Model != nil && l.Scope.Model.DisplayName != "" {
			name := l.Scope.Model.DisplayName
			window("seven_day_"+strings.ToLower(name), domain.QuotaWeekly, name, l.Percent, l.ResetsAt)
		}
	}
	if e := b.ExtraUsage; e != nil && e.IsEnabled && e.MonthlyLimit != nil && e.UsedCredits != nil {
		places := 2
		if e.DecimalPlaces != nil {
			places = *e.DecimalPlaces
		}
		unit := math.Pow10(places)
		q.Spend = domain.Spend{Used: *e.UsedCredits / unit, Limit: *e.MonthlyLimit / unit, Currency: e.Currency}
	}
	return q, nil
}

func (c *ClaudeUsage) quarantined(dir, print string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.dead[dir] == print
}

func (c *ClaudeUsage) quarantine(dir, print string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.dead == nil {
		c.dead = map[string]string{}
	}
	c.dead[dir] = print
}

// unscoped is whether the token fingerprinted print was refused its scope,
// marking it so first where mark. The mark is kept in the Cache too, as an
// empty file named by the fingerprint, so a later process never asks with
// that token either; a new token has a new fingerprint and is asked.
func (c *ClaudeUsage) unscoped(print string, mark bool) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	dir := filepath.Join(c.Cache, "no-usage-scope")
	if mark {
		if c.noScope == nil {
			c.noScope = map[string]bool{}
		}
		c.noScope[print] = true
		if c.Cache != "" && os.MkdirAll(dir, 0o700) == nil {
			_ = atomicfile.Replace(filepath.Join(dir, print), nil, 0o600)
		}
	}
	if !c.noScope[print] && c.Cache != "" {
		if _, err := os.Stat(filepath.Join(dir, print)); err == nil {
			return true
		}
	}
	return c.noScope[print]
}

func fingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func (c *ClaudeUsage) now() time.Time {
	if c.Now == nil {
		return time.Now()
	}
	return c.Now()
}

func (c *ClaudeUsage) client() *http.Client {
	if c.Client == nil {
		c.Client = httpx.New()
	}
	return c.Client
}

func (c *ClaudeUsage) lockWait() time.Duration {
	if c.LockWait == 0 {
		return claudeLockWait
	}
	return c.LockWait
}

func or(s, fallback string) string {
	if s == "" {
		return fallback
	}
	return s
}

var errLockHeld = errors.New("the login is being refreshed by Claude Code")

// holdLock takes one of Claude Code's proper-lockfile locks: a directory,
// mkdir's atomicity the mutex, taken over only once its mtime is older than
// claudeLockStale and touched while held so nobody takes it from cappy. Its
// staleness is read on the wall clock, which is what the other holders use.
func holdLock(ctx context.Context, lock string, wait time.Duration) (func(), error) {
	deadline := time.Now().Add(wait)
	for {
		err := os.Mkdir(lock, 0o700)
		if err == nil {
			break
		}
		if !errors.Is(err, fs.ErrExist) {
			return nil, fmt.Errorf("could not take %s", filepath.Base(lock))
		}
		if info, err := os.Stat(lock); err == nil && time.Since(info.ModTime()) > claudeLockStale {
			_ = os.Remove(lock)
			continue
		}
		if time.Now().After(deadline) {
			return nil, errLockHeld
		}
		select {
		case <-ctx.Done():
			return nil, errLockHeld
		case <-time.After(100 * time.Millisecond):
		}
	}
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		tick := time.NewTicker(claudeLockTouch)
		defer tick.Stop()
		for {
			select {
			case <-stop:
				return
			case now := <-tick.C:
				_ = os.Chtimes(lock, now, now)
			}
		}
	}()
	return func() {
		close(stop)
		<-done
		_ = os.Remove(lock)
	}, nil
}

// Keychain is where macOS Claude Code stores a login. Read answers found false,
// and no error, where the item does not exist.
type Keychain interface {
	Read(ctx context.Context, service string) (value string, found bool, err error)
	Write(ctx context.Context, service, value string) error
}

// PlatformKeychain is this machine's keychain, nil off macOS, where Claude
// Code keeps the login in the profile's .credentials.json.
func PlatformKeychain() Keychain {
	if runtime.GOOS == "darwin" {
		return SecurityKeychain{}
	}
	return nil
}

// KeychainService is the item Claude Code keeps dir's login under: its own
// service name, suffixed by the directory's hash for any CLAUDE_CONFIG_DIR.
func KeychainService(dir string) string {
	sum := sha256.Sum256([]byte(dir))
	return "Claude Code-credentials-" + hex.EncodeToString(sum[:])[:8]
}

// SecurityKeychain reads and writes Claude Code's items through
// platform/keychain, in Claude Code's own form, under its account.
type SecurityKeychain struct{}

func (k SecurityKeychain) Read(ctx context.Context, service string) (string, bool, error) {
	return k.item(service).Read(ctx)
}

func (k SecurityKeychain) Write(ctx context.Context, service, value string) error {
	return k.item(service).WriteAsClaudeCode(ctx, value)
}

// item is the service's item under Claude Code's account, read at each call.
func (SecurityKeychain) item(service string) keychain.Item {
	return keychain.Item{Service: service, Account: keychainAccount()}
}

// keychainAccount is Claude Code's getUsername: $USER, then the OS's name.
func keychainAccount() string {
	if name := os.Getenv("USER"); name != "" {
		return name
	}
	if u, err := user.Current(); err == nil {
		return u.Username
	}
	return "claude-code-user"
}

// ClaudeProfile implements app.AccountReader over a Claude config directory's
// .claude.json, whose oauthAccount.emailAddress is the account the vendor CLI
// is logged in as there. Nothing else in the file is read, and it holds no
// token.
type ClaudeProfile struct{}

// ProfileTokenFile is the setup-token a profile directory may hold, one line
// as `claude setup-token` printed it, written by scripts/worker-claude.sh.
const ProfileTokenFile = ".oauth-token"

func (ClaudeProfile) Token(_ context.Context, dir string) (secrets.Value, error) {
	body, err := os.ReadFile(filepath.Join(dir, ProfileTokenFile))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("agentrun: read %s's setup-token: %w", dir, err)
	}
	token := strings.TrimSpace(string(body))
	if err := domain.CheckClaudeToken(token); err != nil {
		return "", fmt.Errorf("agentrun: %s's setup-token: %w", dir, err)
	}
	return secrets.Value(token), nil
}

func (ClaudeProfile) Account(_ context.Context, dir string) (string, error) {
	body, err := os.ReadFile(filepath.Join(dir, ".claude.json"))
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("agentrun: read %s's profile: %w", dir, err)
	}
	var profile struct {
		OAuthAccount struct {
			EmailAddress string `json:"emailAddress"`
		} `json:"oauthAccount"`
	}
	if err := json.Unmarshal(body, &profile); err != nil {
		return "", fmt.Errorf("agentrun: read %s's profile: %w", dir, err)
	}
	return profile.OAuthAccount.EmailAddress, nil
}

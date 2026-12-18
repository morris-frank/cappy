package app

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// The rotation's measurement. An entry is a profile directory (domain.Entry),
// and what it has left is read live, at read time, with that profile's own
// login.
//
// # A deliberate reversal, 2026-10-03: cappy refreshes a login to measure it
//
// Until this date the alternative below was rejected and cswap measured every
// account, cappy holding no token. The rejection read, in short: an OAuth
// access token lives about eight hours and cappy refreshed none, so a profile
// nobody ran since yesterday held an expired one and "no reading" became the
// normal state of the accounts with the most headroom; refreshing would be
// minting, which cappy did not do, and cswap already refreshed each login and
// stated 5h, 7d and spend.
//
// The operator reversed it on 2026-10-03, deciding the terms question
// themselves: cappy now reads each profile's credential, refreshes it with
// Claude Code's own OAuth client only when it has expired — never for the
// login Claude Code has active, a directory and not an account — under Claude Code's own locks, writes the
// rotated refresh token back so the CLI stays logged in, and asks the usage
// endpoint, which does state the spend (adapter.ClaudeUsage). What it removed
// is a runtime dependency on a second tool whose --json was the contract, and
// one shelled-out process. What would bring cswap back is a reading only it
// can take.

// ErrNotConsulted reports that no usage source could be asked at all. Every
// entry is then unmeasured with this as its reason, never read as zero spent.
var ErrNotConsulted = errors.New("agentrun: usage source not consulted")

// AccountReader says which account a profile directory states it is logged in
// as, "" where it states none. Implemented by adapter.ClaudeProfile.
type AccountReader interface {
	Account(ctx context.Context, dir string) (string, error)
	// Token is the setup-token stored in dir, empty where it holds none: a
	// year-long sign-in a launch under dir spends instead of its login.
	Token(ctx context.Context, dir string) (secrets.Value, error)
}

// AccountUsage is one account as the usage source measured it.
type AccountUsage struct {
	Account string
	// Status is "ok" where the reading holds, and otherwise why it does not,
	// in words every surface draws as they are.
	Status string
	Quota  domain.Quota
}

// UsageSource measures every account it knows, keyed by address. Implemented
// by adapter.ClaudeUsage.
type UsageSource interface {
	Usage(ctx context.Context) ([]AccountUsage, error)
}

// fresh is u's quota as of now (domain.Quota.AsOf), or why there is none: a
// source that said the reading failed, or one whose every window has reset
// since and is no longer fresh, is no reading. Each reason is short enough
// for a phone's line, because every surface draws it.
func fresh(u AccountUsage, now time.Time) (domain.Quota, string) {
	switch {
	case u.Status != "ok":
		return domain.Quota{}, u.Status
	case u.Quota.ReadAt.IsZero():
		return domain.Quota{}, "read at no stated time"
	case !u.Quota.Known():
		return domain.Quota{}, "the usage endpoint stated no window"
	}
	q, ok := u.Quota.AsOf(now)
	if !ok {
		why := "too old: fetched " + domain.Ago(now.Sub(u.Quota.ReadAt)) + " ago"
		if u.Quota.Source != "" {
			why = "too old: read " + domain.Ago(now.Sub(u.Quota.ReadAt)) + " ago on the " + u.Quota.Source
		}
		return domain.Quota{}, why
	}
	return q, ""
}

// Measure lays one usage read and the refusals still marked over entries.
func Measure(entries []domain.Entry, usage []AccountUsage, usageErr error, marks []domain.Unavailable, now time.Time) []domain.Entry {
	out := append([]domain.Entry{}, entries...)
	for i, e := range out {
		for _, u := range marks {
			if u.Name == e.Name && now.Before(u.Until) {
				out[i].Refused = u
			}
		}
		if e.Account == "" {
			continue
		}
		switch {
		case errors.Is(usageErr, ErrNotConsulted):
			out[i].Unmeasured = "not consulted" + strings.TrimPrefix(usageErr.Error(), ErrNotConsulted.Error())
			continue
		case usageErr != nil:
			out[i].Unmeasured = "the usage source failed"
			continue
		}
		out[i].Unmeasured = "no profile measured this account"
		for _, u := range usage {
			if strings.EqualFold(u.Account, e.Account) {
				out[i].Quota, out[i].Unmeasured = fresh(u, now)
			}
		}
	}
	return out
}

// Profiles reads which account each configured directory states.
func Profiles(ctx context.Context, getenv func(string) string, accounts AccountReader) []domain.Profile {
	var out []domain.Profile
	for _, dir := range filepath.SplitList(getenv(EnvClaudeCredentials)) {
		if dir == "" {
			continue
		}
		p := domain.Profile{Dir: dir}
		if accounts != nil {
			account, err := accounts.Account(ctx, dir)
			if err != nil {
				p.Unread = "the directory's .claude.json could not be read"
			}
			p.Account = account
		}
		out = append(out, p)
	}
	return out
}

// Rotation is the list's entries as configured, unmeasured and unpinned: the
// Claude accounts, then the codex homes. It is what `cappy-worker session start` names a
// slot from, which needs a directory and no reading.
func Rotation(ctx context.Context, getenv func(string) string, accounts AccountReader) []domain.Entry {
	return append(domain.Entries(Profiles(ctx, getenv, accounts)), domain.CodexEntries(CodexHomes(getenv))...)
}

// ReadRotation is the whole list, measured and pinned, in configured order:
// what `cappy-worker account show` draws and what a wave is capped on. Order it with
// domain.Order. Each stored token follows the profiles as its owner's entry,
// read at every call so a deleted one is gone (credential.go's decision), and
// a store that cannot be read adds none. The codex homes, where any are configured, are the last entries, each
// measured from its own rollouts by codex.
func ReadRotation(ctx context.Context, getenv func(string) string, accounts AccountReader, owners OwnerTokens, usage UsageSource, codex Quotas, marks UnavailableStore, pins domain.Pins, now time.Time) []domain.Entry {
	var entries, codexes []domain.Entry
	for _, e := range Rotation(ctx, getenv, accounts) {
		if e.Agent != "codex" {
			entries = append(entries, e)
			continue
		}
		e.Unmeasured = "not consulted"
		if codex != nil {
			q, err := codex.Read(ctx, e.Dir)
			e.Quota, e.Unmeasured = CodexReading(q, err, now)
		}
		codexes = append(codexes, e)
	}
	owned, _ := OwnerSlots(ctx, owners)
	for _, slot := range owned {
		entries = append(entries, domain.Entry{Name: slot.Credential.Name, Account: slot.Credential.Account, Owner: slot.Credential.Owner})
	}
	entries = append(entries, codexes...)
	entries = pins.Apply(entries)
	var read []AccountUsage
	err := ErrNotConsulted
	if usage != nil {
		read, err = usage.Usage(ctx)
	}
	var refused []domain.Unavailable
	if marks != nil {
		refused, _ = marks.List(ctx)
	}
	return Measure(entries, read, err, refused, now)
}

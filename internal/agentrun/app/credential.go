package app

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// Credentials is the rotation's mutable half: which subscription the next
// launch gets, and which subscriptions are parked because they said they had
// nothing left.
//
// The rule is domain.Rotation's and the state is here, because the state
// outlives a launch and a launch may be one of several running at once — a
// daemon serving chat starts agents from whichever goroutine took the message.
// A Service holds a POINTER to one of these for the same reason: Service is a
// value that callers copy, and a rotation copied per caller would rediscover
// every limit once per copy.
//
// A nil *Credentials is valid everywhere and means "no subscriptions
// configured": every launch runs under the ambient environment, which is what
// cappy did before this type existed.
type Credentials struct {
	mu       sync.Mutex
	rotation domain.Rotation
	// refused is why a slot is resting when its credential was refused
	// rather than exhausted, keyed by subscription name.
	refused map[string]domain.Unavailable
	// Rest is how long a slot sits out after reporting exhaustion. Zero is
	// domain.DefaultRest. Set it before first use or not at all.
	Rest time.Duration
}

// NewCredentials holds slots in preference order. No slots is not an error and
// is not distinguishable from nil: both mean the ambient environment.
func NewCredentials(slots ...domain.Slot) *Credentials {
	return &Credentials{rotation: domain.NewRotation(slots...)}
}

// Available lists agent's own slots that are not resting, in preference order.
func (c *Credentials) Available(agent string, now time.Time) []domain.Slot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rotation.Available(agent, now)
}

// Fallback lists another agent's slots that are not resting — the optional
// codex credential, when every Claude subscription is parked.
func (c *Credentials) Fallback(agent string, now time.Time) []domain.Slot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rotation.Fallback(agent, now)
}

// Slots lists the whole rotation in preference order, resting or not. It is
// what a caller falls back to when everything is parked: launching under a
// subscription that may still be out beats refusing work over a phrase matched
// in one process's output.
func (c *Credentials) Slots() []domain.Slot {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rotation.Slots()
}

// Holding names agent's subscription whose environment carries kv, as
// "CLAUDE_CONFIG_DIR=/dir": a session read off disk knows the directory it ran
// under, and SessionRequest.ResumeCredential asks by name.
func (c *Credentials) Holding(agent, kv string) (string, bool) {
	for _, slot := range c.Slots() {
		if slot.Agent == agent && slices.Contains(slot.Credential.Env, kv) {
			return slot.Credential.Name, true
		}
	}
	return "", false
}

// Own replaces the rotation's owner slots with owned, keeping each one's rest.
func (c *Credentials) Own(owned []domain.Slot) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rotation = c.rotation.Own(owned)
}

// Exhausted parks slot until now plus Rest. Calling it for a slot this
// rotation never held is harmless and does nothing observable.
func (c *Credentials) Exhausted(slot domain.Slot, now time.Time) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rest := c.Rest
	if rest <= 0 {
		rest = domain.DefaultRest
	}
	c.rotation = c.rotation.Rest(slot, now.Add(rest))
}

// RestUntil parks slot until the moment the vendor stated it refills, which
// is the half of a quota reading Exhausted cannot have: a phrase in an agent's
// output says a limit was hit and never when it lifts, so that path rests for
// a guessed hour. A reading that stated no reset falls back to that same
// guess, because inventing one would be the thing this method exists to stop.
func (c *Credentials) RestUntil(slot domain.Slot, until, now time.Time) {
	if c == nil {
		return
	}
	if !until.After(now) {
		c.Exhausted(slot, now)
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.rotation = c.rotation.Rest(slot, until)
}

// RestingUntil is when slot comes back, zero where it is not resting.
func (c *Credentials) RestingUntil(slot domain.Slot) time.Time {
	if c == nil {
		return time.Time{}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.rotation.RestingUntil(slot)
}

// Refuse parks slot as unavailable until u.Until, and remembers why: a
// resume asks, because a session under a refused credential cannot be
// reopened, where one under a spent window only might hit its limit again.
func (c *Credentials) Refuse(slot domain.Slot, u domain.Unavailable) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.refused == nil {
		c.refused = map[string]domain.Unavailable{}
	}
	u.Name = slot.Credential.Name
	c.refused[u.Name] = u
	c.rotation = c.rotation.Rest(slot, u.Until)
}

// Refused reports why slot is out, where its credential was refused and the
// rest has not ended.
func (c *Credentials) Refused(slot domain.Slot, now time.Time) (domain.Unavailable, bool) {
	if c == nil {
		return domain.Unavailable{}, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	u, ok := c.refused[slot.Credential.Name]
	return u, ok && now.Before(u.Until)
}

// The two settings that say which subscriptions exist. Each names a DIRECTORY
// the vendor CLI already owns — cappy never opens either — so configuring a
// second subscription is telling cappy where the operator already logged in,
// and not handing it a token.
//
// # The operator's decision, 2026-10-13: a person's token pays for their runs
//
// Beside these directories the rotation holds one slot per Claude token a
// person stored (claude_token.go, a `claude setup-token`), and that slot spends
// only on runs they submitted, attributed to them (SessionRequest.Owner):
// there is no shared pool, and nobody's token pays for anybody else's run or
// for a run attributed to no one (owned, ownSlots). OwnerSlots reads the store
// at every attributed launch, so a deleted token leaves the rotation at the
// next read.
//
// The operator's amendment, 2026-10-16: the profile directories are this
// machine's operator's (CAPPY_API_OPERATOR, Service.Operator), so a run
// attributed to them spends every one, whatever account each is logged in as.
// A workstation's saved tasks are all its operator's, and read the first way
// they waited on one login while the others sat idle. The hosted worker names
// no operator, so there a person's run still spends their own account alone.
//
// Team seats were weighed and left unactivated, to be code only when the
// operator decides: one Claude Team subscription cappy holds a seat per person
// in, which would make the company the payer and the pool shared again.
//
// The metered Claude Console, billing runs attributed to no one through a
// federation profile, was activated 2026-10-22, reversed 2026-10-31 and cut
// 2026-11-15 once switching back was no longer wanted: the subscriptions'
// limits are the ceiling, on the worker as on a workstation.
const (
	// EnvClaudeCredentials is a path-list (os.PathListSeparator) of Claude
	// config directories, one per subscription, in preference order. It is
	// plural where CLAUDE_CONFIG_DIR is singular on purpose: the vendor's own
	// variable selects one, and this one says which ones there are.
	EnvClaudeCredentials = "CAPPY_CLAUDE_CONFIG_DIRS"
	// EnvCodexCredentials is the same path-list for codex homes, each logged in
	// under its own CODEX_HOME. It is optional in the strong sense — unset means
	// codex is not in the rotation at all, not that it runs under the ambient
	// environment.
	EnvCodexCredentials = "CAPPY_CODEX_HOMES"
	// EnvCodexCredential is a one-element spelling of EnvCodexCredentials,
	// kept because it is what a single home was configured as.
	EnvCodexCredential = "CAPPY_CODEX_HOME"
)

// CodexHomes is every configured codex home, CAPPY_CODEX_HOMES in order and
// then CAPPY_CODEX_HOME, each once.
func CodexHomes(getenv func(string) string) []string {
	var out []string
	for _, home := range append(filepath.SplitList(getenv(EnvCodexCredentials)), getenv(EnvCodexCredential)) {
		if home != "" && !slices.Contains(out, home) {
			out = append(out, home)
		}
	}
	return out
}

// CredentialsFromEnv builds the rotation an operator configured, or nil when
// they configured none.
//
// Claude's subscriptions are its entries — one per account, however many
// directories state it (domain.Entries) — named after the account, in the
// order given, less those pins excludes; the optional codex homes come last,
// likewise, as the fallback the Claude ones drop to. The launch reorders them by
// measurement and pin (unspent).
// getenv is a parameter because this package reads no environment of its own.
func CredentialsFromEnv(ctx context.Context, getenv func(string) string, accounts AccountReader, pins domain.Pins) *Credentials {
	var slots []domain.Slot
	for _, e := range domain.Entries(Profiles(ctx, getenv, accounts)) {
		if pins.Excludes(e.Name, e.Account) {
			continue
		}
		env := []string{"CLAUDE_CONFIG_DIR=" + e.Dir}
		if accounts != nil {
			// An unreadable token leaves the directory's own login to answer.
			if token, err := accounts.Token(ctx, e.Dir); err == nil && token != "" {
				env = append(env, domain.ClaudeTokenEnv+"="+string(token))
			}
		}
		slots = append(slots, domain.Slot{Agent: "claude", Credential: domain.Credential{
			Name: e.Name, Account: e.Account, Env: env,
		}})
	}
	for _, e := range domain.CodexEntries(CodexHomes(getenv)) {
		if pins.Excludes(e.Name, "") {
			continue
		}
		slots = append(slots, domain.Slot{Agent: "codex", Credential: domain.Credential{
			Name: e.Name, Env: []string{"CODEX_HOME=" + e.Dir},
		}})
	}
	if len(slots) == 0 {
		return nil
	}
	return NewCredentials(slots...)
}

// OwnerToken is one person's stored Claude token and the config directory,
// owner-only under the data root, its launches run in.
type OwnerToken struct {
	Owner     string
	Token     secrets.Value
	ConfigDir string
}

// OwnerTokens lists every stored Claude token, one per owner. Implemented by
// adapter.StoredClaudeTokens over the store claude_token.go writes.
type OwnerTokens interface {
	OwnerTokens(ctx context.Context) ([]OwnerToken, error)
}

// OwnerSlots is one claude slot per stored token, named and accounted for by
// its owner's address and spendable only by their attributed launches.
func OwnerSlots(ctx context.Context, tokens OwnerTokens) ([]domain.Slot, error) {
	if tokens == nil {
		return nil, nil
	}
	held, err := tokens.OwnerTokens(ctx)
	if err != nil {
		return nil, fmt.Errorf("agentrun: list stored Claude tokens: %w", err)
	}
	slots := make([]domain.Slot, 0, len(held))
	for _, t := range held {
		slots = append(slots, domain.Slot{Agent: "claude", Credential: domain.Credential{
			Name: t.Owner, Account: t.Owner, Owner: t.Owner,
			Env: []string{domain.ClaudeTokenEnv + "=" + string(t.Token), "CLAUDE_CONFIG_DIR=" + t.ConfigDir},
		}})
	}
	return slots, nil
}

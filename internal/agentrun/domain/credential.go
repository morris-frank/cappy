package domain

import (
	"fmt"
	"strings"
	"time"
)

// Credential names one subscription an agent may run under, and the
// environment that selects it in a child process.
//
// Most launches hold a selector and never a secret: a Claude subscription
// chosen with CLAUDE_CONFIG_DIR and a codex one with CODEX_HOME, each naming a
// directory whose contents the vendor CLI already owns. The one exception is
// an owner's stored setup-token (app's credential.go, the operator's
// 2026-10-13 decision), which travels in Env as ClaudeTokenEnv and is spent
// only on launches attributed to Owner; String and GoString redact it.
//
// The zero Credential is the ambient environment: whoever the operator is
// logged in as. It is what every launch used before this type existed, and it
// is still what a cappy with nothing configured uses.
type Credential struct {
	// Name is what a run record calls this subscription. It is a label, never
	// a lookup key into anything outside this process.
	Name string
	// Account is the address the subscription's directory states, and what a
	// measurement is matched on; empty where none was stated.
	Account string
	// Env is the KEY=VALUE additions the child process gets. Additions, not a
	// replacement: an agent still needs PATH and HOME.
	Env []string
	// Owner is set on a stored token's credential alone, and is then the one
	// person whose attributed launches it may pay for: never a launch with no
	// owner, and never another owner's.
	Owner string
}

// ClaudeTokenEnv is the variable `claude setup-token`'s token selects an
// account with, in place of a config directory's login.
const ClaudeTokenEnv = "CLAUDE_CODE_OAUTH_TOKEN"

// String redacts the token a stored credential carries: a Slot reaches a log
// or an error through the default verbs.
func (c Credential) String() string {
	env := make([]string, len(c.Env))
	for i, kv := range c.Env {
		if strings.HasPrefix(kv, ClaudeTokenEnv+"=") {
			kv = ClaudeTokenEnv + "=REDACTED"
		}
		env[i] = kv
	}
	return fmt.Sprintf("{Name:%s Account:%s Env:%v Owner:%s}", c.Name, c.Account, env, c.Owner)
}

// GoString is String, so %#v redacts too.
func (c Credential) GoString() string { return "domain.Credential" + c.String() }

// Slot is one agent run under one subscription — the unit a rotation switches
// between. The agent and the credential are separate fields because they
// multiply: three Claude subscriptions and one codex credential are four slots
// over two bindings, and a Binding says how an agent is invoked, which is the
// same whichever subscription pays for it.
type Slot struct {
	Agent      string
	Credential Credential
}

func (s Slot) key() string { return s.Agent + "\x00" + s.Credential.Name }

// DefaultRest is how long a slot sits out after it reported being out of
// quota, and it is a guess rather than a reading.
//
// What makes it a reading is the reset time the vendor states, and that exists
// now for the accounts the usage source measures: Quota.SpentUntil carries
// it and app.Credentials.RestUntil parks on it. This constant is what is left
// for the ones it does not — a limit known only from a phrase in an agent's
// output says nothing about when it lifts. An hour is chosen against the shape
// of the thing being waited for: a subscription window is hours long, so a
// shorter rest spends a launch rediscovering the same limit, and a much longer
// one strands a subscription that reset minutes after it was parked.
const DefaultRest = time.Hour

// Rotation is the ordered set of slots work may run under, and what each of
// them is resting until.
//
// It is a value, and Rest returns the next rotation rather than mutating this
// one: the preference rule lives here where it can be read in one place, and
// whatever holds the state across launches owns the lock. That holder is
// app.Credentials.
type Rotation struct {
	slots   []Slot
	resting map[string]time.Time
}

// NewRotation takes slots in preference order: the first is what a launch uses
// while nothing is resting.
func NewRotation(slots ...Slot) Rotation {
	return Rotation{slots: append([]Slot{}, slots...)}
}

// Slots lists the rotation in preference order, resting or not.
func (r Rotation) Slots() []Slot { return append([]Slot{}, r.slots...) }

// Available lists agent's own slots that are not resting, in preference
// order. Empty means every subscription this agent has is parked — or that
// none was ever configured, which is the same answer and the same fallback.
func (r Rotation) Available(agent string, now time.Time) []Slot {
	return r.pick(now, func(s Slot) bool { return s.Agent == agent })
}

// Fallback lists the slots belonging to some OTHER agent that are not resting.
// It is what makes an optional codex credential worth configuring: when every
// Claude subscription is parked, work that named no model can still run.
//
// It is a separate method rather than a tail on Available because the choice
// between them is the caller's and is not always free — Service.Launch refuses
// the fallback when a model was named, since a model names one agent's models.
func (r Rotation) Fallback(agent string, now time.Time) []Slot {
	return r.pick(now, func(s Slot) bool { return s.Agent != agent })
}

func (r Rotation) pick(now time.Time, keep func(Slot) bool) []Slot {
	var out []Slot
	for _, s := range r.slots {
		if until, parked := r.resting[s.key()]; parked && now.Before(until) {
			continue
		}
		if keep(s) {
			out = append(out, s)
		}
	}
	return out
}

// Own returns a rotation whose owner slots (Credential.Owner set) are owned,
// after every other slot and in that order, each rest kept by name: a token
// read again is the same slot, and one deleted is gone.
func (r Rotation) Own(owned []Slot) Rotation {
	next := Rotation{resting: r.resting}
	for _, s := range r.slots {
		if s.Credential.Owner == "" {
			next.slots = append(next.slots, s)
		}
	}
	next.slots = append(next.slots, owned...)
	return next
}

// RestingUntil is when slot comes back, zero where it is not resting.
func (r Rotation) RestingUntil(slot Slot) time.Time { return r.resting[slot.key()] }

// Rest returns a rotation in which slot is out until the given time. A slot
// absent from this rotation is still recorded, so a caller never has to check
// first; it simply never comes back out of Available.
func (r Rotation) Rest(slot Slot, until time.Time) Rotation {
	next := Rotation{slots: r.slots, resting: make(map[string]time.Time, len(r.resting)+1)}
	for k, v := range r.resting {
		next.resting[k] = v
	}
	next.resting[slot.key()] = until
	return next
}

// exhaustionPhrases are what a subscription that has nothing left says on its
// way out, lowercased. This list was the entire signal cappy had and is now the
// fallback: an account the usage source measures is read before a launch (see Quota), and
// one it does not is still known only by what the CLI printed.
//
// It is deliberately short and deliberately specific. Every phrase names a
// quota that belongs to an ACCOUNT, and none names a condition switching
// accounts would not fix — "overloaded" is the vendor's capacity and not this
// subscription's, so it is absent, and a switch on it would park a healthy
// subscription over someone else's busy afternoon.
//
// The cost of a false positive is bounded and named: one slot rests for
// DefaultRest and the work runs under the next one. The cost of a false
// negative is that the rotation does not rotate, which is where it started.
var exhaustionPhrases = []string{
	"usage limit reached",
	"rate limit",
	"rate_limit_error",
	"too many requests",
	"quota exceeded",
	"insufficient_quota",
}

// Exhausted reports whether text names a subscription that is out of quota or
// being throttled. text is whatever the process said — the tail of a session's
// output, or the error a completion failed with.
func Exhausted(text string) bool {
	lower := strings.ToLower(text)
	for _, phrase := range exhaustionPhrases {
		if strings.Contains(lower, phrase) {
			return true
		}
	}
	return false
}

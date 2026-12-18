package domain

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// ClaudeTokenSecretPrefix starts the Secret Manager id holding one person's
// Claude token on the hosted worker.
const ClaudeTokenSecretPrefix = "mario-worker-claude-token-"

// claudeTokenPrefix is what `claude setup-token` mints: a long-lived OAuth
// token, the only shape a person hands the worker.
const claudeTokenPrefix = "sk-ant-oat01-"

var (
	// ErrNotAnOwner reports an owner that is not one email address.
	ErrNotAnOwner = errors.New("agentrun: a Claude token's owner is one email address")
	// ErrNotAClaudeToken reports a value that is not a Claude OAuth token. It
	// never quotes the value.
	ErrNotAClaudeToken = errors.New("agentrun: not a Claude OAuth token (sk-ant-oat01-…)")
)

// ClaudeTokenSecretID is the secret id holding owner's Claude token. It is
// injective, so two people never share a secret: lowercase letters, digits
// and '-' stand for themselves, and every other byte is '_' and its hex,
// '_' included ("a.b@x.com" is "a_2eb_40x_2ecom").
func ClaudeTokenSecretID(owner string) (string, error) {
	owner = strings.ToLower(strings.TrimSpace(owner))
	local, host, ok := strings.Cut(owner, "@")
	if !ok || local == "" || host == "" || strings.ContainsAny(host, "@") {
		return "", fmt.Errorf("%w: %q", ErrNotAnOwner, owner)
	}
	var id strings.Builder
	id.WriteString(ClaudeTokenSecretPrefix)
	for i := 0; i < len(owner); i++ {
		c := owner[i]
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' {
			id.WriteByte(c)
			continue
		}
		fmt.Fprintf(&id, "_%02x", c)
	}
	// Secret Manager's limit on an id.
	if id.Len() > 255 {
		return "", fmt.Errorf("%w: %q is too long to name a secret", ErrNotAnOwner, owner)
	}
	return id.String(), nil
}

// ClaudeTokenOwner is the owner whose token id holds, ClaudeTokenSecretID read
// backwards; false where id is not one it makes.
func ClaudeTokenOwner(id string) (string, bool) {
	rest, ok := strings.CutPrefix(id, ClaudeTokenSecretPrefix)
	if !ok {
		return "", false
	}
	var owner strings.Builder
	for i := 0; i < len(rest); i++ {
		if rest[i] != '_' {
			owner.WriteByte(rest[i])
			continue
		}
		b, err := strconv.ParseUint(rest[i+1:min(i+3, len(rest))], 16, 8)
		if err != nil || i+3 > len(rest) {
			return "", false
		}
		owner.WriteByte(byte(b))
		i += 2
	}
	if again, err := ClaudeTokenSecretID(owner.String()); err != nil || again != id {
		return "", false
	}
	return owner.String(), true
}

// CheckClaudeToken reports whether token has a Claude OAuth token's shape:
// its prefix, then at least twenty URL-safe characters.
func CheckClaudeToken(token string) error {
	rest, ok := strings.CutPrefix(token, claudeTokenPrefix)
	if !ok || len(rest) < 20 {
		return ErrNotAClaudeToken
	}
	for _, c := range rest {
		if (c < 'a' || c > 'z') && (c < 'A' || c > 'Z') && (c < '0' || c > '9') && c != '-' && c != '_' {
			return ErrNotAClaudeToken
		}
	}
	return nil
}

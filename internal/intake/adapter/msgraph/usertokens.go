package msgraph

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/secrets"
)

// ErrUserTokensDisabled is a per-user store nobody configured. It wraps
// secrets.ErrNotFound, so a write against it is exit 4 and never a silent drop.
var ErrUserTokensDisabled = fmt.Errorf("msgraph: per-user Graph tokens are not configured: %w", secrets.ErrNotFound)

// ErrNoConsent is a user with no acknowledgement on record: nothing of theirs
// is kept until there is one.
var ErrNoConsent = errors.New("msgraph: no Graph consent is recorded for this user")

// Cipher seals a refresh token before it reaches the bucket, aad binding the
// ciphertext to the key it is stored under. KMS implements it.
type Cipher interface {
	Encrypt(ctx context.Context, plaintext, aad []byte) ([]byte, error)
	Decrypt(ctx context.Context, ciphertext, aad []byte) ([]byte, error)
}

// UserObjects is the bucket the per-user store writes: a Store, and a Remover
// because an opt-out deletes.
type UserObjects interface {
	objectstore.Store
	objectstore.Remover
}

// UserTokensConfig names the public client and where its users' tokens are
// kept. Its zero value is the default, and is disabled.
type UserTokensConfig struct {
	TenantID string
	ClientID string
	Objects  UserObjects
	Cipher   Cipher
}

// Consent is one user's acknowledgement, the record a refresh token of theirs
// is kept under. An opt-out deletes it and the token together.
type Consent struct {
	UserObjectID   string    `json:"user_object_id"`
	UPN            string    `json:"upn"`
	WordingVersion string    `json:"wording_version"`
	AcknowledgedAt time.Time `json:"acknowledged_at"`
}

// The two objects kept under a user's prefix.
const (
	consentObject      = "consent.json"
	refreshTokenObject = "refresh-token"
)

// UserTokens keeps one refresh token per user, keyed by tenant, client and
// user object id, each sealed by Cipher and replaced whole on every rotation.
// Replace overwrites the one object, so the old token survives only if the
// bucket keeps noncurrent versions, which it must not.
type UserTokens struct{ cfg UserTokensConfig }

// NewUserTokens returns the store cfg describes, disabled where any of it is
// absent.
func NewUserTokens(cfg UserTokensConfig) *UserTokens { return &UserTokens{cfg: cfg} }

// Enabled reports whether anything is kept: every field configured.
func (u *UserTokens) Enabled() bool {
	c := u.cfg
	return c.TenantID != "" && c.ClientID != "" && c.Objects != nil && c.Cipher != nil
}

// For is userObjectID's TokenStore. Its Read answers found false where the
// store is disabled, nobody consented or nothing is kept, so the client says
// ErrSignedOut and its caller fails closed.
func (u *UserTokens) For(userObjectID string) TokenStore {
	return userToken{store: u, user: userObjectID}
}

// Acknowledge records c, replacing any earlier acknowledgement whole.
func (u *UserTokens) Acknowledge(ctx context.Context, c Consent) error {
	prefix, err := u.prefix(c.UserObjectID)
	if err != nil {
		return err
	}
	if c.WordingVersion == "" || c.AcknowledgedAt.IsZero() {
		return errors.New("msgraph: a consent names its wording version and when it was acknowledged")
	}
	data, err := json.Marshal(c)
	if err != nil {
		return fmt.Errorf("msgraph: encode consent: %w", err)
	}
	return u.put(ctx, prefix+consentObject, data)
}

// Consent is userObjectID's acknowledgement, found false where none is kept.
func (u *UserTokens) Consent(ctx context.Context, userObjectID string) (Consent, bool, error) {
	if !u.Enabled() {
		return Consent{}, false, nil
	}
	prefix, err := u.prefix(userObjectID)
	if err != nil {
		return Consent{}, false, err
	}
	object, err := u.cfg.Objects.Get(ctx, prefix+consentObject)
	if errors.Is(err, objectstore.ErrNotFound) {
		return Consent{}, false, nil
	}
	if err != nil {
		return Consent{}, false, fmt.Errorf("msgraph: read consent: %w", err)
	}
	var c Consent
	if err := json.Unmarshal(object.Data, &c); err != nil {
		return Consent{}, false, fmt.Errorf("msgraph: decode consent: %w", err)
	}
	return c, true, nil
}

// Registered is every consent on record, the register a pass over registered
// users iterates; none where the store is disabled.
func (u *UserTokens) Registered(ctx context.Context) ([]Consent, error) {
	if !u.Enabled() {
		return nil, nil
	}
	prefix, err := u.root()
	if err != nil {
		return nil, err
	}
	keys, err := u.cfg.Objects.List(ctx, prefix)
	if err != nil {
		return nil, fmt.Errorf("msgraph: list the consent register: %w", err)
	}
	var consents []Consent
	for _, key := range keys {
		user, ok := strings.CutSuffix(strings.TrimPrefix(key, prefix), "/"+consentObject)
		if !ok || strings.Contains(user, "/") {
			continue
		}
		c, found, err := u.Consent(ctx, user)
		if err != nil {
			return nil, err
		}
		if found {
			consents = append(consents, c)
		}
	}
	return consents, nil
}

// OptOut deletes userObjectID's token and then their consent; either already
// absent is deleted. The token goes first, so a failure between the two
// leaves a record with nothing under it, never a token without one.
func (u *UserTokens) OptOut(ctx context.Context, userObjectID string) error {
	prefix, err := u.prefix(userObjectID)
	if err != nil {
		return err
	}
	for _, key := range []string{prefix + refreshTokenObject, prefix + consentObject} {
		if err := u.cfg.Objects.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("msgraph: opt out: %w", err)
		}
	}
	return nil
}

// prefix is where userObjectID's objects live, under root, refusing an id
// that could step outside its own directory.
func (u *UserTokens) prefix(userObjectID string) (string, error) {
	root, err := u.root()
	if err != nil {
		return "", err
	}
	if err := safeSegment(userObjectID); err != nil {
		return "", err
	}
	return root + userObjectID + "/", nil
}

// root is the tenant and client directory every user's prefix sits in,
// refusing a disabled store and a segment that could step outside it.
func (u *UserTokens) root() (string, error) {
	if !u.Enabled() {
		return "", ErrUserTokensDisabled
	}
	for _, segment := range []string{u.cfg.TenantID, u.cfg.ClientID} {
		if err := safeSegment(segment); err != nil {
			return "", err
		}
	}
	return "graph/" + u.cfg.TenantID + "/" + u.cfg.ClientID + "/", nil
}

// safeSegment refuses a key segment that is empty or could leave its directory.
func safeSegment(segment string) error {
	if segment == "" || segment == "." || segment == ".." || strings.Contains(segment, "/") {
		return fmt.Errorf("msgraph: %q cannot name a token's place", segment)
	}
	return nil
}

// put replaces key whole, or creates it where nothing is.
func (u *UserTokens) put(ctx context.Context, key string, data []byte) error {
	held, err := u.cfg.Objects.Get(ctx, key)
	switch {
	case errors.Is(err, objectstore.ErrNotFound):
		err = u.cfg.Objects.Create(ctx, key, bytes.NewReader(data))
	case err == nil:
		err = u.cfg.Objects.Replace(ctx, key, data, held.Generation)
	}
	if err != nil {
		return fmt.Errorf("msgraph: write %s: %w", u.cfg.Objects.Location(key), err)
	}
	return nil
}

// userToken is one user's TokenStore.
type userToken struct {
	store *UserTokens
	user  string
}

// Read answers found false where the store is disabled, since Consent does.
func (t userToken) Read(ctx context.Context) (string, bool, error) {
	if _, consented, err := t.store.Consent(ctx, t.user); err != nil || !consented {
		return "", false, err
	}
	prefix, err := t.store.prefix(t.user)
	if err != nil {
		return "", false, err
	}
	key := prefix + refreshTokenObject
	object, err := t.store.cfg.Objects.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf("msgraph: read a user's refresh token: %w", err)
	}
	plain, err := t.store.cfg.Cipher.Decrypt(ctx, object.Data, []byte(key))
	if err != nil {
		return "", false, fmt.Errorf("msgraph: unseal a user's refresh token: %w", err)
	}
	return string(plain), true, nil
}

// Write refuses a user with no consent on record: Entra's answer is dropped
// rather than kept for somebody who never agreed.
func (t userToken) Write(ctx context.Context, token string) error {
	prefix, err := t.store.prefix(t.user)
	if err != nil {
		return err
	}
	if _, consented, err := t.store.Consent(ctx, t.user); err != nil {
		return err
	} else if !consented {
		return ErrNoConsent
	}
	key := prefix + refreshTokenObject
	sealed, err := t.store.cfg.Cipher.Encrypt(ctx, []byte(token), []byte(key))
	if err != nil {
		return fmt.Errorf("msgraph: seal a user's refresh token: %w", err)
	}
	return t.store.put(ctx, key, sealed)
}

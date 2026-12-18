package selfupdate

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"golang.org/x/crypto/blake2b"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// A release's files, side by side under one URL: the manifest names every
// asset's sha256, and the signature vouches for the manifest.
const (
	ManifestName  = "SHA256SUMS"
	SignatureName = ManifestName + ".minisig"
)

// ErrUnsigned says the manifest is absent, unsigned, or signed by a key that is
// not the one this binary carries. Nothing has been downloaded past it.
var ErrUnsigned = errors.New("selfupdate: release manifest is not signed by the release key")

// Bounds on what a download may be, so a server that never stops sending is a
// refusal rather than a full disk or memory.
const (
	maxManifest = 64 << 10
	maxAsset    = 512 << 20
)

// Release stages a published asset as a candidate, vouched for twice before
// Prepare ever sees it: the manifest by its signature, then the asset by the
// manifest's digest.
//
// The signature is minisign's, with the public key compiled into the binary
// that verifies it. Rejected: keyless cosign. It needs no secret in CI, but
// verifying it in Go is sigstore-go — a TUF client, Fulcio's and Rekor's trust
// roots, which rotate, and the network to refresh them — for a check minisign
// makes with ed25519 from the standard library and blake2b from x/crypto,
// offline. The cost minisign carries instead is one secret, the signing key,
// held by the release workflow.
type Release struct {
	// BaseURL is where ManifestName, SignatureName and Asset sit.
	BaseURL string
	// Asset is this platform's file in the release.
	Asset string
	// PublicKey is the minisign public key: its base64 line, or the whole
	// file `minisign -G` writes.
	PublicKey string
	Client    *http.Client
	// Header is sent with every request: who the caller is to the server
	// the files are read from, never what vouches for them.
	Header http.Header
}

// Stage downloads the asset to dest and returns its full sha256 — the digest
// Service.Digest must then hold, so Prepare checks the bytes again before it
// runs them. A manifest that does not verify is refused before the asset is
// requested, and an asset that does not match it is never written to dest.
func (r Release) Stage(ctx context.Context, dest string) (string, error) {
	want, err := r.Signed(ctx)
	if err != nil {
		return "", err
	}

	body, err := r.get(ctx, r.Asset, maxAsset)
	if err != nil {
		return "", err
	}
	got := sha256.Sum256(body)
	if digest := hex.EncodeToString(got[:]); digest != want {
		return "", fmt.Errorf("%w: %s hashes to %s, not the signed %s", ErrWrongDigest, r.Asset, digest, want)
	}
	if err := atomicfile.Replace(dest, body, 0o755); err != nil {
		return "", err
	}
	return want, nil
}

// Signed is the sha256 the verified manifest names for Asset, read without
// fetching the asset: what an install already holding it compares against.
func (r Release) Signed(ctx context.Context) (string, error) {
	manifest, err := r.get(ctx, ManifestName, maxManifest)
	if err != nil {
		return "", err
	}
	signature, err := r.get(ctx, SignatureName, maxManifest)
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrUnsigned, err)
	}
	if err := verifyMinisign(r.PublicKey, manifest, signature); err != nil {
		return "", err
	}
	return manifestDigest(manifest, r.Asset)
}

func (r Release) get(ctx context.Context, name string, limit int64) ([]byte, error) {
	url := strings.TrimSuffix(r.BaseURL, "/") + "/" + name
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	for key, values := range r.Header {
		req.Header[key] = values
	}
	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		// The refusal's first line, which from cappy's worker says why.
		said, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		line, _, _ := strings.Cut(strings.TrimSpace(string(said)), "\n")
		return nil, fmt.Errorf("selfupdate: %s answered %s: %s", url, resp.Status, line)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("selfupdate: %s is larger than %d bytes", url, limit)
	}
	return body, nil
}

// manifestDigest reads `sha256sum`'s output for asset's line.
func manifestDigest(manifest []byte, asset string) (string, error) {
	lines := bufio.NewScanner(bytes.NewReader(manifest))
	for lines.Scan() {
		digest, name, ok := strings.Cut(lines.Text(), "  ")
		if ok && strings.TrimPrefix(name, "*") == asset && len(digest) == sha256.Size*2 {
			return strings.ToLower(digest), nil
		}
	}
	return "", fmt.Errorf("%w: the release carries no %s", ErrNoCandidate, asset)
}

// verifyMinisign checks a .minisig over message against the public key, in
// both of minisign's algorithms — "Ed" signs the message, "ED", its default,
// the message's BLAKE2b-512 — and the global signature over the trusted
// comment, without which that comment could be rewritten freely.
func verifyMinisign(publicKey string, message, signature []byte) error {
	pub, err := lastBase64Line(publicKey)
	if err != nil || len(pub) != 42 || string(pub[:2]) != "Ed" {
		return fmt.Errorf("selfupdate: the release public key is malformed")
	}
	keyID, key := pub[2:10], ed25519.PublicKey(pub[10:])

	lines := strings.Split(strings.TrimRight(string(signature), "\n"), "\n")
	if len(lines) != 4 || !strings.HasPrefix(lines[2], "trusted comment: ") {
		return fmt.Errorf("%w: the signature file is malformed", ErrUnsigned)
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[1]))
	if err != nil || len(sig) != 74 {
		return fmt.Errorf("%w: the signature is malformed", ErrUnsigned)
	}
	global, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[3]))
	if err != nil || len(global) != ed25519.SignatureSize {
		return fmt.Errorf("%w: the trusted comment's signature is malformed", ErrUnsigned)
	}
	if subtle.ConstantTimeCompare(sig[2:10], keyID) != 1 {
		return fmt.Errorf("%w: signed by key %X, not %X", ErrUnsigned, sig[2:10], keyID)
	}

	signed := message
	switch string(sig[:2]) {
	case "Ed":
	case "ED":
		hash := blake2b.Sum512(message)
		signed = hash[:]
	default:
		return fmt.Errorf("%w: unknown signature algorithm %q", ErrUnsigned, sig[:2])
	}
	if !ed25519.Verify(key, signed, sig[10:]) {
		return fmt.Errorf("%w: the signature does not verify", ErrUnsigned)
	}
	trusted := strings.TrimPrefix(lines[2], "trusted comment: ")
	if !ed25519.Verify(key, append(append([]byte{}, sig[10:]...), trusted...), global) {
		return fmt.Errorf("%w: the trusted comment does not verify", ErrUnsigned)
	}
	return nil
}

func lastBase64Line(s string) ([]byte, error) {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
}

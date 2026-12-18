package selfupdate_test

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"golang.org/x/crypto/blake2b"

	"github.com/morris-frank/cappy/internal/platform/selfupdate"
)

// releaseKey is a minisign key pair made for the test: the public half in the
// format `minisign -G` writes, the private half to sign with.
type releaseKey struct {
	id     []byte
	secret ed25519.PrivateKey
	public string
}

func newReleaseKey(t *testing.T, id string) releaseKey {
	t.Helper()
	pub, sec, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	keyID := []byte(id)[:8]
	raw := append(append([]byte("Ed"), keyID...), pub...)
	return releaseKey{id: keyID, secret: sec, public: base64.StdEncoding.EncodeToString(raw)}
}

// sign writes a .minisig as minisign 0.11 does by default: the prehashed
// "ED" algorithm, and a global signature over the trusted comment.
func (k releaseKey) sign(message []byte) []byte {
	hash := blake2b.Sum512(message)
	sig := ed25519.Sign(k.secret, hash[:])
	trusted := "timestamp:1 file:SHA256SUMS"
	global := ed25519.Sign(k.secret, append(append([]byte{}, sig...), trusted...))
	line := append(append([]byte("ED"), k.id...), sig...)
	return []byte("untrusted comment: signature from minisign secret key\n" +
		base64.StdEncoding.EncodeToString(line) + "\n" +
		"trusted comment: " + trusted + "\n" +
		base64.StdEncoding.EncodeToString(global) + "\n")
}

func sum(content string) string {
	digest := sha256.Sum256([]byte(content))
	return hex.EncodeToString(digest[:])
}

// published serves one release: the manifest, its signature and the assets,
// and counts what was asked for.
type published struct {
	files     map[string][]byte
	requested []string
}

func (p *published) serve(t *testing.T) string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(r.URL.Path, "/")
		p.requested = append(p.requested, name)
		body, ok := p.files[name]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	return server.URL
}

const asset = "cappy-darwin-arm64"

func release(t *testing.T, key releaseKey, manifestFor, served string) (*published, selfupdate.Release) {
	t.Helper()
	manifest := []byte(sum(manifestFor) + "  " + asset + "\n" + sum("other") + "  cappy-linux-amd64\n")
	p := &published{files: map[string][]byte{
		selfupdate.ManifestName:  manifest,
		selfupdate.SignatureName: key.sign(manifest),
		asset:                    []byte(served),
	}}
	return p, selfupdate.Release{BaseURL: p.serve(t), Asset: asset, PublicKey: key.public, Client: http.DefaultClient}
}

func upgradeFrom(t *testing.T, r selfupdate.Release, svc selfupdate.Service) error {
	t.Helper()
	digest, err := r.Stage(context.Background(), svc.Staged())
	if err != nil {
		return err
	}
	svc.Digest = digest
	if _, err := svc.Prepare(context.Background()); err != nil {
		return err
	}
	return svc.Complete([]string{"cappy", "watch"})
}

func TestAReleaseSignedByTheKeyIsInstalledAndHandedOver(t *testing.T) {
	key := newReleaseKey(t, "releasek")
	_, r := release(t, key, "#!/bin/sh\nthe new cappy\n", "#!/bin/sh\nthe new cappy\n")
	check := &checker{}
	svc := service(t, check)
	write(t, svc.Live, "the old cappy")
	hand := svc.Handover.(*handover)

	if err := upgradeFrom(t, r, svc); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if got := read(t, svc.Live); got != "#!/bin/sh\nthe new cappy\n" {
		t.Errorf("live binary = %q, want the released one", got)
	}
	if check.checked == "" {
		t.Error("the candidate was installed without being checked")
	}
	if hand.path != svc.Live {
		t.Errorf("handed over to %q, want %q", hand.path, svc.Live)
	}
}

// The order is the test: a refusal must arrive before the candidate runs, so
// the checker — the first thing that executes it — is never reached, and no
// process is handed over.
func TestARefusedReleaseExecutesNothing(t *testing.T) {
	cases := map[string]func(t *testing.T) (selfupdate.Release, error){
		"tampered asset": func(t *testing.T) (selfupdate.Release, error) {
			_, r := release(t, newReleaseKey(t, "releasek"), "the published cappy", "a tampered cappy")
			return r, selfupdate.ErrWrongDigest
		},
		"manifest signed by another key": func(t *testing.T) (selfupdate.Release, error) {
			_, r := release(t, newReleaseKey(t, "releasek"), "cappy", "cappy")
			r.PublicKey = newReleaseKey(t, "releasek").public
			return r, selfupdate.ErrUnsigned
		},
		"manifest edited after signing": func(t *testing.T) (selfupdate.Release, error) {
			key := newReleaseKey(t, "releasek")
			p, r := release(t, key, "the published cappy", "a tampered cappy")
			p.files[selfupdate.ManifestName] = []byte(sum("a tampered cappy") + "  " + asset + "\n")
			return r, selfupdate.ErrUnsigned
		},
		"unsigned manifest": func(t *testing.T) (selfupdate.Release, error) {
			p, r := release(t, newReleaseKey(t, "releasek"), "cappy", "cappy")
			delete(p.files, selfupdate.SignatureName)
			return r, selfupdate.ErrUnsigned
		},
		"signature from another key id": func(t *testing.T) (selfupdate.Release, error) {
			key := newReleaseKey(t, "releasek")
			p, r := release(t, key, "cappy", "cappy")
			other := newReleaseKey(t, "otherkey")
			p.files[selfupdate.SignatureName] = other.sign(p.files[selfupdate.ManifestName])
			return r, selfupdate.ErrUnsigned
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			r, want := build(t)
			check := &checker{}
			svc := service(t, check)
			write(t, svc.Live, "the old cappy")
			hand := svc.Handover.(*handover)

			err := upgradeFrom(t, r, svc)
			if !errors.Is(err, want) {
				t.Fatalf("err = %v, want %v", err, want)
			}
			if check.checked != "" {
				t.Errorf("the refused candidate was run: %s", check.checked)
			}
			if hand.path != "" {
				t.Errorf("handed over to %s after a refusal", hand.path)
			}
			if got := read(t, svc.Live); got != "the old cappy" {
				t.Errorf("live binary = %q, want it untouched", got)
			}
			if _, err := os.Stat(svc.Staged()); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("a refused download was left staged at %s", svc.Staged())
			}
		})
	}
}

func TestAnUnsignedManifestIsRefusedBeforeTheAssetIsFetched(t *testing.T) {
	p, r := release(t, newReleaseKey(t, "releasek"), "cappy", "cappy")
	delete(p.files, selfupdate.SignatureName)
	svc := service(t, &checker{})

	if _, err := r.Stage(context.Background(), svc.Staged()); !errors.Is(err, selfupdate.ErrUnsigned) {
		t.Fatalf("err = %v, want ErrUnsigned", err)
	}
	for _, name := range p.requested {
		if name == asset {
			t.Error("the asset was downloaded for a manifest nobody signed")
		}
	}
}

func TestAReleaseWithoutThisPlatformsAssetSaysSo(t *testing.T) {
	_, r := release(t, newReleaseKey(t, "releasek"), "cappy", "cappy")
	r.Asset = "cappy-plan9-mips"
	svc := service(t, &checker{})

	if _, err := r.Stage(context.Background(), svc.Staged()); !errors.Is(err, selfupdate.ErrNoCandidate) {
		t.Fatalf("err = %v, want ErrNoCandidate", err)
	}
}

func TestARefusedFetchSaysWhatTheServerSaid(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "unavailable: GitHub answered 502 Bad Gateway", http.StatusServiceUnavailable)
	}))
	t.Cleanup(server.Close)
	r := selfupdate.Release{BaseURL: server.URL, Asset: asset, PublicKey: newReleaseKey(t, "releasek").public, Client: http.DefaultClient}

	_, err := r.Signed(context.Background())
	if err == nil || !strings.Contains(err.Error(), "GitHub answered 502 Bad Gateway") {
		t.Fatalf("err = %v, want the server's words", err)
	}
}

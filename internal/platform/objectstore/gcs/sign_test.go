package gcs_test

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
)

// recordingSigner signs with a fixed signature and keeps what it was given.
type recordingSigner struct{ signed string }

func (r *recordingSigner) Email(context.Context) (string, error) {
	return "mario-job@example-project.iam.gserviceaccount.com", nil
}

func (r *recordingSigner) SignBlob(_ context.Context, payload []byte) ([]byte, error) {
	r.signed = string(payload)
	return []byte{0xde, 0xad, 0xbe, 0xef}, nil
}

var (
	_ objectstore.URLSigner       = (*gcs.Store)(nil)
	_ objectstore.UploadURLSigner = (*gcs.Store)(nil)
)

// The canonical request and its string-to-sign are V4's, spelled out here by
// hand: prefix applied, the object's slashes literal and its space encoded,
// the query sorted and encoded, host the one signed header.
func TestASignedURLIsV4OverTheHostHeaderUnderThePrefix(t *testing.T) {
	signer := &recordingSigner{}
	store := gcs.New("corpus", gcs.WithPrefix("mario/"), gcs.WithSigner(signer))
	at := time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC)

	got, err := store.SignedURLAt(context.Background(), "intake/zotero/a paper.pdf", 15*time.Minute, at)
	if err != nil {
		t.Fatal(err)
	}
	query := "X-Goog-Algorithm=GOOG4-RSA-SHA256" +
		"&X-Goog-Credential=mario-job%40example-project.iam.gserviceaccount.com%2F20261101%2Fauto%2Fstorage%2Fgoog4_request" +
		"&X-Goog-Date=20261101T093000Z&X-Goog-Expires=900&X-Goog-SignedHeaders=host"
	path := "/corpus/mario/intake/zotero/a%20paper.pdf"
	if want := "https://storage.googleapis.com" + path + "?" + query + "&X-Goog-Signature=deadbeef"; got != want {
		t.Errorf("SignedURL =\n%s\nwant\n%s", got, want)
	}
	// sha256 of "GET\n<path>\n<query>\nhost:storage.googleapis.com\n\nhost\nUNSIGNED-PAYLOAD".
	wantSigned := "GOOG4-RSA-SHA256\n20261101T093000Z\n20261101/auto/storage/goog4_request\n" +
		canonicalHash("GET\n"+path+"\n"+query+"\nhost:storage.googleapis.com\n\nhost\nUNSIGNED-PAYLOAD")
	if signer.signed != wantSigned {
		t.Errorf("string to sign =\n%s\nwant\n%s", signer.signed, wantSigned)
	}
}

// An upload URL is the same signature over PUT, so GCS takes the bytes a
// client PUTs to it and nothing a GET of it asks.
func TestAnUploadURLIsSignedOverPut(t *testing.T) {
	signer := &recordingSigner{}
	store := gcs.New("corpus", gcs.WithPrefix("mario/"), gcs.WithSigner(signer))
	at := time.Date(2026, 11, 1, 9, 30, 0, 0, time.UTC)
	got, err := store.SignedUploadURLAt(context.Background(), "teamvault/lfs/ab", 15*time.Minute, at)
	if err != nil {
		t.Fatal(err)
	}
	query := "X-Goog-Algorithm=GOOG4-RSA-SHA256" +
		"&X-Goog-Credential=mario-job%40example-project.iam.gserviceaccount.com%2F20261101%2Fauto%2Fstorage%2Fgoog4_request" +
		"&X-Goog-Date=20261101T093000Z&X-Goog-Expires=900&X-Goog-SignedHeaders=host"
	path := "/corpus/mario/teamvault/lfs/ab"
	if want := "https://storage.googleapis.com" + path + "?" + query + "&X-Goog-Signature=deadbeef"; got != want {
		t.Errorf("SignedUploadURL =\n%s\nwant\n%s", got, want)
	}
	if !strings.HasSuffix(signer.signed, canonicalHash("PUT\n"+path+"\n"+query+"\nhost:storage.googleapis.com\n\nhost\nUNSIGNED-PAYLOAD")) {
		t.Errorf("string to sign is not over PUT:\n%s", signer.signed)
	}
}

func TestAStoreWithNoSignerOrAnUnboundedTTLSignsNothing(t *testing.T) {
	if _, err := gcs.New("corpus").SignedURL(context.Background(), "k", time.Minute); !errors.Is(err, gcs.ErrNoSigner) {
		t.Errorf("no signer: error = %v, want ErrNoSigner", err)
	}
	store := gcs.New("corpus", gcs.WithSigner(&recordingSigner{}))
	if _, err := store.SignedURL(context.Background(), "k", 8*24*time.Hour); err == nil {
		t.Error("an eight-day URL was signed, past V4's seven")
	}
}

func TestTheIAMSignerSignsAsTheRuntimesOwnAccount(t *testing.T) {
	var gotPayload, gotAuth, gotPath, gotFlavor string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			gotFlavor = r.Header.Get("Metadata-Flavor")
			_, _ = w.Write([]byte("job@p.iam.gserviceaccount.com"))
		case http.MethodPost:
			gotPath, gotAuth = r.URL.Path, r.Header.Get("Authorization")
			var body struct{ Payload string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			gotPayload = body.Payload
			_ = json.NewEncoder(w).Encode(map[string]string{"keyId": "k", "signedBlob": base64.StdEncoding.EncodeToString([]byte("sig"))})
		}
	}))
	defer srv.Close()

	signer := gcs.NewIAMSigner(gcs.StaticTokens("tok"),
		gcs.WithIAMEndpoints(srv.URL+"/email", srv.URL+"/v1/projects/-/serviceAccounts/%s:signBlob"),
		gcs.WithIAMHTTPClient(srv.Client()))
	sig, err := signer.SignBlob(context.Background(), []byte("to sign"))
	if err != nil {
		t.Fatal(err)
	}
	if string(sig) != "sig" || gotAuth != "Bearer tok" || gotFlavor != "Google" ||
		gotPath != "/v1/projects/-/serviceAccounts/job@p.iam.gserviceaccount.com:signBlob" ||
		gotPayload != base64.StdEncoding.EncodeToString([]byte("to sign")) {
		t.Errorf("sig %q auth %q flavor %q path %q payload %q", sig, gotAuth, gotFlavor, gotPath, gotPayload)
	}
}

func TestAnUngrantedSignerIsARefusalInWords(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = w.Write([]byte("job@p.iam.gserviceaccount.com"))
			return
		}
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"error":{"message":"Permission 'iam.serviceAccounts.signBlob' denied"}}`))
	}))
	defer srv.Close()
	signer := gcs.NewIAMSigner(gcs.StaticTokens("tok"),
		gcs.WithIAMEndpoints(srv.URL+"/email", srv.URL+"/%s:signBlob"), gcs.WithIAMHTTPClient(srv.Client()))
	_, err := gcs.New("corpus", gcs.WithSigner(signer)).SignedURL(context.Background(), "k", time.Minute)
	if err == nil || !strings.Contains(err.Error(), "(403)") || !strings.Contains(err.Error(), "signBlob' denied") {
		t.Errorf("error = %v, want the 403 and IAM's words", err)
	}
}

func canonicalHash(request string) string {
	sum := sha256.Sum256([]byte(request))
	return hex.EncodeToString(sum[:])
}

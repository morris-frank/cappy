package gitremote_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/teamvault/adapter/gitremote"
)

// bucket stands in for GCS: objects by key, and a server the URLs it signs
// GET and PUT on.
type bucket struct {
	mu      sync.Mutex
	objects map[string][]byte
	srv     *httptest.Server
}

func newBucket(t *testing.T) *bucket {
	b := &bucket{objects: map[string][]byte{}}
	b.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.URL.Path, "/")
		b.mu.Lock()
		defer b.mu.Unlock()
		switch r.Method {
		case http.MethodPut:
			if _, taken := b.objects[key]; taken {
				http.Error(w, "create only", http.StatusForbidden)
				return
			}
			b.objects[key], _ = io.ReadAll(r.Body)
		case http.MethodGet:
			data, ok := b.objects[key]
			if !ok {
				http.NotFound(w, r)
				return
			}
			_, _ = w.Write(data)
		}
	}))
	t.Cleanup(b.srv.Close)
	return b
}

func (b *bucket) Open(_ context.Context, key string) (objectstore.Blob, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	data, ok := b.objects[key]
	if !ok {
		return objectstore.Blob{}, objectstore.ErrNotFound
	}
	return objectstore.Blob{ReadSeekCloser: nopSeekCloser{bytes.NewReader(data)}, Size: int64(len(data))}, nil
}

func (b *bucket) SignedURL(_ context.Context, key string, _ time.Duration) (string, error) {
	return b.srv.URL + "/" + key, nil
}

func (b *bucket) SignedUploadURL(_ context.Context, key string, _ time.Duration) (string, error) {
	return b.srv.URL + "/" + key, nil
}

type nopSeekCloser struct{ *bytes.Reader }

func (nopSeekCloser) Close() error { return nil }

// lfsServer is the LFS API at <url>/info/lfs, its caller the test header's.
func lfsServer(t *testing.T, b *bucket) string {
	t.Helper()
	caller := func(r *http.Request) (string, bool) {
		c := r.Header.Get(callerHeader)
		return c, c != ""
	}
	var srv *httptest.Server
	lfs := gitremote.NewLFS(b, "teamvault/lfs/", caller, func(*http.Request) string { return srv.URL + "/info/lfs/verify" }, slog.New(slog.DiscardHandler))
	srv = httptest.NewServer(http.StripPrefix("/info/lfs", lfs))
	t.Cleanup(srv.Close)
	return srv.URL
}

func oidOf(data string) string {
	sum := sha256.Sum256([]byte(data))
	return hex.EncodeToString(sum[:])
}

// git-lfs itself pushes a recording into the bucket and a fresh clone gets
// it back, its bytes never passing through the API.
func TestGitLFSPushesAndPullsThroughTheBucket(t *testing.T) {
	if _, err := exec.LookPath("git-lfs"); err != nil {
		t.Skip("git-lfs is not installed")
	}
	b := newBucket(t)
	api := lfsServer(t, b)
	root := t.TempDir()
	bare := filepath.Join(root, "vault.git")
	git(t, root, "", "init", "--quiet", "--bare", "--initial-branch=main", bare)

	work := filepath.Join(root, "work")
	git(t, root, "", "init", "--quiet", "--initial-branch=main", work)
	git(t, work, "", "lfs", "install", "--local")
	git(t, work, "", "config", "lfs.url", api+"/info/lfs")
	if err := os.WriteFile(filepath.Join(work, ".gitattributes"), []byte("*.mp3 filter=lfs diff=lfs merge=lfs -text\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, work, "", "add", ".gitattributes")
	audio := "a recording\n"
	commitAs(t, work, "ada@acme.example", "talk.mp3", audio)
	git(t, work, "ada@acme.example", "push", "--quiet", bare, "main")
	if got := string(b.objects["teamvault/lfs/"+oidOf(audio)]); got != audio {
		t.Fatalf("the bucket holds %q", got)
	}

	clone := filepath.Join(root, "clone")
	git(t, root, "", "clone", "--quiet", bare, clone)
	git(t, clone, "", "lfs", "install", "--local")
	git(t, clone, "", "config", "lfs.url", api+"/info/lfs")
	git(t, clone, "bob@acme.example", "lfs", "pull")
	if got, _ := os.ReadFile(filepath.Join(clone, "talk.mp3")); string(got) != audio {
		t.Fatalf("the clone holds %q", got)
	}
}

func batch(t *testing.T, api, caller, operation string, objects ...map[string]any) (int, map[string]any) {
	return batchWith(t, api, caller, "", operation, objects...)
}

func batchWith(t *testing.T, api, caller, auth, operation string, objects ...map[string]any) (int, map[string]any) {
	t.Helper()
	body, _ := json.Marshal(map[string]any{"operation": operation, "objects": objects})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, api+"/info/lfs/objects/batch", bytes.NewReader(body))
	if caller != "" {
		req.Header.Set(callerHeader, caller)
	}
	if auth != "" {
		req.Header.Set("Authorization", auth)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = res.Body.Close() }()
	var out map[string]any
	_ = json.NewDecoder(res.Body).Decode(&out)
	return res.StatusCode, out
}

// Nobody verified gets nothing; an object nobody uploaded is a 404 on its
// own line; one held is no upload.
func TestTheBatchAnswersPerObject(t *testing.T) {
	b := newBucket(t)
	api := lfsServer(t, b)
	held := "held\n"
	b.objects["teamvault/lfs/"+oidOf(held)] = []byte(held)

	if code, _ := batch(t, api, "", "download"); code != http.StatusUnauthorized {
		t.Fatalf("nobody got %d", code)
	}
	_, out := batch(t, api, "ada@acme.example", "download", map[string]any{"oid": oidOf("absent"), "size": 6})
	if e := out["objects"].([]any)[0].(map[string]any)["error"].(map[string]any); e["code"] != float64(404) {
		t.Fatalf("an absent download answered %v", out)
	}
	_, out = batch(t, api, "ada@acme.example", "upload", map[string]any{"oid": oidOf(held), "size": len(held)})
	if o := out["objects"].([]any)[0].(map[string]any); o["actions"] != nil || o["error"] != nil {
		t.Fatalf("a held upload answered %v", o)
	}
}

// Verify refuses an object whose bytes do not hash to its name.
func TestVerifyRefusesBytesThatAreNotTheirOid(t *testing.T) {
	b := newBucket(t)
	api := lfsServer(t, b)
	oid := oidOf("claimed")
	b.objects["teamvault/lfs/"+oid] = []byte("swapped")
	body, _ := json.Marshal(map[string]any{"oid": oid, "size": 7})
	req, _ := http.NewRequestWithContext(t.Context(), http.MethodPost, api+"/info/lfs/verify", bytes.NewReader(body))
	req.Header.Set(callerHeader, "ada@acme.example")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = res.Body.Close()
	if res.StatusCode != http.StatusUnprocessableEntity {
		t.Fatalf("a mismatched object verified %d", res.StatusCode)
	}
}

// git-lfs sends verify only the headers its action names, never its
// credential, so the action carries the batch's own.
func TestAnUploadsVerifyCarriesTheBatchsCredential(t *testing.T) {
	api := lfsServer(t, newBucket(t))
	_, out := batchWith(t, api, "ada@acme.example", "Bearer t0ken", "upload", map[string]any{"oid": oidOf("new"), "size": 3})
	verify := out["objects"].([]any)[0].(map[string]any)["actions"].(map[string]any)["verify"].(map[string]any)
	if h, _ := verify["header"].(map[string]any); h["Authorization"] != "Bearer t0ken" {
		t.Fatalf("verify action %v", verify)
	}
}

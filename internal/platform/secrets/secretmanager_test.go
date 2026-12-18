package secrets_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/secrets"
)

type staticTokens string

func (s staticTokens) Token(context.Context) (string, error) { return string(s), nil }

// secretManager answers versions/latest:access for the ids it holds and 404
// for any other, as Secret Manager does, counting what it was asked.
func secretManager(t *testing.T, held map[string]string) (*secrets.SecretManager, *[]string) {
	t.Helper()
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q, want the metadata server's token", got)
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/projects/example-project/secrets/"), "/versions/latest:access")
		asked = append(asked, id)
		value, ok := held[id]
		if !ok {
			http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
			return
		}
		_, _ = fmt.Fprintf(w, `{"payload":{"data":%q}}`, base64.StdEncoding.EncodeToString([]byte(value+"\n")))
	}))
	t.Cleanup(srv.Close)
	return secrets.NewSecretManager("example-project", staticTokens("tok"), secrets.WithBaseURL(srv.URL)), &asked
}

func TestFillEnvSetsAnUnsetKeyFromItsSecret(t *testing.T) {
	t.Setenv("CAPPY_TEST_FILLED", "")
	_ = os.Unsetenv("CAPPY_TEST_FILLED")
	store, _ := secretManager(t, map[string]string{"mario-test-filled": "from-secret-manager"})

	if err := secrets.FillEnv(t.Context(), store, map[string]string{"CAPPY_TEST_FILLED": "mario-test-filled"}); err != nil {
		t.Fatalf("FillEnv: %v", err)
	}
	if got := os.Getenv("CAPPY_TEST_FILLED"); got != "from-secret-manager" {
		t.Errorf("CAPPY_TEST_FILLED = %q, want the secret's value, trimmed", got)
	}
}

func TestFillEnvLeavesAKeyTheEnvironmentSets(t *testing.T) {
	t.Setenv("CAPPY_TEST_SET", "from-env")
	store, asked := secretManager(t, map[string]string{"mario-test-set": "from-secret-manager"})

	if err := secrets.FillEnv(t.Context(), store, map[string]string{"CAPPY_TEST_SET": "mario-test-set"}); err != nil {
		t.Fatalf("FillEnv: %v", err)
	}
	if got := os.Getenv("CAPPY_TEST_SET"); got != "from-env" {
		t.Errorf("CAPPY_TEST_SET = %q, want the environment to win", got)
	}
	if len(*asked) != 0 {
		t.Errorf("asked Secret Manager for %v, want nothing for a set key", *asked)
	}
}

func TestFillEnvLeavesAMissingSecretUnset(t *testing.T) {
	t.Setenv("CAPPY_TEST_MISSING", "")
	_ = os.Unsetenv("CAPPY_TEST_MISSING")
	store, _ := secretManager(t, nil)

	err := secrets.FillEnv(t.Context(), store, map[string]string{"CAPPY_TEST_MISSING": "mario-test-missing"})
	if !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("FillEnv error = %v, want one matching ErrNotFound", err)
	}
	if _, set := os.LookupEnv("CAPPY_TEST_MISSING"); set {
		t.Error("CAPPY_TEST_MISSING is set, want a 404 to leave it unset")
	}
}

func TestOnGCEIsFalseWhereNoMetadataServerAnswers(t *testing.T) {
	// A server that answers without Google's flavour header is not one.
	impostor := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	t.Cleanup(impostor.Close)
	gone := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	gone.Close()

	for _, url := range []string{impostor.URL, gone.URL} {
		if secrets.OnGCE(t.Context(), url) {
			t.Errorf("OnGCE(%s) = true, want false", url)
		}
	}

	google := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") == "Google" {
			w.Header().Set("Metadata-Flavor", "Google")
		}
	}))
	t.Cleanup(google.Close)
	if !secrets.OnGCE(t.Context(), google.URL) {
		t.Error("OnGCE = false against a metadata server, want true")
	}
}

func TestValueNeverFormatsItsBytes(t *testing.T) {
	v := secrets.Value("hunter2")
	for _, s := range []string{fmt.Sprint(v), fmt.Sprintf("%v %+v %#v %s %q", v, v, v, v, v)} {
		if strings.Contains(s, "hunter2") {
			t.Errorf("formatted %q, want the value redacted", s)
		}
	}
}

// writableSecretManager answers create, addVersion, delete and access as
// Secret Manager does, keeping each secret's versions in order.
func writableSecretManager(t *testing.T) (*secrets.SecretManager, map[string][]string) {
	t.Helper()
	held := map[string][]string{}
	const root = "/v1/projects/example-project/secrets"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer tok" {
			t.Errorf("Authorization = %q, want the metadata server's token", got)
		}
		path := strings.TrimPrefix(r.URL.Path, root)
		switch {
		case r.Method == http.MethodPost && path == "":
			id := r.URL.Query().Get("secretId")
			if _, ok := held[id]; ok {
				http.Error(w, `{"error":{"code":409}}`, http.StatusConflict)
				return
			}
			held[id] = nil
		case r.Method == http.MethodPost && strings.HasSuffix(path, ":addVersion"):
			id := strings.TrimSuffix(strings.TrimPrefix(path, "/"), ":addVersion")
			if _, ok := held[id]; !ok {
				http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
				return
			}
			var body struct {
				Payload struct {
					Data string `json:"data"`
				} `json:"payload"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Fatalf("addVersion body: %v", err)
			}
			data, _ := base64.StdEncoding.DecodeString(body.Payload.Data)
			held[id] = append(held[id], string(data))
		case r.Method == http.MethodDelete:
			id := strings.TrimPrefix(path, "/")
			if _, ok := held[id]; !ok {
				http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
				return
			}
			delete(held, id)
		case r.Method == http.MethodGet && path == "":
			var names []string
			for id := range held {
				names = append(names, fmt.Sprintf(`{"name":"projects/123/secrets/%s"}`, id))
			}
			slices.Sort(names)
			_, _ = fmt.Fprintf(w, `{"secrets":[%s]}`, strings.Join(names, ","))
			return
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/versions/latest:access"):
			versions := held[strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/versions/latest:access")]
			if len(versions) == 0 {
				http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
				return
			}
			_, _ = fmt.Fprintf(w, `{"payload":{"data":%q}}`, base64.StdEncoding.EncodeToString([]byte(versions[len(versions)-1])))
			return
		case r.Method == http.MethodGet && strings.HasSuffix(path, "/versions/latest"):
			if len(held[strings.TrimSuffix(strings.TrimPrefix(path, "/"), "/versions/latest")]) == 0 {
				http.Error(w, `{"error":{"code":404}}`, http.StatusNotFound)
				return
			}
			_, _ = io.WriteString(w, `{"name":"v","createTime":"2026-10-11T09:30:00.123456Z","state":"ENABLED"}`)
			return
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL)
			http.Error(w, "", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, `{}`)
	}))
	t.Cleanup(srv.Close)
	return secrets.NewSecretManager("example-project", staticTokens("tok"), secrets.WithBaseURL(srv.URL)), held
}

func TestPutCreatesAnAbsentSecretThenAddsAVersion(t *testing.T) {
	store, held := writableSecretManager(t)

	if err := store.Put(t.Context(), "mario-test-token", "first"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got := held["mario-test-token"]; len(got) != 1 || got[0] != "first" {
		t.Errorf("versions = %v, want the secret created with one version", got)
	}
	if got, err := store.Access(t.Context(), "mario-test-token"); err != nil || got != "first" {
		t.Errorf("Access = %v, %v, want what Put wrote", got, err)
	}
}

func TestPutOverAHeldSecretReplacesItsLatestVersion(t *testing.T) {
	store, held := writableSecretManager(t)

	for _, v := range []secrets.Value{"first", "second"} {
		if err := store.Put(t.Context(), "mario-test-token", v); err != nil {
			t.Fatalf("Put: %v", err)
		}
	}
	if got := held["mario-test-token"]; len(got) != 2 {
		t.Errorf("versions = %v, want a second version on the same secret", got)
	}
	if got, _ := store.Access(t.Context(), "mario-test-token"); got != "second" {
		t.Error("Access read an older version, want the replacement")
	}
}

func TestDeleteLeavesNothingToAccess(t *testing.T) {
	store, _ := writableSecretManager(t)
	if err := store.Put(t.Context(), "mario-test-token", "first"); err != nil {
		t.Fatalf("Put: %v", err)
	}

	if err := store.Delete(t.Context(), "mario-test-token"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Access(t.Context(), "mario-test-token"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("Access after Delete = %v, want ErrNotFound", err)
	}
	if err := store.Delete(t.Context(), "mario-test-token"); err != nil {
		t.Errorf("Delete of an absent secret = %v, want nil", err)
	}
}

func TestCreatedIsTheLatestVersionsTimeAndNotFoundOnceDeleted(t *testing.T) {
	store, _ := writableSecretManager(t)
	if _, err := store.Created(t.Context(), "mario-test-token"); !errors.Is(err, secrets.ErrNotFound) {
		t.Errorf("Created of an absent secret = %v, want ErrNotFound", err)
	}
	if err := store.Put(t.Context(), "mario-test-token", "first"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if got, err := store.Created(t.Context(), "mario-test-token"); err != nil || !got.Equal(time.Date(2026, 10, 11, 9, 30, 0, 123456000, time.UTC)) {
		t.Errorf("Created = %v, %v, want the version's createTime", got, err)
	}
}

func TestListIsTheIDsStartingWithThePrefix(t *testing.T) {
	store, _ := writableSecretManager(t)
	for _, id := range []string{"mario-worker-claude-token-b", "mario-worker-claude-token-a", "mario-worker-github-token", "x-mario-worker-claude-token-c"} {
		if err := store.Put(t.Context(), id, "v"); err != nil {
			t.Fatal(err)
		}
	}
	got, err := store.List(t.Context(), "mario-worker-claude-token-")
	if err != nil || strings.Join(got, ",") != "mario-worker-claude-token-a,mario-worker-claude-token-b" {
		t.Errorf("List = %v, %v", got, err)
	}
}

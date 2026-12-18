package adapter_test

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// serveSlice stands in for the metadata server and `cappy-corpus serve`'s
// /slice, answering only the token the one minted, and refusing with status
// any request when it is set.
func serveSlice(t *testing.T, status int) (*httptest.Server, *[]string) {
	t.Helper()
	var asked []string
	mux := http.NewServeMux()
	mux.HandleFunc("/identity", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Metadata-Flavor") != "Google" || r.URL.Query().Get("audience") != "/projects/1/corpus" {
			http.Error(w, "no", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "worker-token\n")
	})
	mux.HandleFunc("/slice", func(w http.ResponseWriter, r *http.Request) {
		if status != 0 {
			http.Error(w, "only [serve] slice_reader names an owner", status)
			return
		}
		if r.Header.Get("Authorization") != "Bearer worker-token" {
			http.Error(w, "unverified", http.StatusUnauthorized)
			return
		}
		q := r.URL.Query()
		asked = append(asked, q.Get("owner"))
		switch q.Get("key") {
		case "":
			_, _ = io.WriteString(w, `{"captures":[{"key":"intake/teams/a"}],"documents":[{"hash":"sha256:a","parts":[]}]}`)
		case "sha256:a":
			_, _ = io.WriteString(w, "meeting")
		case "intake/teams/a":
			_, _ = io.WriteString(w, "turns")
		default:
			http.NotFound(w, r)
		}
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	return server, &asked
}

// The client fetches the owner's listing and every object in it with the
// worker's own ID token, staged under its directory until removed.
func TestTheSliceClientStagesWhatServeListsForTheOwner(t *testing.T) {
	server, asked := serveSlice(t, 0)
	staging := t.TempDir()
	client := adapter.NewSliceClient(server.URL, "/projects/1/corpus", staging,
		adapter.WithHTTPClient(server.Client()), adapter.WithMetadataURL(server.URL+"/identity"))
	staged, err := client.StageSlice(context.Background(), "ada@example.org")
	if err != nil {
		t.Fatal(err)
	}
	want := []domain.SliceFile{{Key: "sha256:a", Size: 7}, {Key: "intake/teams/a", Size: 5}}
	if !reflect.DeepEqual(staged.Files, want) {
		t.Errorf("files = %+v, want %+v", staged.Files, want)
	}
	if data, _ := io.ReadAll(staged.Bytes); string(data) != "meetingturns" {
		t.Errorf("bytes = %q", data)
	}
	for _, owner := range *asked {
		if owner != "ada@example.org" {
			t.Errorf("asked for %q's slice", owner)
		}
	}
	staged.Remove()
	if left, _ := os.ReadDir(staging); len(left) != 0 {
		t.Errorf("staging left %v", left)
	}
}

// A refusal stages nothing and says what refused.
func TestARefusedSliceStagesNothing(t *testing.T) {
	server, _ := serveSlice(t, http.StatusForbidden)
	staging := t.TempDir()
	client := adapter.NewSliceClient(server.URL, "/projects/1/corpus", staging,
		adapter.WithHTTPClient(server.Client()), adapter.WithMetadataURL(server.URL+"/identity"))
	_, err := client.StageSlice(context.Background(), "ada@example.org")
	if err == nil || !strings.Contains(err.Error(), "serve refused (403)") {
		t.Errorf("err = %v, want serve's refusal", err)
	}
	if left, _ := os.ReadDir(staging); len(left) != 0 {
		t.Errorf("staging left %v", left)
	}
}

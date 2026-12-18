package adapter_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/adapter"
	"github.com/morris-frank/cappy/internal/workloop/app"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// mainRunsFixtures are morris-frank/cappy's own responses, fetched with `gh api`
// and trimmed to the fields read: one directory per head, its runs.json the
// runs list and a jobs-<id>.json per run.
const mainRunsFixtures = "../../../testdata/workloop/mainruns"

// githubFixture answers as GitHub would for the head in dir, refusing any
// request that is not an authenticated GET for main's completed runs.
func githubFixture(t *testing.T, dir string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+originToken {
			t.Errorf("request = %s with Authorization %q", r.Method, r.Header.Get("Authorization"))
		}
		name := "runs.json"
		if rest, ok := strings.CutPrefix(r.URL.Path, "/repos/morris-frank/cappy/actions/runs/"); ok {
			name = "jobs-" + strings.TrimSuffix(rest, "/jobs") + ".json"
		} else if q := r.URL.Query(); r.URL.Path != "/repos/morris-frank/cappy/actions/runs" ||
			q.Get("branch") != "main" || q.Get("status") != "completed" || q.Get("head_sha") == "" {
			t.Errorf("unexpected request %s", r.URL)
		}
		body, err := os.ReadFile(filepath.Join(mainRunsFixtures, dir, name))
		if err != nil {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestMainHeadHealthReadsRealRuns(t *testing.T) {
	for _, tc := range []struct {
		dir, sha, want string
		runs           int
	}{
		// darwin.yml green beside release.yml green.
		{"green", "3a650f7dfd96d68d36933ed3b10bea2434a6fce9", "green", 2},
		// ci.yml's definition of done failed; release.yml's red says nothing.
		{"real", "cd5a4273552b6347c748d74f56248bf67099f32d", "real", 2},
		// The spending limit refused every runner before a step ran.
		{"infra", "eab11656fa00c7caaf2cc53c4844c1eae1b5a538", "infra", 2},
		// Release ran green, and nothing checked the code: never green.
		{"release-only", "eedda93b73ee7d4dda5b7cbfa39668b96d2f2d16", "not run", 1},
		{"not-run", "0000000000000000000000000000000000000000", "not run", 0},
	} {
		srv := githubFixture(t, tc.dir)
		origin := adapter.NewOrigin(t.TempDir(), "morris-frank", "cappy", func() string { return originToken },
			adapter.WithOriginAPI(srv.URL), adapter.WithHTTPClient(srv.Client()))
		h, err := app.ReadHeadHealth(context.Background(), origin, tc.sha)
		if err != nil {
			t.Fatalf("%s: %v", tc.dir, err)
		}
		if h.String() != tc.want || len(h.Runs) != tc.runs {
			t.Errorf("%s: health %q over %d runs, want %q over %d", tc.dir, h, len(h.Runs), tc.want, tc.runs)
		}
		for _, r := range h.Runs {
			if !r.Read || len(r.Jobs) == 0 {
				t.Errorf("%s: %s handed on with its jobs unread", tc.dir, r.Path)
			}
		}
	}
}

// The real head's failure is named from the run's page, job and check step.
func TestMainRunsNameARealFailuresRunJobAndStep(t *testing.T) {
	srv := githubFixture(t, "real")
	origin := adapter.NewOrigin(t.TempDir(), "morris-frank", "cappy", func() string { return originToken },
		adapter.WithOriginAPI(srv.URL), adapter.WithHTTPClient(srv.Client()))
	h, err := app.ReadHeadHealth(context.Background(), origin, "cd5a4273552b6347c748d74f56248bf67099f32d")
	if err != nil {
		t.Fatal(err)
	}
	f, ok := domain.RealFailureOf(h.Runs)
	want := domain.RealFailure{
		URL: "https://github.com/morris-frank/cappy/actions/runs/39005724329",
		Job: "check", Step: "Run the repository definition of done",
	}
	if !ok || f != want {
		t.Errorf("failure = %+v, %v; want %+v", f, ok, want)
	}
}

// A refused runs list and a refused jobs list are each an error, never a head
// that ran nothing, and no token or GitHub coordinate asks anything.
func TestMainRunsThatCouldNotBeReadAreAnErrorAndNeverNotRun(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/jobs") || strings.HasPrefix(r.URL.Path, "/refused") {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		body, _ := os.ReadFile(filepath.Join(mainRunsFixtures, "green", "runs.json"))
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	for name, origin := range map[string]adapter.Origin{
		"no token":      adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return "" }, adapter.WithOriginAPI(srv.URL), adapter.WithHTTPClient(srv.Client())),
		"no repository": adapter.NewOrigin(t.TempDir(), "", "", func() string { return originToken }, adapter.WithOriginAPI(srv.URL), adapter.WithHTTPClient(srv.Client())),
		"runs refused":  adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return originToken }, adapter.WithOriginAPI(srv.URL+"/refused"), adapter.WithHTTPClient(srv.Client())),
		"jobs refused":  adapter.NewOrigin(t.TempDir(), "o", "n", func() string { return originToken }, adapter.WithOriginAPI(srv.URL), adapter.WithHTTPClient(srv.Client())),
	} {
		h, err := app.ReadHeadHealth(context.Background(), origin, "3a650f7dfd96d68d36933ed3b10bea2434a6fce9")
		if err == nil || h.NotRun || h.Health != domain.MainUnknown {
			t.Errorf("%s: %q, %v; want unknown and an error", name, h, err)
		}
		if err != nil && strings.Contains(err.Error(), originToken) {
			t.Errorf("%s: the error carries the token", name)
		}
	}
}

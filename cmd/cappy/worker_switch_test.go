package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// listening is a worker that keeps every method it heard.
type listening struct {
	mu    sync.Mutex
	heard []string
}

func (l *listening) serve(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		l.heard = append(l.heard, r.Method+" "+r.URL.Path)
		l.mu.Unlock()
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func (l *listening) methods() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, h := range l.heard {
		out = append(out, strings.Fields(h)[0])
	}
	return out
}

// twoWorkers is a data root whose config.toml lists a local worker and a
// hosted one, and nothing else.
func twoWorkers(t *testing.T, local, hosted string) (dir string, cfg []byte) {
	t.Helper()
	dir = t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", dir)
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envWorkerURL, "")
	t.Setenv(envWorkerToken, "")
	cfg = []byte("[[workers]]\nname = \"local\"\nurl = \"" + local + "\"\n\n[[workers]]\nname = \"hosted\"\nurl = \"" + hosted + "\"\niap = true\n")
	if err := os.WriteFile(filepath.Join(dir, "config.toml"), cfg, 0o600); err != nil {
		t.Fatal(err)
	}
	return dir, cfg
}

func cappy(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errs bytes.Buffer
	code = execute(args, &out, &errs)
	return code, out.String(), errs.String()
}

// The switch writes cappy's choice and nothing else: config.toml is the
// operator's and stays as written, and neither worker is asked to do
// anything — at most asked whether it is there.
func TestTheSwitchWritesOnlyCappysChoice(t *testing.T) {
	local, hosted := &listening{}, &listening{}
	dir, cfg := twoWorkers(t, local.serve(t), hosted.serve(t))

	code, stdout, stderr := cappy(t, "worker", "hosted")
	if code != cli.ExitOK {
		t.Fatalf("worker hosted = %d; stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "hosted") {
		t.Errorf("stdout = %q, want the worker now sent to named", stdout)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"cappy-worker", "config.toml"}) {
		t.Errorf("the data root holds %v, want config.toml and the choice alone", names)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "config.toml")); !bytes.Equal(got, cfg) {
		t.Errorf("config.toml was rewritten:\n%s", got)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, workerChoiceFile)); strings.TrimSpace(string(got)) != "hosted" {
		t.Errorf("the choice holds %q, want hosted", got)
	}
	for name, l := range map[string]*listening{"local": local, "hosted": hosted} {
		for _, m := range l.methods() {
			if m != http.MethodGet {
				t.Errorf("the switch sent %s a %s", name, m)
			}
		}
	}

	set, err := loadWorkerSet(os.Getenv)
	if err != nil || set.active().name != "hosted" {
		t.Errorf("the active worker after the switch is %q, %v", set.active().name, err)
	}
}

// A worker that is not answering is said in words, at the switch and at
// the next call, which is exit 4 naming it.
func TestAnUnreachableWorkerIsSaidInWordsAtTheSwitch(t *testing.T) {
	local := &listening{}
	twoWorkers(t, local.serve(t), noWorker(t))
	t.Setenv(envWorkerURL, "")

	code, stdout, stderr := cappy(t, "worker", "hosted")
	if code != cli.ExitOK || !strings.Contains(stdout+stderr, "hosted is not answering") {
		t.Fatalf("worker hosted = %d; stdout %q stderr %q, want the switch made and the silence said", code, stdout, stderr)
	}
	code, _, stderr = cappy(t, "launch", "--report")
	if code != cli.ExitDependencyUnavailable || !strings.Contains(stderr, "hosted") || !strings.Contains(stderr, "not answering") {
		t.Errorf("launch = %d; stderr %q, want exit 4 naming the worker", code, stderr)
	}
}

// Bare, the verb lists the workers and marks the one cappy sends to; a name
// no entry carries is exit 2, and a pinned worker refuses a switch.
func TestTheVerbListsTheWorkersAndRefusesWhatItCannotSwitch(t *testing.T) {
	local := &listening{}
	twoWorkers(t, local.serve(t), "https://worker.example.com")

	code, stdout, stderr := cappy(t, "worker")
	if code != cli.ExitOK || !strings.Contains(stdout, "local") || !strings.Contains(stdout, "hosted") || !strings.Contains(stdout, "active") {
		t.Fatalf("worker = %d; stdout %q stderr %q", code, stdout, stderr)
	}
	if code, _, _ := cappy(t, "worker", "elsewhere"); code != cli.ExitInvalidInvocation {
		t.Errorf("an unlisted name = %d, want 2", code)
	}
	t.Setenv(envWorkerURL, "http://127.0.0.1:1")
	if code, _, stderr := cappy(t, "worker", "hosted"); code != cli.ExitConflict || !strings.Contains(stderr, envWorkerURL) {
		t.Errorf("a pinned switch = %d; stderr %q, want 5 naming the pin", code, stderr)
	}
}

// With no worker configured, the board's W offers nothing to switch to: the hosted worker is the only one, and no
// local one is implied.
func TestTheDefaultSetOffersNoSwitch(t *testing.T) {
	stamp(t, &hostedWorker, "https://worker.example.com")
	set, err := newWorkerSet(envOf(nil), nil, filepath.Join(t.TempDir(), workerChoiceFile))
	if err != nil {
		t.Fatal(err)
	}
	s := workerSwitch{w: &worker{workers: set}}
	if r, err := s.Workers(t.Context()); err != nil || r.Active != "hosted" || r.Next != "" || r.Local {
		t.Errorf("board reading = %+v, %v, want hosted with nothing next", r, err)
	}
}

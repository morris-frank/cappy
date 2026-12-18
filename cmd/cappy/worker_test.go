package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

func envOf(vars map[string]string) func(string) string {
	return func(k string) string { return vars[k] }
}

// stamp sets one of the values release.yml stamps with -X for this test alone.
func stamp(t *testing.T, v *string, value string) {
	t.Helper()
	was := *v
	*v = value
	t.Cleanup(func() { *v = was })
}

// A worker nobody named is the hosted one alone: no workstation runs
// cappy-worker, so no local worker is offered where config.toml lists none. A
// pinned one carries the dev's bearer.
func TestTheWorkerIsHostedUnlessNamed(t *testing.T) {
	stamp(t, &hostedWorker, "https://worker.example.com")
	set, err := newWorkerSet(envOf(nil), nil, "")
	if at := set.active(); err != nil || at.base.String() != "https://worker.example.com" || !at.iap || at.local() {
		t.Fatalf("worker = %+v, %v", at, err)
	}
	if names := set.names(); len(names) != 1 || names[0] != "hosted" {
		t.Fatalf("workers = %v, want hosted alone", names)
	}
	if _, err := set.switchTo("local"); err == nil {
		t.Error("switched to a local worker nobody configured")
	}
	w, err := newWorker(envOf(map[string]string{envWorkerURL: "https://worker.example.com/", envWorkerToken: "iap"}))
	if at := w.workers.active(); err != nil || at.base.String() != "https://worker.example.com" || w.tokens.override != "iap" || !at.iap {
		t.Fatalf("worker = %+v, %v", at, err)
	}
	if _, err := newWorker(envOf(map[string]string{envWorkerURL: "worker.example.com"})); err == nil {
		t.Error("a url with no scheme was accepted")
	}
}

// An unstamped build reaches no worker nobody named, and says which variable would.
func TestAnUnstampedBuildNamingNoWorkerIsADependency(t *testing.T) {
	stamp(t, &hostedWorker, "")
	_, err := newWorkerSet(envOf(nil), nil, "")
	if exit := new(cli.ExitError); !errors.As(err, &exit) || exit.Code() != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), envWorkerURL) {
		t.Fatalf("unstamped = %v, want exit 4 naming %s", err, envWorkerURL)
	}
	if _, err := newWorkerSet(envOf(map[string]string{envWorkerURL: "https://worker.example.com"}), nil, ""); err != nil {
		t.Fatalf("pinned on an unstamped build = %v", err)
	}
}

// A write's body names the row's own argument words, and its answer is the
// envelope's summary and data.
func TestAWriteNamesTheRowsArguments(t *testing.T) {
	var heard, auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		heard, auth = r.Method+" "+r.URL.Path+" "+string(body), r.Header.Get("Authorization")
		_, _ = io.WriteString(w, `{"operation":"backlog-schedule","status":"ok","summary":"scheduled t1","data":{"next":"soon"}}`)
	}))
	defer srv.Close()
	w := mustWorker(t, srv.URL, "iap")
	got, err := w.write(t.Context(), "backlog-schedule", "t1", "@daily")
	if err != nil || got.Summary != "scheduled t1" {
		t.Fatalf("write = %+v, %v", got, err)
	}
	if heard != `POST /v1/backlog-schedule {"task":"t1","when":"@daily"}`+"\n" || auth != "Bearer iap" {
		t.Errorf("heard %q with %q", heard, auth)
	}
}

// A transcript spoken whole is more than 64 MiB of base64 WAV, and the answer
// carrying it is read to its end, not cut off into JSON that does not parse.
func TestAnAnswerLongerThanAQuarterHourOfSpeechIsReadWhole(t *testing.T) {
	audio := strings.Repeat("A", 80<<20)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"operation":"speech-dialogue","status":"ok","summary":"spoken","data":{"audio":"`+audio+`"}}`)
	}))
	defer srv.Close()
	got, err := mustWorker(t, srv.URL, "iap").write(t.Context(), "speech-dialogue", "t")
	if err != nil || got.Summary != "spoken" {
		t.Fatalf("write = %v", err)
	}
}

// Each refusal is the interaction contract's code, in the worker's words.
func TestARefusalIsItsExitCodeInTheWorkersWords(t *testing.T) {
	for status, code := range map[int]int{
		http.StatusConflict: cli.ExitConflict, http.StatusNotFound: cli.ExitCapabilityFailure,
		http.StatusServiceUnavailable: cli.ExitDependencyUnavailable, http.StatusUnauthorized: cli.ExitDependencyUnavailable,
		http.StatusBadRequest: cli.ExitInvalidInvocation,
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(status)
			_, _ = fmt.Fprint(w, `{"operation":"backlog-delete","error":"the task has run"}`)
		}))
		_, err := mustWorker(t, srv.URL, "").write(t.Context(), "backlog-delete", "t1")
		srv.Close()
		if got := cli.ExitCode(context.Background(), err); got != code {
			t.Errorf("%d = exit %d (%v), want %d", status, got, err, code)
		}
		if status != http.StatusUnauthorized && (err == nil || !strings.Contains(err.Error(), "the task has run")) {
			t.Errorf("%d said %v, not the worker's words", status, err)
		}
	}
}

// A worker that does not answer is said in words, as a dependency
// unavailable, naming where cappy looked.
func TestAnUnreachableWorkerIsSaidInWords(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := mustWorker(t, url, "").read(context.Background(), "board")
	if cli.ExitCode(context.Background(), err) != cli.ExitDependencyUnavailable || !strings.Contains(err.Error(), "the worker at "+url+" is not answering") {
		t.Errorf("err = %v (exit %d)", err, cli.ExitCode(context.Background(), err))
	}
	if !errors.Is(err, errWorkerUnreachable) {
		t.Error("an unreachable worker is not errWorkerUnreachable")
	}
}

// The stream resumes where it was: a reconnect sends the last id it saw.
func TestTheStreamResumesFromTheLastEventItSaw(t *testing.T) {
	var lastIDs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastIDs = append(lastIDs, r.Header.Get("Last-Event-ID"))
		w.Header().Set("Content-Type", "text/event-stream")
		if len(lastIDs) == 1 {
			_, _ = io.WriteString(w, "id: 7\nevent: notice\ndata: {\"text\":\"done\"}\n\n: open\n\n")
			return
		}
		_, _ = io.WriteString(w, "id: 8\nevent: log\ndata: \"a line\"\n\n")
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(t.Context())
	var got []string
	_ = mustWorker(t, srv.URL, "").follow(ctx, 0, func(e event) {
		got = append(got, fmt.Sprintf("%d %s %s", e.ID, e.Kind, e.Data))
		if e.ID == 8 {
			cancel()
		}
	})
	want := []string{`7 notice {"text":"done"}`, `8 log "a line"`}
	if strings.Join(got, "|") != strings.Join(want, "|") || len(lastIDs) < 2 || lastIDs[1] != "7" {
		t.Errorf("events %q, Last-Event-IDs %q", got, lastIDs)
	}
}

func mustWorker(t *testing.T, url, token string) *worker {
	t.Helper()
	w, err := newWorker(envOf(map[string]string{envWorkerURL: url, envWorkerToken: token}))
	if err != nil {
		t.Fatal(err)
	}
	w.retry = 0
	return w
}

// `backlog add` saves as the dev's own unless --shared says the team's,
// starts whenever unless --idle says only while demand is low, is drafted
// unless --raw, and merged unless --review, and says so in the body the
// worker reads; with none it writes the plain words.
func TestBacklogAddAsksForASharedIdleRawOrReviewTaskOnlyWhenFlagged(t *testing.T) {
	var heard []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		heard = append(heard, string(body))
		_, _ = io.WriteString(w, `{"operation":"backlog-add","status":"ok","summary":"saved t1"}`)
	}))
	defer srv.Close()
	t.Setenv("HOME", t.TempDir())
	t.Setenv(envWorkerURL, srv.URL)
	t.Setenv(envWorkerToken, "")

	for _, args := range [][]string{{"fix it"}, {"--shared", "fix it"}, {"--idle", "fix it"}, {"--shared", "--idle", "fix it"}, {"--raw", "fix it"}, {"--review", "fix it"}} {
		cmd := newSaveCmd()
		cmd.SetArgs(args)
		cmd.SetOut(io.Discard)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("backlog add %v: %v", args, err)
		}
	}
	want := []string{
		`{"task":"fix it"}` + "\n",
		`{"idle":false,"raw":false,"review":false,"shared":true,"task":"fix it"}` + "\n",
		`{"idle":true,"raw":false,"review":false,"shared":false,"task":"fix it"}` + "\n",
		`{"idle":true,"raw":false,"review":false,"shared":true,"task":"fix it"}` + "\n",
		`{"idle":false,"raw":true,"review":false,"shared":false,"task":"fix it"}` + "\n",
		`{"idle":false,"raw":false,"review":true,"shared":false,"task":"fix it"}` + "\n",
	}
	if strings.Join(heard, "") != strings.Join(want, "") {
		t.Errorf("heard %q, want %q", heard, want)
	}
}

func TestBacklogListPrintsTheWorkersOpenTasks(t *testing.T) {
	clitest.IsolatedStore(t)
	f := newFakeWorker(t)
	f.answer("backlog-list", map[string]any{"tasks": []map[string]string{
		{"id": "fix-transcript-submission", "title": "Fix transcript submission"},
	}})

	stdout, stderr, code := runCappy(t, f, "backlog", "list")
	if code != cli.ExitOK {
		t.Fatalf("code = %d; stderr = %s", code, stderr)
	}
	if !strings.Contains(stdout, "fix-transcript-submission\tFix transcript submission\n") {
		t.Errorf("stdout = %q, want the task's id and title on one line", stdout)
	}
}

// A switch drops an open stream: the connection to the worker switched away
// from ends, its last id is kept, and the end is not the stream's last word
// on it.
func TestASwitchDropsTheOpenStream(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		rw.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(rw, "id: 3\nevent: log\ndata: \"a line\"\n\n")
		rw.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	defer srv.Close()
	first, _ := url.Parse(srv.URL)
	other, _ := url.Parse("http://127.0.0.1:1")
	set := workerSet{
		listed: []workerTarget{{name: "first", base: first}, {name: "other", base: other}},
		choice: filepath.Join(t.TempDir(), workerChoiceFile),
	}
	w := newWorkerOver(set, envOf(nil))
	op, err := w.operation("events")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	target := w.workers.active()
	after := w.stream(ctx, target, w.path(target, op), 0, func(event) {
		if _, err := set.switchTo("other"); err != nil {
			t.Error(err)
		}
	})
	if ctx.Err() != nil {
		t.Fatal("the switch did not drop the stream")
	}
	if after != 3 {
		t.Errorf("after the switch the stream answered id %d, want 3", after)
	}
	if w.streamedTo != "first" || w.streamed.Err != nil {
		t.Errorf("stream's last word on %q: %+v, want connected", w.streamedTo, w.streamed)
	}
}

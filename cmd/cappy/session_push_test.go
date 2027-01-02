package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/intake/adapter/localsession"
	"github.com/morris-frank/cappy/internal/meeting/adapter/hostedcustody"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// A push sends each ended session once, in one batch: one nothing measured waits,
// serve already holding one counts as sent, one serve refused is failed, and
// the ledger keeps a second push from reading what has not changed. A
// throttled batch is sent again.
func TestSendSessionsSendsEachEndedSessionOnce(t *testing.T) {
	profile := t.TempDir()
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agentsession", "claude-code", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var files []localsession.File
	for _, id := range []string{"ended", "held", "refused", "unmeasured"} {
		path := filepath.Join(profile, "projects", "p", id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, fixture, 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, localsession.File{Harness: agentlog.HarnessClaudeCode, ProfileDir: profile, Path: path, ID: id, Size: int64(len(fixture)), ModTime: time.Unix(1, 0)})
	}
	var posts int
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		posts++
		if posts == 1 {
			http.Error(w, "Rate exceeded.", http.StatusTooManyRequests)
			return
		}
		if r.URL.Path != localsession.UploadPath || r.Header.Get("Accept") != localsession.OutcomesMediaType {
			t.Errorf("posted to %s accepting %q, want a batch to %s", r.URL.Path, r.Header.Get("Accept"), localsession.UploadPath)
		}
		parts, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		var answered localsession.Outcomes
		for {
			part, err := parts.NextPart()
			if err != nil {
				break
			}
			if part.FormName() != "sidecar" {
				continue
			}
			status := []int{http.StatusCreated, http.StatusConflict, http.StatusUnprocessableEntity}[len(answered.Sessions)]
			answered.Sessions = append(answered.Sessions, localsession.Outcome{Status: status})
		}
		_ = json.NewEncoder(w).Encode(answered)
	}))
	t.Cleanup(server.Close)
	hosted := hostedcustody.New(server.URL, "token")
	ledger := filepath.Join(t.TempDir(), sessionsSentFile)
	liveness := func(f localsession.File) localsession.Liveness {
		return localsession.Liveness{Ended: f.ID != "unmeasured"}
	}

	sent, failed, err := sendSessions(t.Context(), hosted, ledger, files, liveness, false, time.Millisecond)
	if err != nil || sent != 2 || len(failed) != 1 || posts != 2 {
		t.Fatalf("first push = %d sent, %v, %v after %d posts; want 2 sent and 1 failed in 1 post sent twice", sent, failed, err, posts)
	}
	files = files[:2]
	sent, failed, err = sendSessions(t.Context(), hosted, ledger, files, liveness, false, time.Millisecond)
	if err != nil || sent != 0 || len(failed) != 0 || posts != 2 {
		t.Errorf("second push = %d sent, %v, %v after %d posts; want nothing sent", sent, failed, err, posts)
	}
}

// Under live_sessions a running session is sent as it stands, marked running,
// and not again while it runs unchanged; its end sends the same bytes again,
// unmarked. Without it, a running session waits.
func TestSendSessionsSendsARunningSessionAndAgainWhenItEnds(t *testing.T) {
	profile := t.TempDir()
	path := filepath.Join(profile, "projects", "p", "live.jsonl")
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agentsession", "claude-code", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(fixture, `{"type":"user","mess`...), 0o600); err != nil {
		t.Fatal(err)
	}
	files := []localsession.File{{Harness: agentlog.HarnessClaudeCode, ProfileDir: profile, Path: path, ID: "live", Size: int64(len(fixture)), ModTime: time.Unix(1, 0)}}
	var marked []bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts, err := r.MultipartReader()
		if err != nil {
			t.Fatal(err)
		}
		running := false
		for {
			part, err := parts.NextPart()
			if err != nil {
				break
			}
			running = running || part.FormName() == "running"
		}
		marked = append(marked, running)
		_ = json.NewEncoder(w).Encode(localsession.Outcomes{Sessions: []localsession.Outcome{{Status: http.StatusCreated}}})
	}))
	t.Cleanup(server.Close)
	hosted := hostedcustody.New(server.URL, "token")
	ledger := filepath.Join(t.TempDir(), sessionsSentFile)
	push := func(live localsession.Liveness) int {
		t.Helper()
		sent, failed, err := sendSessions(t.Context(), hosted, ledger, files, func(localsession.File) localsession.Liveness { return live }, true, time.Millisecond)
		if err != nil || len(failed) != 0 {
			t.Fatalf("push = %v, %v", failed, err)
		}
		return sent
	}
	running, ended := localsession.Liveness{Running: true}, localsession.Liveness{Ended: true}
	if sent, _, _ := sendSessions(t.Context(), hosted, ledger, files, func(localsession.File) localsession.Liveness { return running }, false, time.Millisecond); sent != 0 {
		t.Errorf("a running session was sent %d times without live_sessions", sent)
	}
	if got := []int{push(running), push(running), push(ended), push(ended)}; got[0] != 1 || got[1] != 0 || got[2] != 1 || got[3] != 0 {
		t.Errorf("sent per push = %v, want 1 running, 0, 1 ended, 0", got)
	}
	if len(marked) != 2 || !marked[0] || marked[1] {
		t.Errorf("posts marked running = %v, want [true false]", marked)
	}
}

// A refusal ends the pass after one post, and a batch throttled throttledTries
// times ends it too; neither counts the batch nor writes the ledger.
func TestSendSessionsEndsThePassRefusedOrThrottled(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agentsession", "claude-code", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	path := filepath.Join(profile, "projects", "p", "ended.jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, fixture, 0o600); err != nil {
		t.Fatal(err)
	}
	files := []localsession.File{{Harness: agentlog.HarnessClaudeCode, ProfileDir: profile, Path: path, ID: "ended", Size: int64(len(fixture)), ModTime: time.Unix(1, 0)}}
	ended := func(localsession.File) localsession.Liveness { return localsession.Liveness{Ended: true} }
	for _, tc := range []struct {
		status, posts int
		want          error
	}{
		{http.StatusUnauthorized, 1, hostedcustody.ErrRefused},
		{http.StatusTooManyRequests, throttledTries, hostedcustody.ErrThrottled},
	} {
		var posts int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			posts++
			http.Error(w, http.StatusText(tc.status), tc.status)
		}))
		ledger := filepath.Join(t.TempDir(), sessionsSentFile)
		sent, failed, err := sendSessions(t.Context(), hostedcustody.New(server.URL, "token"), ledger, files, ended, false, time.Millisecond)
		server.Close()
		if !errors.Is(err, tc.want) || sent != 0 || len(failed) != 0 || posts != tc.posts {
			t.Errorf("answered %d: %d sent, %v, %v after %d posts; want %v after %d", tc.status, sent, failed, err, posts, tc.want, tc.posts)
		}
		if _, err := os.Stat(ledger); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("answered %d: ledger written (%v)", tc.status, err)
		}
	}
}

// sendSessions' outcomes, file by file: a file the ledger holds as it is is
// not read; one live_sessions does not send and that has not ended waits; one
// sent running and since ended is sent again; one holding no conversation is
// held, never failed; one unreadable is failed and not held; a batch is sent
// at batchSessions sessions, and before one that would take it past
// batchBytes.
func TestSendSessionsOutcomes(t *testing.T) {
	fixture, err := os.ReadFile(filepath.Join("..", "..", "testdata", "agentsession", "claude-code", "session.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	file := func(id string, body []byte) localsession.File {
		t.Helper()
		path := filepath.Join(profile, "projects", "p", id+".jsonl")
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if body != nil {
			if err := os.WriteFile(path, body, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return localsession.File{Harness: agentlog.HarnessClaudeCode, ProfileDir: profile, Path: path, ID: id, Size: int64(len(body)), ModTime: time.Unix(1, 0)}
	}
	// batches records the size of each batch posted, answering each session 201.
	serve := func(t *testing.T) (hostedcustody.Client, *[]int) {
		var batches []int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			parts, err := r.MultipartReader()
			if err != nil {
				t.Fatal(err)
			}
			var answered localsession.Outcomes
			for {
				part, err := parts.NextPart()
				if err != nil {
					break
				}
				if part.FormName() == "sidecar" {
					answered.Sessions = append(answered.Sessions, localsession.Outcome{Status: http.StatusCreated})
				}
			}
			batches = append(batches, len(answered.Sessions))
			_ = json.NewEncoder(w).Encode(answered)
		}))
		t.Cleanup(server.Close)
		return hostedcustody.New(server.URL, "token"), &batches
	}
	ended := func(localsession.File) localsession.Liveness { return localsession.Liveness{Ended: true} }

	t.Run("each file's outcome", func(t *testing.T) {
		held, waiting, wasRunning, stillRunning := file("held", fixture), file("waiting", fixture), file("was-running", fixture), file("still-running", fixture)
		empty, missing, fresh := file("empty", []byte(`{"type":"summary","summary":"none"}`+"\n")), file("missing", nil), file("fresh", fixture)
		ledger := filepath.Join(t.TempDir(), sessionsSentFile)
		if err := writeLedger(ledger, map[string]string{
			held.Path:         sessionStamp(held),
			wasRunning.Path:   sessionStamp(wasRunning) + runningStamp,
			stillRunning.Path: sessionStamp(stillRunning) + runningStamp,
		}); err != nil {
			t.Fatal(err)
		}
		var asked []string
		liveness := func(f localsession.File) localsession.Liveness {
			asked = append(asked, f.ID)
			switch f.ID {
			case "waiting", "still-running":
				return localsession.Liveness{Running: true}
			case "was-running", "empty", "missing", "fresh":
				return localsession.Liveness{Ended: true}
			}
			return localsession.Liveness{}
		}
		hosted, batches := serve(t)

		files := []localsession.File{held, waiting, wasRunning, stillRunning, empty, missing, fresh}
		sent, failed, err := sendSessions(t.Context(), hosted, ledger, files, liveness, true, time.Millisecond)
		if err != nil || sent != 3 || len(failed) != 1 || !strings.HasPrefix(failed[0], missing.Path+": ") {
			t.Fatalf("push = %d sent, %v, %v; want waiting, was-running and fresh sent, missing failed", sent, failed, err)
		}
		if want := []int{3}; !slices.Equal(*batches, want) {
			t.Errorf("batches = %v, want %v", *batches, want)
		}
		if want := []string{"waiting", "was-running", "still-running", "empty", "missing", "fresh"}; !slices.Equal(asked, want) {
			t.Errorf("liveness asked of %v, want %v: a held file is not measured", asked, want)
		}
		got, err := readLedger(ledger)
		if err != nil {
			t.Fatal(err)
		}
		want := map[string]string{
			held.Path:         sessionStamp(held),
			waiting.Path:      sessionStamp(waiting) + runningStamp,
			wasRunning.Path:   sessionStamp(wasRunning),
			stillRunning.Path: sessionStamp(stillRunning) + runningStamp,
			empty.Path:        sessionStamp(empty),
			fresh.Path:        sessionStamp(fresh),
		}
		if !maps.Equal(got, want) {
			t.Errorf("ledger = %v, want %v", got, want)
		}

		// Without live_sessions a running session waits, its ledger untouched.
		asked = nil
		if sent, failed, err := sendSessions(t.Context(), hosted, ledger, []localsession.File{waiting, missing}, func(f localsession.File) localsession.Liveness {
			if f.ID == "waiting" {
				return localsession.Liveness{Running: true}
			}
			return localsession.Liveness{Ended: true}
		}, false, time.Millisecond); err != nil || sent != 0 || len(failed) != 1 {
			t.Errorf("second push = %d sent, %v, %v; want nothing sent, missing failed again", sent, failed, err)
		}
	})

	t.Run("a batch is sent at batchSessions", func(t *testing.T) {
		var files []localsession.File
		for i := range batchSessions + 1 {
			files = append(files, file(fmt.Sprintf("count-%02d", i), fixture))
		}
		hosted, batches := serve(t)
		sent, failed, err := sendSessions(t.Context(), hosted, filepath.Join(t.TempDir(), sessionsSentFile), files, ended, false, time.Millisecond)
		if err != nil || sent != batchSessions+1 || len(failed) != 0 {
			t.Fatalf("push = %d sent, %v, %v", sent, failed, err)
		}
		if want := []int{batchSessions, 1}; !slices.Equal(*batches, want) {
			t.Errorf("batches = %v, want %v", *batches, want)
		}
	})

	t.Run("a batch is sent before batchBytes", func(t *testing.T) {
		// Blank lines carry the size: each a third over batchBytes/3, two fit
		// and a third does not; one alone past batchBytes is sent alone.
		third := append(slices.Clone(fixture), bytes.Repeat([]byte("\n"), batchBytes/3+1)...)
		whole := append(slices.Clone(fixture), bytes.Repeat([]byte("\n"), batchBytes+1)...)
		files := []localsession.File{file("size-a", third), file("size-b", third), file("size-c", third), file("size-d", whole), file("size-e", fixture)}
		hosted, batches := serve(t)
		sent, failed, err := sendSessions(t.Context(), hosted, filepath.Join(t.TempDir(), sessionsSentFile), files, ended, false, time.Millisecond)
		if err != nil || sent != len(files) || len(failed) != 0 {
			t.Fatalf("push = %d sent, %v, %v", sent, failed, err)
		}
		if want := []int{2, 1, 1, 1}; !slices.Equal(*batches, want) {
			t.Errorf("batches = %v, want %v", *batches, want)
		}
	})
}

// A push reads every login this desk keeps: ~/.claude, the Console login at
// ~/.claude-api, each ~/.claude-profiles and ~/.codex-profiles directory and
// the rotation's, each once.
func TestSessionHomesAreEveryLoginOnTheDesk(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, dir := range []string{".claude-profiles/mara", ".claude-profiles/milo", ".codex-profiles/work"} {
		if err := os.MkdirAll(filepath.Join(home, dir), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	getenv := func(key string) string {
		if key == envClaudeConfigDirs {
			return filepath.Join(home, ".claude-profiles/mara")
		}
		return ""
	}
	at := func(dirs ...string) []string {
		for i, dir := range dirs {
			dirs[i] = filepath.Join(home, dir)
		}
		return dirs
	}
	if got, want := claudeProfiles(getenv), at(".claude-profiles/mara", ".claude", ".claude-api", ".claude-profiles/milo"); !slices.Equal(got, want) {
		t.Errorf("claudeProfiles = %v, want %v", got, want)
	}
	if got, want := codexHomes(getenv), at(".codex", ".codex-profiles/work"); !slices.Equal(got, want) {
		t.Errorf("codexHomes = %v, want %v", got, want)
	}
}

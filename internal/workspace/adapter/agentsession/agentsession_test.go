package agentsession_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/adapter/agentsession"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// claudeSession writes a transcript into the project directory Claude Code
// would name for cwd, and stamps it age old.
func claudeSession(t *testing.T, home, cwd, id string, age time.Duration) {
	t.Helper()
	dir := filepath.Join(home, ".claude", "projects", encode(cwd))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(dir, id+".jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	touch(t, path, age)
}

// encode mirrors Claude Code's directory naming, which the source depends on.
func encode(path string) string {
	out := []rune(path)
	for i, r := range out {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-':
		default:
			out[i] = '-'
		}
	}
	return string(out)
}

func codexSession(t *testing.T, home, cwd, id string, age time.Duration) {
	t.Helper()
	dir := filepath.Join(home, ".codex", "sessions", "2026", "08", "13")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	body := `{"timestamp":"2026-08-13T00:00:00Z","type":"session_meta","payload":{"id":"` +
		id + `","cwd":"` + cwd + `"}}` + "\n"
	path := filepath.Join(dir, "rollout-2026-08-13T00-00-00-"+id+".jsonl")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	touch(t, path, age)
}

func touch(t *testing.T, path string, age time.Duration) {
	t.Helper()
	when := time.Now().Add(-age)
	if err := os.Chtimes(path, when, when); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}
}

func sessions(t *testing.T, home string, roots ...string) map[string][]domain.AgentSession {
	t.Helper()
	got, err := agentsession.New(home).Sessions(context.Background(), roots)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	return got
}

func TestSessions_ReadsBothAgents(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "code", "ada-example", "mario")

	claudeSession(t, home, repo, "aaaa-bbbb", 2*time.Minute)
	codexSession(t, home, repo, "019ff265", 30*time.Minute)

	got := sessions(t, home, repo)

	if len(got[repo]) != 2 {
		t.Fatalf("got %d sessions, want 2 (%+v)", len(got[repo]), got)
	}
	kinds := map[agentlog.Harness]bool{}
	for _, s := range got[repo] {
		kinds[s.Harness] = true
		if s.LastWrite.IsZero() {
			t.Error("LastWrite is zero")
		}
	}
	if !kinds[agentlog.HarnessClaudeCode] || !kinds[agentlog.HarnessCodex] {
		t.Errorf("kinds = %v, want both claude and codex", kinds)
	}
}

// The rule that makes worktrees work: a checkout inside a repository belongs
// to the checkout, not to the repository that contains it. Getting this
// backwards would pile every worktree's agent onto the parent repository's
// main branch.
func TestSessions_DeepestRootWins(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	worktree := filepath.Join(repo, ".claude", "worktrees", "full-status")

	claudeSession(t, home, worktree, "in-worktree", time.Minute)
	codexSession(t, home, worktree, "codex-in-worktree", time.Minute)

	got := sessions(t, home, repo, worktree)

	if n := len(got[worktree]); n != 2 {
		t.Errorf("worktree got %d sessions, want 2", n)
	}
	if n := len(got[repo]); n != 0 {
		t.Errorf("repository got %d sessions, want 0 — they belong to the worktree", n)
	}
}

// Agents are launched from subdirectories all the time. The work still belongs
// to the checkout.
func TestSessions_SubdirectoryAttributesToItsCheckout(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "platform")

	claudeSession(t, home, filepath.Join(repo, "services", "api"), "deep", time.Minute)
	codexSession(t, home, filepath.Join(repo, "services", "api"), "deep-codex", time.Minute)

	got := sessions(t, home, repo)

	if n := len(got[repo]); n != 2 {
		t.Errorf("got %d sessions, want 2 attributed to the checkout", n)
	}
}

// "/code/mario" must not swallow "/code/mario-plugin".
func TestSessions_SiblingWithASharedPrefixIsNotSwallowed(t *testing.T) {
	root := t.TempDir()
	home := t.TempDir()
	mario := filepath.Join(root, "mario")
	plugin := filepath.Join(root, "mario-plugin")

	claudeSession(t, home, plugin, "plugin-session", time.Minute)
	codexSession(t, home, plugin, "plugin-codex", time.Minute)

	got := sessions(t, home, mario, plugin)

	if n := len(got[mario]); n != 0 {
		t.Errorf("mario got %d sessions, want 0", n)
	}
	if n := len(got[plugin]); n != 2 {
		t.Errorf("mario-plugin got %d sessions, want 2", n)
	}
}

func TestSessions_OldSessionsAreOutsideTheWindow(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	claudeSession(t, home, repo, "ancient", 30*24*time.Hour)
	codexSession(t, home, repo, "ancient-codex", 30*24*time.Hour)

	if n := len(sessions(t, home, repo)[repo]); n != 0 {
		t.Errorf("got %d sessions, want 0 outside the window", n)
	}
}

// Most machines have one of these agents, not both.
func TestSessions_MissingStoreIsNotAnError(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	claudeSession(t, home, repo, "only-claude", time.Minute)

	got := sessions(t, home, repo)
	if n := len(got[repo]); n != 1 {
		t.Errorf("got %d sessions, want 1 with no Codex store present", n)
	}
}

func TestSessions_UnrelatedDirectoriesAreIgnored(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	elsewhere := filepath.Join(t.TempDir(), "somewhere-else")

	claudeSession(t, home, elsewhere, "other", time.Minute)
	codexSession(t, home, elsewhere, "other-codex", time.Minute)

	got := sessions(t, home, repo)
	if len(got) != 0 {
		t.Errorf("got %+v, want nothing for an unrelated directory", got)
	}
}

// A transcript whose header cappy cannot parse must yield no session rather
// than one attributed to the wrong place.
func TestSessions_UnreadableCodexHeaderYieldsNothing(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	dir := filepath.Join(home, ".codex", "sessions", "2026", "08", "13")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	path := filepath.Join(dir, "rollout-2026-08-13T00-00-00-broken.jsonl")
	if err := os.WriteFile(path, []byte("not json at all\n"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if got := sessions(t, home, repo); len(got) != 0 {
		t.Errorf("got %+v, want nothing from an unparseable transcript", got)
	}
}

// registryEntry writes the record Claude Code keeps for a session it is
// running: one file per process, named for the pid and repeating it inside.
func registryEntry(t *testing.T, home string, pid int, id, cwd string) {
	t.Helper()
	dir := filepath.Join(home, ".claude", "sessions")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}
	body := fmt.Sprintf(`{"pid":%d,"sessionId":%q,"cwd":%q}`, pid, id, cwd)
	if err := os.WriteFile(filepath.Join(dir, strconv.Itoa(pid)+".json"), []byte(body), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
}

// deadPID is a process id nothing holds: one that ran and was reaped.
func deadPID(t *testing.T) int {
	t.Helper()
	cmd := exec.CommandContext(context.Background(), "/bin/sh", "-c", "exit 0")
	if err := cmd.Run(); err != nil {
		t.Fatalf("run a process to reap: %v", err)
	}
	return cmd.Process.Pid
}

func only(t *testing.T, sessions []domain.AgentSession) domain.AgentSession {
	t.Helper()
	if len(sessions) != 1 {
		t.Fatalf("got %d sessions, want 1", len(sessions))
	}
	return sessions[0]
}

// The registry is what says a session is running, and it says where too: an
// agent launched below the checkout belongs to the checkout and works in the
// subdirectory.
func TestSessions_ARegisteredClaudeSessionIsRunningAndSaysWhere(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	inside := filepath.Join(repo, "internal")

	claudeSession(t, home, inside, "live-one", time.Minute)
	registryEntry(t, home, os.Getpid(), "live-one", inside)

	got := only(t, sessions(t, home, repo)[repo])
	if got.Live != domain.LivenessRunning {
		t.Errorf("Live = %v, want running", got.Live.Label())
	}
	if got.Dir != inside {
		t.Errorf("Dir = %q, want %q", got.Dir, inside)
	}
}

// Claude Code removes a session's record when that process exits, so a
// transcript with no record is a session nothing is holding. This is the one
// inference the liveness read makes, and it is what "dead" means here.
func TestSessions_AClaudeSessionTheRegistryDoesNotNameIsDead(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	claudeSession(t, home, repo, "finished", time.Minute)
	registryEntry(t, home, os.Getpid(), "somebody-else", repo)

	if got := only(t, sessions(t, home, repo)[repo]); got.Live != domain.LivenessDead {
		t.Errorf("Live = %v, want dead for a session the registry does not name", got.Live.Label())
	}
}

// A record left behind by a process that has gone is the same answer, reached
// the other way — the registry is believed about which session, never about
// whether it is still there.
func TestSessions_ARegisteredClaudeSessionWhoseProcessIsGoneIsDead(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	claudeSession(t, home, repo, "crashed", time.Minute)
	registryEntry(t, home, deadPID(t), "crashed", repo)

	if got := only(t, sessions(t, home, repo)[repo]); got.Live != domain.LivenessDead {
		t.Errorf("Live = %v, want dead for a record whose process is gone", got.Live.Label())
	}
}

// The board rule, at the one place it can be got wrong: with no registry to
// read, nothing has been measured, and every session is unknown rather than
// dead. A Codex session is unknown even when the registry is there, because
// the registry is not about Codex.
func TestSessions_AnUnmeasurableSessionIsUnknownAndNotDead(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")

	claudeSession(t, home, repo, "unmeasured", time.Minute)
	codexSession(t, home, repo, "019ff265", time.Minute)

	for _, got := range sessions(t, home, repo)[repo] {
		if got.Live != domain.LivenessUnknown {
			t.Errorf("%s Live = %v, want unknown with no registry to read", got.Harness, got.Live.Label())
		}
	}

	// The registry exists now, and still says nothing about Codex.
	registryEntry(t, home, os.Getpid(), "unmeasured", repo)
	for _, got := range sessions(t, home, repo)[repo] {
		if got.Harness == agentlog.HarnessCodex && got.Live != domain.LivenessUnknown {
			t.Errorf("codex Live = %v, want unknown — the registry is Claude Code's", got.Live.Label())
		}
	}
}

// Codex records where it was started inside the transcript, which is the half
// of the same question cappy can answer for it.
func TestSessions_ACodexSessionReportsTheDirectoryItsHeaderNames(t *testing.T) {
	home := t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	inside := filepath.Join(repo, "services", "api")

	codexSession(t, home, inside, "019ff265", time.Minute)

	if got := only(t, sessions(t, home, repo)[repo]); got.Dir != inside {
		t.Errorf("Dir = %q, want %q", got.Dir, inside)
	}
}

// A launch under a rotation member keeps its transcript and its registry entry
// in that member's config directory, so a reading of the first profile alone
// would draw it as not running at all.
func TestSessions_ASessionFoundOnlyUnderASecondProfileIsRead(t *testing.T) {
	first, second := t.TempDir(), t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	claudeSession(t, first, repo, "ambient", time.Minute)
	claudeSession(t, second, repo, "rotated", time.Minute)
	registryEntry(t, second, os.Getpid(), "rotated", repo)

	got, err := agentsession.New(t.TempDir(),
		agentsession.WithClaudeRoots(filepath.Join(first, ".claude"), filepath.Join(second, ".claude")),
	).Sessions(context.Background(), []string{repo})
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}
	live := map[string]domain.Liveness{}
	for _, session := range got[repo] {
		live[session.SessionID] = session.Live
	}
	if live["rotated"] != domain.LivenessRunning {
		t.Errorf("rotated Live = %v, want running from the second profile's registry", live["rotated"].Label())
	}
	if _, ok := live["ambient"]; !ok || len(live) != 2 {
		t.Errorf("sessions = %v, want both profiles' sessions merged", live)
	}
	for _, session := range got[repo] {
		if want := filepath.Join(map[string]string{"ambient": first, "rotated": second}[session.SessionID], ".claude"); session.ConfigDir != want {
			t.Errorf("%s ConfigDir = %q, want %q, the profile it was found under", session.SessionID, session.ConfigDir, want)
		}
	}
}

// One profile that cannot be read makes the reading fail rather than drawing
// the other profiles' sessions as everything there is.
func TestSessions_AProfileThatCouldNotBeReadIsUnknownAndNotEmpty(t *testing.T) {
	good, broken := t.TempDir(), t.TempDir()
	repo := filepath.Join(t.TempDir(), "mario")
	claudeSession(t, good, repo, "readable", time.Minute)
	// A projects path that is a file is there and unreadable as a directory.
	if err := os.WriteFile(filepath.Join(broken, "projects"), nil, 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	got, err := agentsession.New(t.TempDir(),
		agentsession.WithClaudeRoots(filepath.Join(good, ".claude"), broken),
	).Sessions(context.Background(), []string{repo})
	if err == nil {
		t.Fatalf("Sessions = %v, want an error for the profile that could not be read", got)
	}
}

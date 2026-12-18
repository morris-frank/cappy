package app_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
)

func TestTheScopeIsTheRepositorysPathUnderTheWorkspaceRoot(t *testing.T) {
	for _, tc := range []struct{ dir, want string }{
		{"/home/op/code/acme-org/cappy", "acme-org/cappy"},
		{"/home/op/code", "workspace root"},
		{"/srv/elsewhere", "/srv/elsewhere"},
		{"/home/op/codex/thing", "/home/op/codex/thing"},
	} {
		if got := app.ScopeOf("/home/op/code", tc.dir); got != tc.want {
			t.Errorf("ScopeOf(%q) = %q, want %q", tc.dir, got, tc.want)
		}
	}
}

func TestEveryStatusHasItsOwnIcon(t *testing.T) {
	seen := map[string]app.NoticeStatus{}
	for _, s := range []app.NoticeStatus{
		app.NoticeReceived, app.NoticeRewritten, app.NoticeSubmitted, app.NoticeRunning, app.NoticeSaved,
		app.NoticeDiscarded, app.NoticeRefused, app.NoticeConcluded, app.NoticeFailed, app.NoticeWave,
	} {
		icon := s.Icon()
		if other, dup := seen[icon]; dup || icon == "•" {
			t.Errorf("%s draws %q, as %s does; a status nobody can tell apart is not a status", s, icon, other)
		}
		seen[icon] = s
	}
}

func TestTheResumeCommandIsOneCopyableLine(t *testing.T) {
	for _, tc := range []struct {
		r    app.Resume
		want string
	}{
		{app.Resume{}, ""},
		{app.Resume{Dir: "/code/acme-org/cappy"}, "cd /code/acme-org/cappy"},
		{
			app.Resume{Dir: "/code/acme-org/cappy", Session: "0199", Argv: []string{"claude", "-r", "0199"}},
			"cd /code/acme-org/cappy && claude -r 0199",
		},
		{
			app.Resume{Dir: "/my code/it's", Session: "0199", Argv: []string{"claude", "-r", "0199"}, Env: []string{"CLAUDE_CONFIG_DIR=/p/max 1"}},
			`cd '/my code/it'\''s' && CLAUDE_CONFIG_DIR='/p/max 1' claude -r 0199`,
		},
	} {
		if got := tc.r.Command(); got != tc.want {
			t.Errorf("Command() = %q, want %q", got, tc.want)
		}
	}
}

func TestALaunchAskedForAResumeHandsTheAgentTheIdItReports(t *testing.T) {
	starter := &fakeStarter{}
	var got []app.Resume
	req := app.SessionRequest{
		Agent: "claude", Prompt: "fix it", WorkDir: "/tmp/wt",
		OnResume: func(r app.Resume) { got = append(got, r) },
	}
	if err := (app.Service{Starter: starter, Runs: &fakeRuns{}}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("OnResume called %d times, want once", len(got))
	}
	r := got[0]
	i := slices.Index(starter.argv, "--session-id")
	if r.Session == "" || i < 0 || starter.argv[i+1] != r.Session {
		t.Fatalf("argv %q and resume %+v disagree about the session id — a footer naming an id the agent was never given resumes nothing", starter.argv, r)
	}
	if r.Dir != "/tmp/wt" || !slices.Equal(r.Argv, []string{"claude", "-r", r.Session}) {
		t.Errorf("resume = %+v", r)
	}
}

func TestAnAgentThatCannotBeResumedReportsNoSession(t *testing.T) {
	called := false
	req := app.SessionRequest{
		Agent: "some-future-agent", Prompt: "fix it", WorkDir: "/tmp/wt",
		OnResume: func(app.Resume) { called = true },
	}
	if err := (app.Service{Starter: &fakeStarter{}, Runs: &fakeRuns{}}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if called {
		t.Error("OnResume was called for an agent that was handed no session id")
	}
}

// codexStream is `codex exec --json` as codex-cli 0.156.1 printed it.
const codexStream = `{"type":"thread.started","thread_id":"019a-thread"}
{"type":"turn.started"}
{"type":"item.completed","item":{"id":"item_0","type":"reasoning","text":"thinking"}}
{"type":"item.completed","item":{"id":"item_1","type":"agent_message","text":"fixed it"}}
{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}
`

// codex chooses its own id, and the launch's own stdout says which before the
// first turn; the sink still reads the agent's words, never the JSON.
func TestACodexLaunchReportsTheThreadItsStreamStarted(t *testing.T) {
	var got []app.Resume
	var out strings.Builder
	svc := app.Service{
		Starter: &fakeStarter{says: codexStream}, Runs: &fakeRuns{},
		Credentials: app.NewCredentials(subscription("codex", "CODEX_HOME", "work")),
	}
	req := app.SessionRequest{
		Agent: "codex", Prompt: "fix it", WorkDir: "/tmp/wt", Stdout: &out,
		OnResume: func(r app.Resume) { got = append(got, r) },
	}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if len(got) != 1 || got[0].Session != "019a-thread" || got[0].Resumed ||
		!slices.Equal(got[0].Argv, []string{"codex", "resume", "019a-thread"}) ||
		!slices.Equal(got[0].Env, []string{"CODEX_HOME=/home/op/work"}) {
		t.Fatalf("resume = %+v, want the stream's thread, once, under its CODEX_HOME", got)
	}
	if out.String() != "fixed it\n" {
		t.Errorf("stdout = %q, want the agent's message and no JSON", out.String())
	}
}

// A stream that never names its thread is a launch with no session to resume,
// said as a footer with no id, and never a refusal.
func TestACodexStreamWithNoThreadReportsNoSession(t *testing.T) {
	var got []app.Resume
	var out strings.Builder
	stream := strings.SplitN(codexStream, "\n", 2)[1]
	req := app.SessionRequest{
		Agent: "codex", Prompt: "fix it", WorkDir: "/tmp/wt", Stdout: &out,
		OnResume: func(r app.Resume) { got = append(got, r) },
	}
	if err := (app.Service{Starter: &fakeStarter{says: stream}, Runs: &fakeRuns{}}).Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v — a missing id changes nothing about the work", err)
	}
	if len(got) != 1 || got[0].Session != "" || got[0].Argv != nil || got[0].Dir != "/tmp/wt" {
		t.Fatalf("resume = %+v, want one report of no session", got)
	}
	if got[0].Command() != "cd /tmp/wt" || out.String() != "fixed it\n" {
		t.Errorf("command = %q, stdout = %q", got[0].Command(), out.String())
	}
}

// A resume reopens the id it was asked for, under the subscription the session
// ran under and not the rotation's first, and is still exactly one run.
func TestAResumedLaunchReopensTheSessionUnderItsOwnSubscription(t *testing.T) {
	starter := &fakeStarter{}
	runs := &fakeRuns{}
	var got []app.Resume
	req := app.SessionRequest{
		Agent: "claude", Prompt: "and the docs", WorkDir: "/tmp/wt",
		ResumeSession: "0199-session", ResumeCredential: "business",
		OnResume: func(r app.Resume) { got = append(got, r) },
	}
	svc := app.Service{Starter: starter, Runs: runs, Credentials: app.NewCredentials(claude("personal"), claude("business"))}
	if err := svc.Launch(context.Background(), req); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	i := slices.Index(starter.argv, "-r")
	if i < 0 || starter.argv[i+1] != "0199-session" || slices.Contains(starter.argv, "--session-id") {
		t.Fatalf("argv = %q, want -r 0199-session and no fresh id", starter.argv)
	}
	if starter.prompt != "and the docs" {
		t.Errorf("argv = %q, want the prompt as the next turn", starter.argv)
	}
	if !slices.Contains(starter.env, "CLAUDE_CONFIG_DIR=/home/op/business") {
		t.Errorf("env = %q, want the session's own subscription", starter.env)
	}
	if len(got) != 1 || got[0].Session != "0199-session" || !got[0].Resumed || got[0].Credential != "business" {
		t.Fatalf("resume = %+v, want the reopened id, Resumed, under business", got)
	}
	if len(runs.runs) != 1 || runs.runs[0].Credential != "business" {
		t.Fatalf("runs = %+v, want exactly one, under business", runs.runs)
	}
}

// A subscription the rotation no longer holds, or a binding that cannot
// resume, is a fresh session, and OnResume says it was not a resume.
func TestAResumeThatCannotBeHonouredStartsAFreshSessionAndSaysSo(t *testing.T) {
	for _, tc := range []struct{ name, agent, credential string }{
		{"subscription gone", "claude", "retired"},
		{"binding cannot resume", "some-future-agent", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			starter := &fakeStarter{}
			var got []app.Resume
			req := app.SessionRequest{
				Agent: tc.agent, Prompt: "go on", WorkDir: "/tmp/wt",
				ResumeSession: "0199-session", ResumeCredential: tc.credential,
				OnResume: func(r app.Resume) { got = append(got, r) },
			}
			svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Credentials: app.NewCredentials(claude("personal"))}
			if err := svc.Launch(context.Background(), req); err != nil {
				t.Fatalf("Launch: %v", err)
			}
			if slices.Contains(starter.argv, "0199-session") {
				t.Fatalf("argv = %q, want no attempt at a session that cannot be resumed", starter.argv)
			}
			for _, r := range got {
				if r.Resumed {
					t.Fatalf("resume = %+v, want a fresh session reported as not resumed", r)
				}
			}
		})
	}
}

type recordingNotifier struct {
	got []app.Notice
	err error
}

func (r *recordingNotifier) Notify(_ context.Context, n app.Notice) error {
	r.got = append(r.got, n)
	return r.err
}

// One Notice reaches every registered surface, a nil one skipped and a
// failing one costing the others nothing; a NOTIFY reaches them as a wave.
func TestOneNoticeReachesEveryRegisteredSurface(t *testing.T) {
	refusing := &recordingNotifier{err: errors.New("refused")}
	desk, chat := &recordingNotifier{}, &recordingNotifier{}
	surfaces := app.Notifiers{refusing, nil, desk, chat}

	notice := app.Notice{Status: app.NoticeConcluded, Title: "done"}
	if err := surfaces.Notify(t.Context(), notice); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("Notify = %v, want the refusal returned", err)
	}
	wave := app.WaveNotice("Lane J - done\n")
	_ = surfaces.Notify(t.Context(), wave)
	for _, r := range []*recordingNotifier{refusing, desk, chat} {
		if len(r.got) != 2 || r.got[0].Title != notice.Title || r.got[1].Status != app.NoticeWave || r.got[1].Body != "Lane J - done\n" {
			t.Errorf("a surface was told %+v, want the notice and then the wave", r.got)
		}
	}
	if wave.Heading() != "🌊 Wave" {
		t.Errorf("the wave's heading is %q", wave.Heading())
	}
}

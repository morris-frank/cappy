package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// Requests arriving while a board read runs share the next one, and none is
// answered by the read already running when it arrived: a client reading
// again after a write must see the write.
func TestBoardRequestsDuringAReadShareTheNextOne(t *testing.T) {
	var reads atomic.Int32
	release := make(chan struct{})
	started := make(chan int32, 4)
	share := &boardShare{readBoard: func(context.Context) surfaceapi.Answer {
		n := reads.Add(1)
		started <- n
		<-release
		return surfaceapi.Answer{Summary: string(rune('0' + n))}
	}}

	first := make(chan surfaceapi.Answer, 1)
	go func() { a, _ := share.read(t.Context()); first <- a }()
	<-started

	const waiting = 3
	var wg sync.WaitGroup
	got := make(chan surfaceapi.Answer, waiting)
	for range waiting {
		wg.Add(1)
		go func() { defer wg.Done(); a, _ := share.read(t.Context()); got <- a }()
	}
	// One waiter has queued once the share holds a next read; the rest are given time.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		share.mu.Lock()
		queued := share.next != nil
		share.mu.Unlock()
		if queued {
			break
		}
		time.Sleep(time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	close(release)
	wg.Wait()
	close(got)

	if a := <-first; a.Summary != "1" {
		t.Errorf("the first request got read %s, want 1", a.Summary)
	}
	for a := range got {
		if a.Summary != "2" {
			t.Errorf("a request arriving during read 1 got read %s, want the next one, 2", a.Summary)
		}
	}
	if n := reads.Load(); n != 2 {
		t.Errorf("%d reads for %d requests, want 2", n, waiting+1)
	}
}

// A board read counts the transcripts once: the pacing, the header, the quota
// tab and the pads all draw the burn it was handed. Here no transcript is
// configured, so any of them reading its own would draw it unknown.
func TestABoardReadDrawsTheBurnItWasHanded(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("CAPPY_STATUS_SOURCES", "none")
	t.Setenv(agentrun.EnvClaudeCredentials, t.TempDir())
	burn := burnReading{Burn: agentrundomain.Burn{Samples: 1, LastFiveHours: 300, MedianFiveHours: 200, Ratio: 1.5}}

	s := deskSnapshot(context.Background(), burn, subscriptionQuotaRows(context.Background()), boardKept{})
	if !s.Burn.Known || s.Burn.Ratio != 1.5 {
		t.Errorf("header burn = %+v, want the handed 1.5", s.Burn)
	}
	if !strings.Contains(s.Quota, "1.50×") {
		t.Errorf("quota tab = %q (failed: %v), want the handed 1.50×", s.Quota, s.Failed["Quota"])
	}
	if desk := deskQuota(burn, subscriptionQuotaRows(context.Background())); !desk.Burn.Known || desk.Burn.Ratio != 1.5 {
		t.Errorf("pads' burn = %+v, want the handed 1.5", desk.Burn)
	}
}

// The board row says each entry as rotationLines does — unmeasured, or why it
// is skipped, in its word and never its reason's text — and which is codex,
// so a desk's menu need read the rotation no other way.
func TestTheBoardRowSaysEachEntryInRotationLinesWords(t *testing.T) {
	now := time.Now()
	rows := rotationQuotaRows([]agentrundomain.Entry{
		{Name: "business", Unmeasured: "token sk-ant-secret refused"},
		{Name: "seatless", Quota: readingOf(0.5, now.Add(time.Hour)), Refused: agentrundomain.Unavailable{Name: "seatless", Reason: agentrundomain.ReasonNoSeat, Until: now.Add(time.Hour)}},
		{Name: "codex", Agent: "codex", Quota: readingOf(0.5, now.Add(time.Hour))},
	}, now)
	orig := subscriptionQuotaRows
	subscriptionQuotaRows = func(context.Context) []subscriptionQuota { return rows }
	t.Cleanup(func() { subscriptionQuotaRows = orig })

	got := map[string]launchpadapp.SubscriptionReading{}
	for _, sub := range deskQuota(burnReading{}, rows).Subscriptions {
		got[sub.Name] = sub
	}
	if s := got["business"]; s.Measured || s.State != "unmeasured" {
		t.Errorf("unmeasured entry = %+v, want the word alone", s)
	}
	if s := got["seatless"]; s.State != "seatless" {
		t.Errorf("skipped entry = %+v, want seatless", s)
	}
	if s := got["codex"]; s.Agent != "codex" || !s.Measured || s.State != "" {
		t.Errorf("codex home = %+v, want codex, measured, no word", s)
	}
}

// The board row names each entry's holder, whom a desk draws it for, and an
// entry with none is said to the operator in rotationLines rather than drawn
// for everybody.
func TestTheBoardRowNamesEachEntrysHolder(t *testing.T) {
	now := time.Now()
	rows := rotationQuotaRows(agentrundomain.Holders{}.Apply([]agentrundomain.Entry{
		{Name: "mara", Account: "mara@acme.example", Quota: readingOf(0.5, now.Add(time.Hour))},
		{Name: "codex", Agent: "codex", Quota: readingOf(0.5, now.Add(time.Hour))},
	}), now)
	subs := deskQuota(burnReading{}, rows).Subscriptions
	if subs[0].Owner != "mara@acme.example" || subs[1].Owner != "" {
		t.Errorf("owners = %q, %q, want mara's address and none", subs[0].Owner, subs[1].Owner)
	}
	lines := rotationLines(rows)
	if slices.Contains(lines[0].Detail, ownerUnknown) || !slices.Contains(lines[1].Detail, ownerUnknown) {
		t.Errorf("details = %q / %q, want the unknown owner said on codex alone", lines[0].Detail, lines[1].Detail)
	}
}

// Collect already attached each worktree's sessions; the snapshot's Agents is
// them again, keyed by root, rather than a second walk of the same sessions.
func TestBoardAgentsAreTheSessionsCollectAttached(t *testing.T) {
	session := workspacedomain.AgentSession{LastWrite: time.Now()}
	board := workspacedomain.Board{Repos: []workspacedomain.Repo{{Branches: []workspacedomain.Branch{
		{Name: "main", Worktree: &workspacedomain.Worktree{Path: "/w/main"}, Agents: []workspacedomain.AgentSession{session}},
		{Name: "idle", Worktree: &workspacedomain.Worktree{Path: "/w/idle"}},
		{Name: "remote"},
	}}}}
	agents, err := boardAgents(board)
	if err != nil || len(agents) != 1 || len(agents["/w/main"]) != 1 {
		t.Errorf("boardAgents = %+v, %v; want main's one session", agents, err)
	}

	failed := errors.New("sessions unreadable")
	board.Sources = []workspacedomain.SourceState{{Name: workspacedomain.SourceAgents, Err: failed}}
	if _, err := boardAgents(board); !errors.Is(err, failed) {
		t.Errorf("a failed agents source answered %v, want its failure", err)
	}
}

// The session-list row answers from the sessions alone: a desk polling it
// every second never waits on, nor starts, a board read.
func TestTheSessionRowAnswersWithoutTheBoard(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	w := apiWorker{board: &boardShare{readBoard: func(context.Context) surfaceapi.Answer {
		t.Error("the session row read the board")
		return surfaceapi.Answer{}
	}}}

	a, err := w.AgentSessions(t.Context())
	if err != nil {
		t.Fatalf("AgentSessions: %v", err)
	}
	if _, ok := a.Data[surfaceapi.AgentSessionsKey]; !ok {
		t.Errorf("answer %+v carries no %q", a, surfaceapi.AgentSessionsKey)
	}
}

// A board read asks the rotation once, though the quota tab and the pads both
// draw it: each ask waits on the usage endpoint, an account at a time.
func TestABoardReadAsksTheRotationOnce(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("CAPPY_STATUS_SOURCES", "none")
	var asks atomic.Int32
	orig := subscriptionQuotaRows
	subscriptionQuotaRows = func(context.Context) []subscriptionQuota { asks.Add(1); return nil }
	t.Cleanup(func() { subscriptionQuotaRows = orig })

	apiWorker{}.readBoard(t.Context())
	if n := asks.Load(); n != 1 {
		t.Errorf("one board read asked the rotation %d times, want 1", n)
	}
}

// Once the rotation has been read, a board read never waits on the next one:
// it draws the last, and an older one starts a single refresh behind it.
func TestAKeptRotationAnswersWhileItRefreshes(t *testing.T) {
	now := time.Now()
	release := make(chan struct{})
	var asks atomic.Int32
	kept := &keptQuota{now: func() time.Time { return now }, read: func(context.Context) []subscriptionQuota {
		if asks.Add(1) > 1 {
			<-release
		}
		return []subscriptionQuota{{Name: string(rune('0' + asks.Load()))}}
	}}

	if rows := kept.rows(t.Context()); len(rows) != 1 || rows[0].Name != "1" {
		t.Fatalf("first read = %+v, want read 1", rows)
	}
	now = now.Add(quotaRefreshAfter + time.Second)
	for range 3 {
		if rows := kept.rows(t.Context()); rows[0].Name != "1" {
			t.Errorf("a read during the refresh = %+v, want the last, 1", rows)
		}
	}
	close(release)
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && kept.rows(t.Context())[0].Name != "2" {
		time.Sleep(time.Millisecond)
	}
	if n := asks.Load(); n != 2 {
		t.Errorf("%d reads of the rotation, want the first and one refresh", n)
	}
	if rows := kept.rows(t.Context()); rows[0].Name != "2" {
		t.Errorf("after the refresh = %+v, want read 2", rows)
	}
}

// A board draws GitHub's last reading without waiting on it, so a reading
// taken behind it must say so on the events stream, or a desk would draw the
// last one until something else happened.
func TestAPullRequestRefreshIsAnnouncedOnTheEventsStream(t *testing.T) {
	clitest.IsolatedStore(t)
	for _, name := range append([]string{envGitHubAppKey}, githubCredentialNames...) {
		t.Setenv(name, "")
	}
	events := surfaceapi.NewBroker(4)
	_, _, live, stop := events.Subscribe(0)
	defer stop()

	reading := boardPullRequests(events).Reading(context.Background(), nil)
	if !reading.At.IsZero() {
		t.Errorf("the first board read drew a reading taken at %v, want none yet", reading.At)
	}
	select {
	case e := <-live:
		if e.Kind != surfaceapi.EventBoard {
			t.Errorf("event = %s, want %s", e.Kind, surfaceapi.EventBoard)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the refresh landed unannounced")
	}
}

// A board read's response names its stages in Server-Timing — the burn, the
// rotation, Collect's own, the tasks, the launches and the loop's schedule —
// so a slow board says where it was slow to whoever asked for it.
func TestABoardReadNamesItsStagesInServerTiming(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("CAPPY_CLAUDE_CONFIG_DIRS", "")
	t.Setenv(envStatusSources, "none")
	worker := apiWorker{board: &boardShare{}, chat: &chatState{}}
	worker.board.readBoard = worker.readBoard
	handler := steptrace.New(steptrace.Options{Logger: slog.New(slog.DiscardHandler)}).Handler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := worker.Board(r.Context()); err != nil {
			t.Error(err)
		}
		_, _ = io.WriteString(w, "{}")
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/board", nil))

	timing := rec.Header().Get("Server-Timing")
	for _, stage := range []string{"board", "burn", "quota", "collect", "discover", "readRepos", "countTrees", "tasks", "launches", "loopSchedule"} {
		if !strings.Contains(timing, stage+";dur=") {
			t.Errorf("Server-Timing %q names no %s", timing, stage)
		}
	}
}

// The whole snapshot a board read assembles, for a measured burn, two
// measured rotation rows and a board kept afresh, pinned field by field so
// a change in how deskSnapshot composes its parts shows as a change here.
// The sources' reading times are the clock's and the quota tab is pinned
// as its own reading, the tab's drawing being its own tests'.
func TestADeskSnapshotIsEveryPartForTheSameInputs(t *testing.T) {
	clitest.IsolatedStore(t)
	t.Setenv("HOME", t.TempDir())
	t.Setenv("CAPPY_WORKSPACE_ROOT", t.TempDir())
	t.Setenv("CAPPY_CLAUDE_CONFIG_DIRS", "")
	t.Setenv(envStatusSources, "none")
	t.Setenv(envLoopUnits, "")
	t.Setenv(agentrun.EnvClaudeCredentials, t.TempDir())
	now := time.Now()
	rows := rotationQuotaRows([]agentrundomain.Entry{
		{Name: "business", Quota: readingOf(0.25, now.Add(time.Hour))},
		{Name: "codex", Agent: "codex", Quota: readingOf(0.5, now.Add(time.Hour))},
	}, now)
	burn := burnReading{Burn: agentrundomain.Burn{Samples: 1, LastFiveHours: 300, MedianFiveHours: 200, Ratio: 1.5}}

	s := deskSnapshot(t.Context(), burn, rows, boardKept{})
	held := func(context.Context) []subscriptionQuota { return rows }
	if want, _ := (boardQuota{read: heldQuota(burn, held)}).QuotaBoard(t.Context()); s.Quota != want {
		t.Errorf("quota tab = %q, want the rotation and burn handed, %q", s.Quota, want)
	}
	s.Quota = ""
	for i := range s.Board.Sources {
		s.Board.Sources[i].RefreshedAt = time.Time{}
	}
	got, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"Board":{"Repos":null,"Sources":[{"Name":"git","RefreshedAt":"0001-01-01T00:00:00Z","Skipped":false,"Err":null},{"Name":"github","RefreshedAt":"0001-01-01T00:00:00Z","Skipped":true,"Err":null},{"Name":"agents","RefreshedAt":"0001-01-01T00:00:00Z","Skipped":true,"Err":null}]},` +
		`"Digest":{"finished":{"text":"","tasks":0,"provenance":{"claim":""}},"open":{"text":"","tasks":0,"provenance":{"claim":""}},"inputHash":"","composedAt":"0001-01-01T00:00:00Z"},` +
		`"Agents":null,"Tasks":{"Tasks":[],"StateErr":null},"Schedules":[],"Questions":null,"Launches":[],` +
		`"Pacing":{"Agents":1,"Reason":"the last five hours are 1.50x this machine's median","BurnKnown":true,"BurnRatio":1.5,"Floor":{"Read":true,"Held":false,"Share":0.1,"Left":0,"Resets":"0001-01-01T00:00:00Z"}},` +
		`"Burn":{"Known":true,"Ratio":1.5,"PacingKnown":true,"Pacing":{"Held":0,"HoldReason":"","Boosted":0,"BoostAgents":0},"Hourly":null,"At":"0001-01-01T00:00:00Z","MedianFiveHours":200},` +
		`"LoopPacing":{"Held":0,"HoldReason":"","Boosted":0,"BoostAgents":0},` +
		`"LoopStep":{"Phase":"","Until":"0001-01-01T00:00:00Z","Slots":{"Idle":"","Running":0,"Cap":0,"Exits":0,"Waiting":0,"Until":"0001-01-01T00:00:00Z","Detail":"","Left":null,"Closed":0}},` +
		`"Schedule":0,"Plan":"","Upcoming":[],"PlanOrder":null,"Quota":"","Chat":{"Known":false,"Polling":false,"Why":""},"Failed":{"Schedule":"CAPPY_LOOP_UNITS is unset, so no host's loop units are here to read"}}`
	if string(got) != want {
		t.Errorf("snapshot =\n%s\nwant\n%s", got, want)
	}
}

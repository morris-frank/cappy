package app_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// rollouts answers app.Quotas with one stated reading per home.
type rollouts map[string]domain.Quota

func (r rollouts) Read(_ context.Context, home string) (domain.Quota, error) {
	return r[home], nil
}

var codexNow = time.Date(2026, 9, 26, 11, 30, 0, 0, time.UTC)

func codexQuota(read time.Time, five, week float64, fiveReset, weekReset time.Time) domain.Quota {
	return domain.Quota{ReadAt: read, Windows: []domain.QuotaWindow{
		{Name: "primary", Kind: domain.QuotaSession, Utilization: five, ResetsAt: fiveReset},
		{Name: "secondary", Kind: domain.QuotaWeekly, Utilization: week, ResetsAt: weekReset},
	}}
}

// A window past its resets_at has refilled since the turn that stated it, so
// its number is about a window that no longer exists: dropped, never read as
// 0%. A reading with no window left is no reading at all.
func TestACodexReadingPastItsResetIsNoReading(t *testing.T) {
	read := codexNow.Add(-6 * time.Hour)
	q, why := app.CodexReading(codexQuota(read, 0.9, 0.4, codexNow.Add(-time.Hour), codexNow.Add(48*time.Hour)), nil, codexNow)
	if why != "" || len(q.Windows) != 1 || q.Windows[0].Kind != domain.QuotaWeekly {
		t.Fatalf("reading = %+v, %q; want the weekly window alone", q, why)
	}

	for _, tc := range []struct {
		name string
		q    domain.Quota
		err  error
		want string
	}{
		{"both windows reset", codexQuota(read, 0.9, 0.4, codexNow.Add(-time.Hour), codexNow.Add(-time.Minute)), nil, "expired: stated 6h ago"},
		{"no rate_limits", domain.Quota{}, nil, "its rollouts state no rate_limits"},
		{"unreadable", domain.Quota{}, errors.New("permission denied"), "its rollouts could not be read"},
	} {
		q, why := app.CodexReading(tc.q, tc.err, codexNow)
		if q.Known() || why != tc.want {
			t.Fatalf("%s: reading = %+v, %q; want no reading, %q", tc.name, q, why, tc.want)
		}
	}
}

// The codex home is one more rotation entry, measured from its own rollouts,
// and it is drawn after every Claude entry because that is where a launch
// takes it: only once they are all out.
func TestReadRotationMeasuresTheCodexHomeLast(t *testing.T) {
	env := map[string]string{app.EnvClaudeCredentials: "/p/m", app.EnvCodexCredential: "/home/op/.codex"}
	codex := rollouts{"/home/op/.codex": codexQuota(codexNow.Add(-10*time.Minute), 0.04, 0.18, codexNow.Add(5*time.Hour), codexNow.Add(72*time.Hour))}
	got := app.ReadRotation(context.Background(), func(k string) string { return env[k] },
		accountsOf{"/p/m": "m@x"}, nil, nil, codex, nil, domain.Pins{}, codexNow)
	usable, _ := domain.Order(got, codexNow)
	if len(usable) != 2 || usable[0].Name != "m" || usable[1].Name != ".codex" || usable[1].Agent != "codex" {
		t.Fatalf("usable = %+v, want m then the codex home", usable)
	}
	if !usable[1].Measured() || usable[1].Dir != "/home/op/.codex" {
		t.Fatalf("codex = %+v, want measured from its home", usable[1])
	}

	codex["/home/op/.codex"] = domain.Quota{}
	got = app.ReadRotation(context.Background(), func(k string) string { return env[k] },
		accountsOf{"/p/m": "m@x"}, nil, nil, codex, nil, domain.Pins{}, codexNow)
	if e := got[len(got)-1]; e.Measured() || e.Unmeasured != "its rollouts state no rate_limits" {
		t.Fatalf("codex = %+v, want unmeasured with the reason", e)
	}
}

// A secondary window at 100% parks the codex slot before any launch spends
// it, until the reset its rollout stated — exactly as a spent Claude account
// is parked on its usage reading.
func TestASpentCodexHomeIsParkedBeforeALaunch(t *testing.T) {
	clock := &frozen{at: codexNow}
	weekReset := codexNow.Add(72 * time.Hour)
	codexSlot := domain.Slot{Agent: "codex", Credential: domain.Credential{Name: ".codex", Env: []string{"CODEX_HOME=/home/op/.codex"}}}
	codex := rollouts{"/home/op/.codex": codexQuota(codexNow.Add(-time.Minute), 0.04, 1, codexNow.Add(5*time.Hour), weekReset)}
	creds := app.NewCredentials(claude("personal"), codexSlot)
	creds.Exhausted(claude("personal"), codexNow)
	starter := &fakeStarter{}
	registry := domain.Registry{"claude": {Name: "claude"}, "codex": {Name: "codex", Command: []string{"codex", "exec"}}}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Registry: registry, Now: clock.now, Credentials: creds, Codex: codex}

	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if starter.argv[0] != "claude" {
		t.Fatalf("launched %q, want claude — the spent codex home was fallen through to", starter.argv[0])
	}
	if got := creds.Available("codex", weekReset.Add(-time.Minute)); len(got) != 0 {
		t.Fatalf("codex available = %+v, want parked until its weekly reset", got)
	}

	// With room, the same home is the fallback it is configured to be.
	codex["/home/op/.codex"] = codexQuota(codexNow.Add(-time.Minute), 0.04, 0.18, codexNow.Add(5*time.Hour), weekReset)
	fresh := app.NewCredentials(claude("personal"), codexSlot)
	fresh.Exhausted(claude("personal"), codexNow)
	svc.Credentials = fresh
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CODEX_HOME=/home/op/.codex"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q", starter.env, want)
	}
}

// CAPPY_CODEX_HOMES is CAPPY_CLAUDE_CONFIG_DIRS's form for codex: one slot per
// home, in the order given, CAPPY_CODEX_HOME its one-element spelling and
// counted once, and an excluded home no slot at all. Two homes sharing a base
// name are told apart by their paths.
func TestCodexHomesAreOneSlotEach(t *testing.T) {
	sep := string(filepath.ListSeparator)
	env := map[string]string{
		app.EnvCodexCredentials: "/h/work" + sep + "/h/own" + sep + "/a/.codex" + sep + "/b/.codex",
		app.EnvCodexCredential:  "/h/work",
	}
	var got []string
	for _, slot := range app.CredentialsFromEnv(context.Background(), func(k string) string { return env[k] }, nil, domain.Pins{Exclude: []string{"own"}}).Slots() {
		got = append(got, slot.Agent+":"+slot.Credential.Name+":"+slot.Credential.Env[0])
	}
	want := []string{"codex:work:CODEX_HOME=/h/work", "codex:a-codex:CODEX_HOME=/a/.codex", "codex:b-codex:CODEX_HOME=/b/.codex"}
	if !slices.Equal(got, want) {
		t.Fatalf("slots = %q, want %q", got, want)
	}

	one := map[string]string{app.EnvCodexCredential: "/home/op/.codex"}
	slots := app.CredentialsFromEnv(context.Background(), func(k string) string { return one[k] }, nil, domain.Pins{}).Slots()
	if len(slots) != 1 || slots[0].Credential.Name != ".codex" {
		t.Fatalf("slots = %+v, want CAPPY_CODEX_HOME alone to be the one home it always was", slots)
	}
}

// Codex homes rotate among themselves exactly as Claude accounts do: spent is
// skipped with its reason, the rest most headroom first, a pin over headroom
// and an exclude out — and every one of them after every Claude entry.
func TestReadRotationOrdersCodexHomesByHeadroom(t *testing.T) {
	sep := string(filepath.ListSeparator)
	env := map[string]string{app.EnvClaudeCredentials: "/p/m", app.EnvCodexCredentials: "/h/spent" + sep + "/h/low" + sep + "/h/high" + sep + "/h/gone"}
	week := codexNow.Add(72 * time.Hour)
	codex := rollouts{
		"/h/spent": codexQuota(codexNow.Add(-time.Minute), 0.04, 1, codexNow.Add(5*time.Hour), week),
		"/h/low":   codexQuota(codexNow.Add(-time.Minute), 0.04, 0.7, codexNow.Add(5*time.Hour), week),
		"/h/high":  codexQuota(codexNow.Add(-time.Minute), 0.04, 0.1, codexNow.Add(5*time.Hour), week),
	}
	read := func(pins domain.Pins) (usable, skipped []string) {
		u, s := domain.Order(app.ReadRotation(context.Background(), func(k string) string { return env[k] },
			accountsOf{"/p/m": "m@x"}, nil, nil, codex, nil, pins, codexNow), codexNow)
		for _, e := range u {
			usable = append(usable, e.Name)
		}
		for _, e := range s {
			why, _ := e.Unavailability(codexNow)
			skipped = append(skipped, e.Name+" "+why.Reason)
		}
		return usable, skipped
	}
	usable, skipped := read(domain.Pins{Exclude: []string{"gone"}})
	if want := []string{"m", "high", "low"}; !slices.Equal(usable, want) {
		t.Fatalf("usable = %q, want %q", usable, want)
	}
	if want := []string{"spent spent", "gone excluded"}; !slices.Equal(skipped, want) {
		t.Fatalf("skipped = %q, want %q", skipped, want)
	}
	if usable, _ = read(domain.Pins{Last: []string{"high"}}); !slices.Equal(usable, []string{"m", "low", "gone", "high"}) {
		t.Fatalf("usable = %q, want the pinned home last whatever its headroom", usable)
	}
}

// A launch falling through to codex takes the home with the most headroom and
// parks the spent one, as it does among Claude accounts.
func TestALaunchTakesTheCodexHomeWithTheMostHeadroom(t *testing.T) {
	week := codexNow.Add(72 * time.Hour)
	home := func(dir string) domain.Slot {
		return domain.Slot{Agent: "codex", Credential: domain.Credential{Name: filepath.Base(dir), Env: []string{"CODEX_HOME=" + dir}}}
	}
	codex := rollouts{
		"/h/spent": codexQuota(codexNow.Add(-time.Minute), 0.04, 1, codexNow.Add(5*time.Hour), week),
		"/h/low":   codexQuota(codexNow.Add(-time.Minute), 0.04, 0.7, codexNow.Add(5*time.Hour), week),
		"/h/high":  codexQuota(codexNow.Add(-time.Minute), 0.04, 0.1, codexNow.Add(5*time.Hour), week),
	}
	creds := app.NewCredentials(claude("personal"), home("/h/spent"), home("/h/low"), home("/h/high"))
	creds.Exhausted(claude("personal"), codexNow)
	starter := &fakeStarter{}
	registry := domain.Registry{"claude": {Name: "claude"}, "codex": {Name: "codex", Command: []string{"codex", "exec"}}}
	svc := app.Service{Starter: starter, Runs: &fakeRuns{}, Registry: registry, Now: (&frozen{at: codexNow}).now, Credentials: creds, Codex: codex}
	if err := svc.Launch(context.Background(), app.SessionRequest{Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt"}); err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if want := []string{"CODEX_HOME=/h/high"}; !slices.Equal(starter.env, want) {
		t.Fatalf("env = %q, want %q", starter.env, want)
	}
	if got := creds.Available("codex", week.Add(-time.Minute)); len(got) != 2 {
		t.Fatalf("codex available = %+v, want the spent home parked until its reset", got)
	}
}

package app_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
)

// fakeSlices stages each owner's slice from held, recording who was asked
// and how many staged slices are still on disk.
type fakeSlices struct {
	held   map[string]map[string]string
	err    error
	asked  []string
	staged int
}

func (f *fakeSlices) StageSlice(_ context.Context, owner string) (app.StagedSlice, error) {
	f.asked = append(f.asked, owner)
	if f.err != nil {
		return app.StagedSlice{}, f.err
	}
	var files []domain.SliceFile
	var data bytes.Buffer
	keys := make([]string, 0, len(f.held[owner]))
	for key := range f.held[owner] {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		files = append(files, domain.SliceFile{Key: key, Size: int64(len(f.held[owner][key]))})
		data.WriteString(f.held[owner][key])
	}
	f.staged++
	return app.StagedSlice{Files: files, Bytes: &data, Remove: func() { f.staged-- }}, nil
}

// readingStarter reads the launch's stdin whole before the process "exits",
// as the owner's launch does, then ends with exit.
type readingStarter struct {
	argv  []string
	stdin []byte
	err   error
	exit  error
}

func (r *readingStarter) Start(_ context.Context, _ string, argv, _ []string, stdin io.Reader, _, _ io.Writer, onDone func(error)) error {
	r.argv = argv
	if stdin != nil {
		r.stdin, _ = io.ReadAll(stdin)
	}
	if r.err != nil {
		return r.err
	}
	onDone(r.exit)
	return nil
}

func sliceLaunch(t *testing.T, source *fakeSlices, starter *readingStarter, owner string) (domain.Handoff, string, string) {
	t.Helper()
	svc := app.Service{
		Starter: starter, Runs: &fakeRuns{},
		Credentials: app.NewCredentials(), Owners: twoOwners(),
		AsOwner: &app.AsOwner{Worker: "/srv/w/bin/cappy-worker", Slices: source},
	}
	var said string
	err := svc.Launch(context.Background(), app.SessionRequest{
		Agent: "claude", Prompt: "x", WorkDir: "/tmp/wt", Owner: owner, SavedTask: "measure-it",
		OnSliceNotFetched: func(words string) { said = words },
	})
	if err != nil && !errors.Is(err, starter.err) {
		t.Fatalf("Launch: %v", err)
	}
	if starter.stdin == nil {
		return domain.Handoff{}, "", said
	}
	r := bytes.NewReader(starter.stdin)
	handoff, err := domain.ReadHandoff(r)
	if err != nil {
		t.Fatal(err)
	}
	rest, _ := io.ReadAll(r)
	return handoff, string(rest), said
}

// Owner A's launch is handed A's slice alone, after its handoff line and as
// A's user, its agent told where it is; the staging is removed when the run
// ends, also when it failed or never started.
func TestAnAttributedLaunchIsHandedOnlyItsOwnersSlice(t *testing.T) {
	held := map[string]map[string]string{
		"ada@example.org": {"sha256:a": "ada's meeting", "intake/teams/a": "ada's turns"},
		"bo@example.org":  {"sha256:b": "bo's meeting"},
	}
	for _, exit := range []error{nil, errors.New("exit status 1")} {
		source, starter := &fakeSlices{held: held}, &readingStarter{exit: exit}
		handoff, rest, said := sliceLaunch(t, source, starter, "ada@example.org")
		if !slices.Equal(source.asked, []string{"ada@example.org"}) {
			t.Errorf("asked for %q, want ada's slice alone", source.asked)
		}
		want := []domain.SliceFile{{Key: "intake/teams/a", Size: 11}, {Key: "sha256:a", Size: 13}}
		prompt, sliced := strings.CutPrefix(rest, "ada's turnsada's meeting")
		if !reflect.DeepEqual(handoff.Slice, want) || !sliced || !strings.HasPrefix(prompt, "x") {
			t.Errorf("handed %+v then %q, want ada's files alone and then the prompt", handoff.Slice, rest)
		}
		if !slices.ContainsFunc(starter.argv, func(a string) bool { return strings.HasSuffix(a, "mario-ada") }) || !strings.Contains(prompt, app.SliceInstruction) {
			t.Errorf("argv %q, prompt %q, want it run as mario-ada and told of $%s", starter.argv, prompt, domain.SliceEnv)
		}
		if source.staged != 0 || said != "" {
			t.Errorf("exit %v: %d staged slices left, said %q", exit, source.staged, said)
		}
	}

	source := &fakeSlices{held: held}
	sliceLaunch(t, source, &readingStarter{err: errors.New("no docker")}, "ada@example.org")
	if source.staged != 0 {
		t.Errorf("a launch that never started left %d staged slices", source.staged)
	}
}

// A shared task, with no owner, is handed no slice and asks for none.
func TestASharedTaskGetsNoSlice(t *testing.T) {
	source := &fakeSlices{}
	handoff, _, said := sliceLaunch(t, source, &readingStarter{}, "")
	if len(source.asked) != 0 || handoff.Slice != nil || said != "" {
		t.Errorf("asked %q, handed %+v, said %q, want nothing", source.asked, handoff.Slice, said)
	}
}

// A refused fetch still launches, hands no directory that would read as
// nothing found, and says the slice was not fetched, in words.
func TestARefusedSliceStillLaunchesAndSaysSo(t *testing.T) {
	starter := &readingStarter{}
	handoff, _, said := sliceLaunch(t, &fakeSlices{err: errors.New("serve refused (403): only [serve] slice_reader names an owner")}, starter, "ada@example.org")
	if handoff.Slice != nil || slices.ContainsFunc(starter.argv, func(a string) bool { return strings.Contains(a, app.SliceInstruction) }) {
		t.Errorf("handed %+v, argv %q, want no slice", handoff.Slice, starter.argv)
	}
	if !strings.HasPrefix(said, "slice not fetched: serve refused (403)") {
		t.Errorf("said %q, want slice not fetched and why", said)
	}
}

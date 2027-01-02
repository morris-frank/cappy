package console_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/console"
)

// operation builds a valid operation, so each test below states only the field
// it is about.
func operation(name string, bindings ...console.Binding) console.Operation {
	if len(bindings) == 0 {
		bindings = []console.Binding{{Surface: console.SurfaceWorker, Verb: name}}
	}
	return console.Operation{
		Name:       name,
		Summary:    "does " + name,
		Capability: "workspace",
		Bindings:   bindings,
	}
}

// Default panics on an invalid catalogue, so this is the test that keeps that
// panic unreachable. Every invariant below is one a surface routes on.
func TestDefaultIsAValidCatalogue(t *testing.T) {
	catalogue := console.Default()

	if len(catalogue.Operations()) == 0 {
		t.Fatal("the catalogue is empty, so no surface can offer anything")
	}
	for _, surface := range console.Surfaces() {
		if len(catalogue.For(surface)) == 0 {
			t.Errorf("%s offers no operation at all, which is a surface nothing can reach", surface)
		}
	}
}

func TestNewRejectsWhatASurfaceCannotRouteOn(t *testing.T) {
	for _, tt := range []struct {
		name string
		give []console.Operation
		want string
	}{
		{
			name: "two operations under one name",
			give: []console.Operation{operation("status"), operation("status")},
			want: "declared twice",
		},
		{
			// The failure this package exists to prevent, in catalogue
			// form: one verb, two meanings, and a surface that has to
			// guess which one the human meant.
			name: "one verb claimed by two operations on one surface",
			give: []console.Operation{
				operation("quota", console.Binding{Surface: console.SurfaceSlack, Verb: "status"}),
				operation("board", console.Binding{Surface: console.SurfaceSlack, Verb: "status"}),
			},
			want: "claimed by both",
		},
		{
			// A chat command and a route segment cannot sit below another,
			// so a path there is a verb nothing could type.
			name: "a path on a surface that cannot nest",
			give: []console.Operation{
				operation("runs", console.Binding{Surface: console.SurfaceSlack, Verb: "tasks list"}),
			},
			want: "cannot nest",
		},
		{
			name: "a path with a doubled space",
			give: []console.Operation{
				operation("runs", console.Binding{Surface: console.SurfaceWorker, Verb: "tasks  list"}),
			},
			want: "single spaces",
		},
		{
			name: "an operation no surface offers",
			give: []console.Operation{{Name: "orphan", Summary: "s", Capability: "workspace"}},
			want: "offered by no surface",
		},
		{
			name: "an argument that is taken but not named",
			give: []console.Operation{func() console.Operation {
				op := operation("ingest")
				op.Arity = console.ArityOne
				return op
			}()},
			want: "does not name it",
		},
		{
			name: "an argument that is named but not taken",
			give: []console.Operation{func() console.Operation {
				op := operation("runs")
				op.Argument = "path"
				return op
			}()},
			want: "takes no argument but names one",
		},
		{
			name: "an unknown surface",
			give: []console.Operation{operation("ingest", console.Binding{Surface: "carrier-pigeon", Verb: "ingest"})},
			want: "unknown surface",
		},
		{
			name: "no summary, so a menu would show a blank line",
			give: []console.Operation{{Name: "ingest", Capability: "intake", Bindings: []console.Binding{{Surface: console.SurfaceWorker, Verb: "ingest"}}}},
			want: "has no summary",
		},
		{
			name: "no capability, so nothing says what answers it",
			give: []console.Operation{{Name: "ingest", Summary: "s", Bindings: []console.Binding{{Surface: console.SurfaceWorker, Verb: "ingest"}}}},
			want: "names no capability",
		},
		{
			// A chat surface lowercases the commands it advertises, so a
			// mixed-case verb would be offered as something the human
			// cannot type back.
			name: "a verb that is not lowercase",
			give: []console.Operation{operation("ingest", console.Binding{Surface: console.SurfaceWorker, Verb: "Ingest"})},
			want: "not lowercase",
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			_, err := console.New(tt.give)
			if err == nil {
				t.Fatalf("New() accepted %s", tt.name)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("New() error = %q, want it to mention %q", err, tt.want)
			}
		})
	}
}

// Two operations may share a verb across different surfaces — which is not a
// nicety: two different operations each typed `status` on their own surface
// must both resolve.
func TestOneVerbOnTwoSurfacesIsNotACollision(t *testing.T) {
	catalogue, err := console.New([]console.Operation{
		operation("status", console.Binding{Surface: console.SurfaceWorker, Verb: "status"}),
		operation("quota", console.Binding{Surface: console.SurfaceSlack, Verb: "status"}),
	})
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}

	cli, ok := catalogue.Resolve(console.SurfaceWorker, "status")
	if !ok || cli.Name != "status" {
		t.Errorf("cli status resolved to %+v, %v; want the status operation", cli, ok)
	}
	chat, ok := catalogue.Resolve(console.SurfaceSlack, "status")
	if !ok || chat.Name != "quota" {
		t.Errorf("slack status resolved to %+v, %v; want the quota operation", chat, ok)
	}
}

func TestResolveDoesNotAnswerForASurfaceThatDoesNotOfferIt(t *testing.T) {
	catalogue := console.Default()

	// `teams` is a cappy-corpus operation, typed `capture pull teams` there. A chat
	// surface asking for it must be told no, so it can answer "unknown
	// command" rather than route something it cannot run.
	if op, ok := catalogue.Resolve(console.SurfaceSlack, "teams"); ok {
		t.Errorf("slack resolved teams to %+v, want no match", op)
	}
	if op, ok := catalogue.Resolve(console.SurfaceWorker, "teams"); ok {
		t.Errorf("cli resolved teams to %+v, want no match: it left with the tenant credentials", op)
	}
	if _, ok := catalogue.Resolve(console.SurfaceCorpus, "capture pull teams"); !ok {
		t.Error("cappy-corpus cannot resolve capture pull teams, which it is the surface for")
	}
	if _, ok := catalogue.Lookup("capture-pull-teams"); !ok {
		t.Error("Lookup cannot find teams by name")
	}
	if _, ok := catalogue.Lookup("no-such-operation"); ok {
		t.Error("Lookup invented an operation")
	}
}

func TestPlaceholderRendersTheArgumentOnce(t *testing.T) {
	catalogue := console.Default()

	unschedule, _ := catalogue.Lookup("backlog-unschedule")
	if got := unschedule.PlaceholderFor(console.SurfaceWorker); got != "<task>" {
		t.Errorf("unschedule placeholder = %q, want <task>", got)
	}
	if got := unschedule.Verb(console.SurfaceWorker); got != "backlog unschedule" {
		t.Errorf("unschedule cappy-worker verb = %q, want backlog unschedule", got)
	}
	if got := unschedule.Verb(console.SurfaceSlack); got != "" {
		t.Errorf("unschedule slack verb = %q, want empty: the chat surface does not offer it", got)
	}

	runs, _ := catalogue.Lookup("account-runs")
	if got := runs.PlaceholderFor(console.SurfaceWorker); got != "" {
		t.Errorf("runs placeholder = %q, want empty", got)
	}
}

// A binding may take a different shape from the operation it offers, which is
// the whole reason Shape exists: `speak` reads a file in a terminal and the
// words themselves over the API. The two accessors have to answer per surface, or a
// menu advertises the other surface's argument.
func TestABindingsShapeOverridesTheOperationsOwn(t *testing.T) {
	catalogue := console.Default()

	speak, _ := catalogue.Lookup("speech-say")
	if got := speak.PlaceholderFor(console.SurfaceWorker); got != "[path]" {
		t.Errorf("speak cappy-worker placeholder = %q, want [path]: bare, it reads stdin", got)
	}
	if got := speak.PlaceholderFor(console.SurfaceAPI); got != "<text>" {
		t.Errorf("speak api placeholder = %q, want <text>: the worker has no path to read", got)
	}
	if got := speak.ArityFor(console.SurfaceAPI); got != console.ArityText {
		t.Errorf("speak api arity = %v, want ArityText", got)
	}

	transcribe, _ := catalogue.Lookup("recording-transcribe")
	if got := transcribe.PlaceholderFor(console.SurfaceAPI); got != "" {
		t.Errorf("transcribe api placeholder = %q, want empty: the request body is the recording", got)
	}
	if got := transcribe.ArityFor(console.SurfaceWorker); got != console.ArityOne {
		t.Errorf("transcribe cappy-worker arity = %v, want ArityOne", got)
	}
}

// Two arguments are two placeholders, each bracketed as one would be.
func TestTwoArgumentsAreRenderedAsTwoPlaceholders(t *testing.T) {
	done, _ := console.Default().Lookup("backlog-finish")
	if got := done.PlaceholderFor(console.SurfaceWorker); got != "<task> <pull-request-url>" {
		t.Errorf("task-done placeholder = %q, want each argument bracketed", got)
	}
}

// An optional argument is only visible before it is left out, so the brackets
// are the whole of how a usage line and a menu say so.
func TestAnOptionalArgumentIsRenderedInBrackets(t *testing.T) {
	speak, _ := console.Default().Lookup("speech-say")
	if got := speak.ArityFor(console.SurfaceWorker); got != console.ArityOptionalOne {
		t.Errorf("speak cappy-worker arity = %v, want ArityOptionalOne", got)
	}
	if got := speak.PlaceholderFor(console.SurfaceWorker); got != "[path]" {
		t.Errorf("speak placeholder = %q, want [path]: <path> would read as required", got)
	}
}

// A shape is validated the way an operation's own contract is, because the two
// say the same thing about different scopes — an unnamed argument is as
// unrenderable on a binding as it is on a row.
func TestNewRefusesAShapeThatDoesNotNameItsArgument(t *testing.T) {
	_, err := console.New([]console.Operation{{
		Name: "speak", Summary: "s", Capability: "transform/speak",
		Bindings: []console.Binding{{
			Surface: console.SurfaceSlack, Verb: "speak",
			Shape: &console.Shape{Arity: console.ArityText},
		}},
	}})
	if err == nil {
		t.Fatal("New() accepted a binding that takes an argument and does not name it")
	}
}

// A body's list and flag are fields of the API's JSON, so New refuses them
// anywhere a body is not spelled, or where they collide with an argument.
func TestNewRefusesAListOrFlagTheSurfaceCannotSpell(t *testing.T) {
	for name, binding := range map[string]console.Binding{
		"chat list":        {Surface: console.SurfaceSlack, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", List: "tasks"}},
		"chat flag":        {Surface: console.SurfaceSlack, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", Flags: []string{"shared"}}},
		"list of nothing":  {Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityNone, List: "tasks"}},
		"list is argument": {Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", List: "task"}},
		"flag is list":     {Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", List: "tasks", Flags: []string{"tasks"}}},
		"two-word flag":    {Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", Flags: []string{"be shared"}}},
		"flag twice":       {Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", Flags: []string{"shared", "shared"}}},
	} {
		_, err := console.New([]console.Operation{{
			Name: "add", Summary: "s", Capability: "agentrun", Arity: console.ArityText, Argument: "task",
			Bindings: []console.Binding{binding},
		}})
		if err == nil {
			t.Errorf("%s: New() accepted it", name)
		}
	}
	op := console.Operation{
		Name: "add", Summary: "s", Capability: "agentrun", Arity: console.ArityText, Argument: "task",
		Bindings: []console.Binding{{Surface: console.SurfaceAPI, Verb: "add", Shape: &console.Shape{Arity: console.ArityText, Argument: "task", List: "tasks", Flags: []string{"shared", "idle"}}}},
	}
	if _, err := console.New([]console.Operation{op}); err != nil {
		t.Fatalf("New() error = %v, want an API list and flag accepted", err)
	}
	if op.ListFor(console.SurfaceAPI) != "tasks" || !slices.Equal(op.FlagsFor(console.SurfaceAPI), []string{"shared", "idle"}) {
		t.Errorf("ListFor, FlagsFor = %q, %q, want tasks, [shared idle]", op.ListFor(console.SurfaceAPI), op.FlagsFor(console.SurfaceAPI))
	}
}

// Conformance is what each surface's own test calls, so the wording of both
// failures is pinned here rather than in two places that could drift.
func TestConformanceReportsBothKindsOfDrift(t *testing.T) {
	catalogue, err := console.New([]console.Operation{
		operation("runs", console.Binding{Surface: console.SurfaceSlack, Verb: "runs"}),
		operation("clean", console.Binding{Surface: console.SurfaceSlack, Verb: "clean"}),
	})
	if err != nil {
		t.Fatalf("New() error = %v, want nil", err)
	}

	if err := catalogue.Conformance(console.SurfaceSlack, []string{"runs", "clean"}); err != nil {
		t.Errorf("Conformance() error = %v, want nil when the two sets match", err)
	}

	// The failure that reaches a human: advertised, tapped, and nothing comes
	// back.
	err = catalogue.Conformance(console.SurfaceSlack, []string{"runs"})
	if err == nil || !strings.Contains(err.Error(), "without routing them") {
		t.Errorf("Conformance() error = %v, want it to name the unrouted operation", err)
	}
	if err != nil && !strings.Contains(err.Error(), "clean") {
		t.Errorf("Conformance() error = %v, want it to name clean", err)
	}

	// The failure nobody notices: a capability that works and that no
	// surface, menu or catalogue reader knows exists.
	err = catalogue.Conformance(console.SurfaceSlack, []string{"runs", "clean", "secretly"})
	if err == nil || !strings.Contains(err.Error(), "the catalogue does not name") {
		t.Errorf("Conformance() error = %v, want it to name the uncatalogued handler", err)
	}

	// Both at once reads as one sentence rather than two errors.
	err = catalogue.Conformance(console.SurfaceSlack, []string{"runs", "secretly"})
	if err == nil || !strings.Contains(err.Error(), "and routes") {
		t.Errorf("Conformance() error = %v, want both directions in one message", err)
	}

	// A surface the catalogue offers nothing on routes nothing, and that is
	// not drift.
	if err := catalogue.Conformance(console.SurfaceWorker, nil); err != nil {
		t.Errorf("Conformance() error = %v, want nil for a surface with no rows", err)
	}
}

// A catalogue is a value, so a caller cannot reach in and change what another
// caller reads.
func TestACatalogueCannotBeEditedFromOutside(t *testing.T) {
	catalogue := console.Default()

	operations := catalogue.Operations()
	operations[0].Name = "clobbered"

	if catalogue.Operations()[0].Name == "clobbered" {
		t.Error("editing the returned slice changed the catalogue")
	}
}

// The catalogue's summaries are the one list of user-facing one-liners: every
// surface renders its help and its menu from them, so a company name added
// here would be read by all of them at once. This is a standing guard and not
// a regression test — no summary has ever named the company, and it passes
// without the tagline change it arrived with. It is here because the chrome
// that did name the company is gone, which leaves the summaries the nearest
// place a name could come back with no other test looking.
func TestNoCatalogueSummaryNamesTheCompany(t *testing.T) {
	for _, op := range console.Default().Operations() {
		if strings.Contains(strings.ToLower(op.Summary), "acme") {
			t.Errorf("%s summarises itself as %q; a summary says what the operation does, not whose it is", op.Name, op.Summary)
		}
	}
}

// Two operations may nest under one word on one surface — `tasks add` and
// `quota add` — because the verb is the whole path; the leaf alone is what a
// Cobra command's Use line holds.
func TestAVerbIsAPathAndItsLeafIsTheCommandName(t *testing.T) {
	catalogue, err := console.New([]console.Operation{
		operation("dictate-task", console.Binding{Surface: console.SurfaceWorker, Verb: "tasks add"}),
		operation("subscription-add", console.Binding{Surface: console.SurfaceWorker, Verb: "quota add"}),
	})
	if err != nil {
		t.Fatalf("New() = %v, want two paths ending in one word to be two verbs", err)
	}
	op, ok := catalogue.Resolve(console.SurfaceWorker, "quota add")
	if !ok || op.Name != "subscription-add" {
		t.Fatalf("Resolve(quota add) = %+v, %v", op, ok)
	}
	if got := op.Leaf(console.SurfaceWorker); got != "add" {
		t.Errorf("Leaf = %q, want add", got)
	}
	if _, ok := catalogue.Resolve(console.SurfaceWorker, "add"); ok {
		t.Error("Resolve(add) answered, and a bare leaf names neither")
	}
}

// The worker's API carries every act a desk client's board has, and an act
// that was only a key on `cappy-worker launch` is a row here, bound to the API
// under its own name: the route is the catalogue, so a client reads one
// list and cannot reach an act it does not name.
func TestEveryBoardActIsAnAPIRowUnderItsOwnName(t *testing.T) {
	catalogue := console.Default()
	for _, name := range []string{
		"backlog-delete", "question-answer", "question-dismiss", "backlog-start", "session-continue",
		"workspace-remove-worktree", "workspace-delete-branch", "workspace-review", "workspace-summarize", "loop-set-pace",
		"backlog-add", "backlog-schedule", "backlog-unschedule", "events", "question-list",
	} {
		op, ok := catalogue.Lookup(name)
		if !ok {
			t.Errorf("%s is not a catalogue row, so the worker's API cannot route it", name)
			continue
		}
		if _, bound := op.Binding(console.SurfaceAPI); !bound {
			t.Errorf("%s is not bound to the api surface", name)
		}
	}
	for _, op := range catalogue.For(console.SurfaceAPI) {
		if verb := op.Verb(console.SurfaceAPI); verb != op.Name {
			t.Errorf("%s is routed as %q on the api; its route is its name", op.Name, verb)
		}
	}
}

// Cappy holds no credential of cappy's, so whatever it offers a worker
// answers: every operation bound to cappy is bound to the api too, save the
// twelve that are the desk's own — open brings a window on this desktop
// forward, desk runs the desk's surfaces, each of whose acts is itself an api
// row, install-desk makes this machine's launchd run it, worker chooses which worker those rows reach, upgrade-desk installs a
// release whose signature, not the worker that carried it, vouches for it,
// vault-check reads a team checkout on this machine and spends nothing,
// git-credential hands git the token the dev was given, not one of cappy's,
// and fetch and publish copy and render what the dev's own IAP identity may
// read, which no worker's identity should shape, setup is those in order,
// login keeps the dev's own Entra refresh token in this Mac's Keychain, and
// session-push sends this machine's session files as the dev, search, list, fetch
// and vault clone and pull read as the dev or a shared reader's own account, and
// recording score and gold read transcripts on this machine and spend nothing.
func TestEveryCappyOperationIsAnsweredOverTheAPI(t *testing.T) {
	catalogue := console.Default()
	desks := map[string]bool{"session-focus": true, "desk": true, "worker": true, "upgrade-desk": true, "install-desk": true, "vault-check": true, "git-credential": true, "capture-render": true, "setup": true, "login": true, "session-push": true, "document-search": true, "document-list": true, "document-read": true, "vault-clone": true, "vault-pull": true, "recording-score": true, "recording-gold": true}
	offered := catalogue.For(console.SurfaceCappy)
	if len(offered) == 0 {
		t.Fatal("cappy offers nothing")
	}
	for _, op := range offered {
		_, overAPI := op.Binding(console.SurfaceAPI)
		switch {
		case desks[op.Name] && overAPI:
			t.Errorf("%s is the desk's own and is bound to the api", op.Name)
		case !desks[op.Name] && !overAPI:
			t.Errorf("cappy offers %s and no api row answers it, so cappy could only answer it with a credential", op.Name)
		}
	}
	for _, name := range []string{"workspace-show", "session-focus"} {
		op, _ := catalogue.Lookup(name)
		if verb := op.Verb(console.SurfaceWorker); verb != "" {
			t.Errorf("cappy-worker still offers %s as %q, and the desk left the worker", name, verb)
		}
	}
}

// cappy's library notes are capture-render's, not a row of their own: one
// verb renders everything the desk projects into the vault root, so the row's
// summary names both halves.
func TestCaptureRenderIsTheDesksWholeProjection(t *testing.T) {
	catalogue := console.Default()
	if _, found := catalogue.Lookup("capture-library"); found {
		t.Error("capture-library is a row; it was folded into capture-render")
	}
	render, found := catalogue.Lookup("capture-render")
	if !found {
		t.Fatal("capture-render is not a row")
	}
	for _, want := range []string{"meeting", "Zotero, literature and feed"} {
		if !strings.Contains(render.Summary, want) {
			t.Errorf("capture-render's summary %q does not name %q", render.Summary, want)
		}
	}
}

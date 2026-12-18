package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	linearapp "github.com/morris-frank/cappy/internal/linear/app"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/cli/clitest"
)

// savedTasks reads the library `cappy-worker backlog add` writes into, through the same
// adapter every other binding of it uses — a test that read the JSON itself
// would pass while the two disagreed about where a task lives.
func savedTasks(t *testing.T, store string) []domain.SavedTask {
	t.Helper()
	tasks, err := taskLibrary(store).List()
	if err != nil {
		t.Fatalf("list the task library: %v", err)
	}
	return tasks
}

// runTasksAdd runs `tasks add` over stdin, which execute cannot hand it.
func runTasksAdd(t *testing.T, stdin string, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := newDictateTaskCmd()
	cmd.SetArgs(args)
	cmd.SetIn(strings.NewReader(stdin))
	cmd.SetOut(&stdout)
	cmd.SetErr(&stderr)
	err := cmd.ExecuteContext(t.Context())
	return stdout.String(), stderr.String(), err
}

// The default is typed words, drafted by the pass the tasks tab's n form
// runs, with the words as typed kept beside the draft.
func TestTasksAdd_TextIsDraftedAsTheNewTaskFormDraftsIt(t *testing.T) {
	store := clitest.IsolatedStore(t)
	t.Setenv(envAPIOperator, "")
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	withCompleter(t, &fakeCompleter{answer: `{"title": "Add a benchmark page", "prompt": "Add a benchmark page to the site."}`})

	stdout, stderr, err := runTasksAdd(t, "", "add a benchmark page")
	if err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	tasks := savedTasks(t, store)
	if len(tasks) != 1 {
		t.Fatalf("library holds %d tasks, want 1", len(tasks))
	}
	if tasks[0].Title != "Add a benchmark page" {
		t.Errorf("title = %q, want the draft's", tasks[0].Title)
	}
	if want := "Add a benchmark page to the site.\n\nAs typed:\nadd a benchmark page"; tasks[0].Prompt != want {
		t.Errorf("prompt = %q, want %q", tasks[0].Prompt, want)
	}
	if tasks[0].Origin != domain.OriginTerminal {
		t.Errorf("origin = %q, want terminal", tasks[0].Origin)
	}
	if !strings.Contains(stdout, tasks[0].ID) {
		t.Errorf("stdout = %q, want the saved task's id", stdout)
	}
}

func TestTasksAdd_ABareInvocationReadsStdin(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)

	if _, stderr, err := runTasksAdd(t, "rebase the branch onto main\n"); err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	if tasks := savedTasks(t, store); len(tasks) != 1 || tasks[0].Prompt != "rebase the branch onto main" {
		t.Fatalf("tasks = %+v, want one holding stdin's words", tasks)
	}
}

func TestTasksAdd_ADeclinedDraftSavesTheWordsAsTypedAndSaysWhy(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)

	_, stderr, err := runTasksAdd(t, "", "write the release notes")
	if err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	if tasks := savedTasks(t, store); len(tasks) != 1 || tasks[0].Prompt != "write the release notes" {
		t.Fatalf("tasks = %+v, want one holding the words as typed", tasks)
	}
	if !strings.Contains(stderr, "draft declined") {
		t.Errorf("stderr = %q, want it to say the draft did not run", stderr)
	}
}

// A completer that fails the test if anything asks it.
type unaskedCompleter struct{ t *testing.T }

func (c unaskedCompleter) Complete(context.Context, string, string) (string, error) {
	c.t.Error("--raw asked the model")
	return "", errors.New("unasked")
}

func TestTasksAdd_RawSkipsTheDraft(t *testing.T) {
	store := clitest.IsolatedStore(t)
	t.Setenv("CAPPY_OPENROUTER_API_KEY", "key")
	withCompleter(t, unaskedCompleter{t})

	if _, stderr, err := runTasksAdd(t, "", "--raw", "exactly these words"); err != nil {
		t.Fatalf("tasks add --raw: %v; stderr = %s", err, stderr)
	}
	if tasks := savedTasks(t, store); len(tasks) != 1 || tasks[0].Prompt != "exactly these words" {
		t.Fatalf("tasks = %+v, want one holding the words as typed", tasks)
	}
}

func TestTasksAdd_NoWordsIsAnInvalidInvocation(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)

	_, _, err := runTasksAdd(t, "  \n")
	var exit *cli.ExitError
	if !errors.As(err, &exit) || exit.Code() != exitInvalidInvocation {
		t.Fatalf("tasks add = %v, want exit %d", err, exitInvalidInvocation)
	}
	if tasks := savedTasks(t, store); len(tasks) != 0 {
		t.Errorf("tasks = %+v, want none", tasks)
	}
}

// A recording is cappy's to upload to the worker's API; the terminal's
// backlog add takes words only, so --record is an unknown flag here.
func TestTasksAdd_HasNoRecordFlag(t *testing.T) {
	clitest.IsolatedStore(t)
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"backlog", "add", "--record", "note.m4a"}, &stdout, &stderr); code != exitInvalidInvocation {
		t.Fatalf("execute() = %d, want %d; stderr = %s", code, exitInvalidInvocation, stderr.String())
	}
}

// A terminal save is the operator's where CAPPY_API_OPERATOR names one, so a
// local task has an owner too, and --shared releases it to the team.
func TestTasksAdd_IsTheOperatorsUnlessShared(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)
	t.Setenv(envAPIOperator, "operator@example.com")

	if _, stderr, err := runTasksAdd(t, "", "--raw", "owned by the operator"); err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	if _, stderr, err := runTasksAdd(t, "", "--raw", "--shared", "released to the team"); err != nil {
		t.Fatalf("tasks add --shared: %v; stderr = %s", err, stderr)
	}
	owners := map[string]string{}
	for _, task := range savedTasks(t, store) {
		owners[task.Prompt] = task.Owner()
		if task.Origin.Surface() != domain.OriginTerminal {
			t.Errorf("%q came through %q, want the terminal", task.Prompt, task.Origin)
		}
	}
	if owners["owned by the operator"] != "operator@example.com" || owners["released to the team"] != "" || len(owners) != 2 {
		t.Fatalf("owners = %v", owners)
	}
}

// --idle and --review are written on the task, which is how a scoping lane
// hands both on to the tasks it splits one into.
func TestTasksAdd_SavesIdleAndReviewWhereAsked(t *testing.T) {
	store := clitest.IsolatedStore(t)
	withoutOpenRouterKey(t)

	if _, stderr, err := runTasksAdd(t, "", "--raw", "--idle", "--review", "held both ways"); err != nil {
		t.Fatalf("tasks add --idle --review: %v; stderr = %s", err, stderr)
	}
	if _, stderr, err := runTasksAdd(t, "", "--raw", "as before"); err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	for _, task := range savedTasks(t, store) {
		want := task.Prompt == "held both ways"
		if task.Idle != want || task.Review != want {
			t.Errorf("%q saved idle %v, review %v; want %v", task.Prompt, task.Idle, task.Review, want)
		}
	}
}

// projectInto routes the save's projection through issues, as a configured
// Linear key would, so a test can see whether the save opened an issue.
func projectInto(t *testing.T, issues *fakeIssues) {
	t.Helper()
	was := newTaskProjector
	newTaskProjector = func() agentrun.TaskProjector { return linearTasks{issues: issues} }
	t.Cleanup(func() { newTaskProjector = was })
}

// An agent the loop launched saves through `backlog add` as the operator
// would; the launch's mark is what tells its task from theirs, so the
// tracker, which lists what people asked for, gets no issue for it.
func TestTasksAdd_InsideAnAgentLaunchSavesALoopTaskAndOpensNoIssue(t *testing.T) {
	store := clitest.IsolatedStore(t)
	t.Setenv(envAPIOperator, "")
	t.Setenv(domain.LaunchEnv, "1")
	issues := &fakeIssues{issue: linearapp.Issue{Identifier: "ENG-7"}}
	projectInto(t, issues)

	if _, stderr, err := runTasksAdd(t, "", "--raw", "follow up on the flaky test"); err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	tasks := savedTasks(t, store)
	if len(tasks) != 1 || tasks[0].Origin != domain.OriginLoop {
		t.Fatalf("tasks = %+v, want one saved under the loop's origin", tasks)
	}
	if issues.body != "" {
		t.Fatalf("opened an issue for a loop task: %q", issues.body)
	}
}

// Typed at a terminal, with no launch around it, the task is still the
// operator's request and still reaches the tracker.
func TestTasksAdd_AtATerminalSavesATerminalTaskAndOpensAnIssue(t *testing.T) {
	store := clitest.IsolatedStore(t)
	t.Setenv(envAPIOperator, "")
	issues := &fakeIssues{issue: linearapp.Issue{Identifier: "ENG-7"}}
	projectInto(t, issues)

	if _, stderr, err := runTasksAdd(t, "", "--raw", "follow up on the flaky test"); err != nil {
		t.Fatalf("tasks add: %v; stderr = %s", err, stderr)
	}
	tasks := savedTasks(t, store)
	if len(tasks) != 1 || tasks[0].Origin != domain.OriginTerminal {
		t.Fatalf("tasks = %+v, want one saved under the terminal's origin", tasks)
	}
	if issues.body == "" {
		t.Fatal("opened no issue for a terminal task")
	}
}

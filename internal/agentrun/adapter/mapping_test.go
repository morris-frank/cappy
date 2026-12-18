package adapter_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/gen/contract/question"
	gensavedtask "github.com/morris-frank/cappy/internal/gen/contract/savedtask"
)

// The fixtures under testdata/agentrun are records copied from a real data
// root, so the schema is held to what is on disk and not the other way round.
func fixture(t *testing.T, parts ...string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(append([]string{"..", "..", "..", "testdata", "agentrun"}, parts...)...))
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return data
}

// sameJSON says two documents are one value, whatever their key order.
func sameJSON(t *testing.T, want, got []byte) {
	t.Helper()
	var w, g any
	if err := json.Unmarshal(want, &w); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(got, &g); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(w, g) {
		t.Errorf("the record changed on its way through the domain:\nwant %s\ngot  %s", want, got)
	}
}

func TestEverySavedTaskFixtureRoundTripsUnchanged(t *testing.T) {
	for _, name := range []string{
		"cappy-corpus-pub-and-push-record-as.json",      // done, saved before origins were recorded
		"go-for-vs1-vault-the-new-shape-an-obsidi.json", // not done
		"resume-the-task.json",                          // done, by a member
		"implement-attributed-tasks-with-submitte.json", // by an api member, before shared existed
		"implement-attributed-tasks-shared.json",        // the same, with shared added
		"add-the-staging-bucket-from-slack.json",        // shared, by a Slack mention's roster address
	} {
		t.Run(name, func(t *testing.T) {
			data := fixture(t, "tasks", name)
			var file gensavedtask.SavedTask
			if err := json.Unmarshal(data, &file); err != nil {
				t.Fatalf("the schema cannot hold a real record: %v", err)
			}
			back, err := json.Marshal(adapter.ToSavedTask(adapter.FromSavedTask(file)))
			if err != nil {
				t.Fatal(err)
			}
			sameJSON(t, data, back)
		})
	}
}

func TestASavedTaskMapsItsDoneStateAndOrigin(t *testing.T) {
	var file gensavedtask.SavedTask
	if err := json.Unmarshal(fixture(t, "tasks", "resume-the-task.json"), &file); err != nil {
		t.Fatal(err)
	}
	task := adapter.FromSavedTask(file)
	if !task.IsDone() || task.PullRequest != "https://github.com/morris-frank/cappy/pull/811" {
		t.Errorf("done state = %v %q", task.Done, task.PullRequest)
	}
	if task.Origin.Surface() != domain.OriginChatReply || task.Origin.Member() != "10000001" {
		t.Errorf("origin = %q", task.Origin)
	}

	if err := json.Unmarshal(fixture(t, "tasks", "cappy-corpus-pub-and-push-record-as.json"), &file); err != nil {
		t.Fatal(err)
	}
	if origin := adapter.FromSavedTask(file).Origin; origin != domain.OriginUnknown {
		t.Errorf("an absent origin read as %q, not unknown", origin)
	}
}

// A shared task reads and writes its flag, and one saved before the field
// existed reads as its member's and writes no key.
func TestASavedTaskMapsShared(t *testing.T) {
	var file gensavedtask.SavedTask
	if err := json.Unmarshal(fixture(t, "tasks", "implement-attributed-tasks-shared.json"), &file); err != nil {
		t.Fatal(err)
	}
	task := adapter.FromSavedTask(file)
	if !task.Shared || task.Owner() != "" {
		t.Errorf("shared = %v, owner = %q; want a shared task with no owner", task.Shared, task.Owner())
	}
	if back := adapter.ToSavedTask(task); back.Shared == nil || !*back.Shared {
		t.Errorf("shared written as %v", back.Shared)
	}

	if err := json.Unmarshal(fixture(t, "tasks", "implement-attributed-tasks-with-submitte.json"), &file); err != nil {
		t.Fatal(err)
	}
	task = adapter.FromSavedTask(file)
	if task.Shared || task.Owner() != "a@example.com" || adapter.ToSavedTask(task).Shared != nil {
		t.Errorf("an unshared task read as shared %v, owner %q", task.Shared, task.Owner())
	}
}

// A task saved from a Slack mention reads as the slack surface, its member
// the roster's address, shared and so owned by nobody.
func TestASlackTaskMapsItsOriginAndShared(t *testing.T) {
	var file gensavedtask.SavedTask
	if err := json.Unmarshal(fixture(t, "tasks", "add-the-staging-bucket-from-slack.json"), &file); err != nil {
		t.Fatalf("the schema refuses a slack origin: %v", err)
	}
	task := adapter.FromSavedTask(file)
	if task.Origin.Surface() != domain.OriginSlack || task.Origin.Member() != "a@example.com" {
		t.Errorf("origin = %q, want slack by a@example.com", task.Origin)
	}
	if !task.Shared || task.Owner() != "" {
		t.Errorf("shared = %v, owner = %q; want a shared task with no owner", task.Shared, task.Owner())
	}
}

// An idle and a review task read and write their flags, and a task saved
// before the fields existed reads as neither and writes no key.
func TestASavedTaskMapsIdleAndReview(t *testing.T) {
	var file gensavedtask.SavedTask
	if err := json.Unmarshal(fixture(t, "tasks", "scope-chile-vegetable-seed-breeder-idle.json"), &file); err != nil {
		t.Fatal(err)
	}
	task := adapter.FromSavedTask(file)
	if !task.Idle || !task.Review {
		t.Errorf("idle = %v, review = %v; want both", task.Idle, task.Review)
	}
	if back := adapter.ToSavedTask(task); back.Idle == nil || !*back.Idle || back.Review == nil || !*back.Review {
		t.Errorf("idle written as %v, review as %v", back.Idle, back.Review)
	}

	if err := json.Unmarshal(fixture(t, "tasks", "implement-attributed-tasks-with-submitte.json"), &file); err != nil {
		t.Fatal(err)
	}
	task = adapter.FromSavedTask(file)
	back := adapter.ToSavedTask(task)
	if task.Idle || task.Review || back.Idle != nil || back.Review != nil {
		t.Errorf("an older task read as idle %v, review %v", task.Idle, task.Review)
	}
}

// Every origin a surface writes, with and without its member, is one the
// schema reads back: a new origin the pattern does not name would be saved
// and then never listed.
func TestEveryOriginIsOneTheSchemaReads(t *testing.T) {
	for _, origin := range []domain.TaskOrigin{
		domain.OriginTerminal, domain.OriginMicrophone, domain.OriginBoard,
		domain.OriginTelegram, domain.OriginChatReply, domain.OriginAPI, domain.OriginLoop, domain.OriginSlack,
	} {
		for _, o := range []domain.TaskOrigin{origin, origin.By("42")} {
			task, err := domain.NewSavedTask("a title", "a prompt", o, time.Unix(0, 0).UTC())
			if err != nil {
				t.Fatal(err)
			}
			data, err := json.Marshal(adapter.ToSavedTask(task))
			if err != nil {
				t.Fatal(err)
			}
			var file gensavedtask.SavedTask
			if err := json.Unmarshal(data, &file); err != nil {
				t.Errorf("origin %q: %v", o, err)
			}
		}
	}
}

func TestEveryQuestionFixtureRoundTripsUnchanged(t *testing.T) {
	for _, name := range []string{
		"01a0dedd-ccf6-7a6c-80d1-53ed84c3ee38.json", // marked, with its session, dismissed
		"01a0f817-6e2f-7b9e-a6ea-d90bb65177b6.json", // inferred, without one, answered
		"01a10c8e-641d-787d-b9b3-ae1e5ce6901e.json", // marked, with an anonymised member added
		"01a12c21-160b-763a-801f-d4c24e3ce120.json", // an access question, as that record's ask is now marked
	} {
		t.Run(name, func(t *testing.T) {
			data := fixture(t, "questions", name)
			var file question.Question
			if err := json.Unmarshal(data, &file); err != nil {
				t.Fatalf("the schema cannot hold a real record: %v", err)
			}
			back, err := json.Marshal(adapter.ToQuestion(adapter.FromQuestion(file)))
			if err != nil {
				t.Fatal(err)
			}
			sameJSON(t, data, back)
		})
	}
}

func TestAnAnswerAndADismissalRoundTripUnchanged(t *testing.T) {
	data := fixture(t, "questions", "answered", "01a0f817-6e2f-7b9e-a6ea-d90bb65177b6.json")
	var answer question.Answer
	if err := json.Unmarshal(data, &answer); err != nil {
		t.Fatalf("the schema cannot hold a real answer: %v", err)
	}
	back, err := json.Marshal(adapter.ToAnswer(answer.Answer, answer.Answered))
	if err != nil {
		t.Fatal(err)
	}
	sameJSON(t, data, back)

	data = fixture(t, "questions", "dismissed", "01a0dedd-ccf6-7a6c-80d1-53ed84c3ee38.json")
	var dismissal question.Dismissal
	if err := json.Unmarshal(data, &dismissal); err != nil {
		t.Fatalf("the schema cannot hold a real dismissal: %v", err)
	}
	if back, err = json.Marshal(adapter.ToDismissal(dismissal.Dismissed)); err != nil {
		t.Fatal(err)
	}
	sameJSON(t, data, back)
}

func TestAQuestionMapsItsSessionAndAbsences(t *testing.T) {
	var file question.Question
	if err := json.Unmarshal(fixture(t, "questions", "01a0dedd-ccf6-7a6c-80d1-53ed84c3ee38.json"), &file); err != nil {
		t.Fatal(err)
	}
	q := adapter.FromQuestion(file)
	if q.Session.ID != "01a0dedd-8731-790c-9d92-5093fc17d4ad" || q.Kind != domain.QuestionChoice || q.Inferred() {
		t.Errorf("question = %+v", q)
	}

	if err := json.Unmarshal(fixture(t, "questions", "01a0f817-6e2f-7b9e-a6ea-d90bb65177b6.json"), &file); err != nil {
		t.Fatal(err)
	}
	if q := adapter.FromQuestion(file); q.Session.ID != "" || q.Kind != domain.QuestionYesNo || !q.Inferred() || q.Command != "" {
		t.Errorf("question = %+v", q)
	}

	if err := json.Unmarshal(fixture(t, "questions", "01a12c21-160b-763a-801f-d4c24e3ce120.json"), &file); err != nil {
		t.Fatal(err)
	}
	if q := adapter.FromQuestion(file); q.Kind != domain.QuestionAccess || q.Command != "gcloud auth application-default login" {
		t.Errorf("question = %+v, want an access question carrying its command", q)
	}
}

// A question carries the member whose launch asked; one recorded before the
// field existed reads as none, never a guessed one, and writes no key.
func TestAQuestionMapsItsMember(t *testing.T) {
	var file question.Question
	if err := json.Unmarshal(fixture(t, "questions", "01a10c8e-641d-787d-b9b3-ae1e5ce6901e.json"), &file); err != nil {
		t.Fatal(err)
	}
	if q := adapter.FromQuestion(file); q.Member != "42" {
		t.Errorf("Member = %q, want 42", q.Member)
	}
	var old question.Question
	if err := json.Unmarshal(fixture(t, "questions", "01a0dedd-ccf6-7a6c-80d1-53ed84c3ee38.json"), &old); err != nil {
		t.Fatal(err)
	}
	q := adapter.FromQuestion(old)
	if q.Member != "" || adapter.ToQuestion(q).Member != nil {
		t.Errorf("an old question read as member %q", q.Member)
	}
}

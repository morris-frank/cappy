package adapter_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/agentrun/adapter"
	"github.com/morris-frank/cappy/internal/agentrun/app"
	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/savedtask"
)

func TestLibraryRoundTripsAPromptByteForByte(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	prompt := "# Fix the launcher\n\n  keep   this   spacing\n\ttab\nand a trailing newline\n"
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "", prompt, "", time.Unix(1_700_000_000, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	got, found, err := lib.Get(saved.ID)
	if err != nil || !found {
		t.Fatalf("Get(%q) = found %v, err %v", saved.ID, found, err)
	}
	if got.Prompt != prompt {
		t.Fatalf("prompt = %q, want the stored text unchanged", got.Prompt)
	}
}

func TestLibraryDoesNotShareTheQueueDirectory(t *testing.T) {
	dataDir := t.TempDir()
	q := adapter.Queue{Dir: filepath.Join(dataDir, "queue")}
	lib := adapter.Library{Dir: filepath.Join(dataDir, "tasks")}
	if _, _, err := app.SaveTask(context.Background(), lib, nil, "later work", "do this later", "", time.Unix(0, 0)); err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	queued, err := os.ReadDir(q.Dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatalf("read queue: %v", err)
	}
	if len(queued) != 0 {
		t.Fatalf("queue = %v, want empty: a saved task must never look like queued work", queued)
	}
}

func TestLibraryListsNewestFirst(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	for i, title := range []string{"oldest", "middle", "newest"} {
		if _, _, err := app.SaveTask(context.Background(), lib, nil, title, title+" prompt", "", time.Unix(int64(i)*1000, 0)); err != nil {
			t.Fatalf("SaveTask %s: %v", title, err)
		}
	}
	tasks, err := lib.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(tasks) != 3 || tasks[0].Title != "newest" || tasks[2].Title != "oldest" {
		t.Fatalf("List order = %+v, want newest first", tasks)
	}
}

func TestLibraryRefusesAnIdThatIsAPath(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "secret.json"), []byte(`{"id":"secret"}`), 0o600); err != nil {
		t.Fatalf("seed: %v", err)
	}
	lib := adapter.Library{Dir: filepath.Join(dir, "tasks")}
	if _, _, err := lib.Get("../secret"); err == nil {
		t.Fatal("expected a refusal: an id is a slug, never a path to open")
	}
}

func TestDeletingAnAbsentTaskIsNotAnError(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	if err := lib.Delete("never-existed"); err != nil {
		t.Fatalf("Delete: %v, want absent-is-fine", err)
	}
}

func TestSaveTaskDerivesTheSameIdEveryCallerWouldUse(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "Rerun the CI matrix", "rerun it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if saved.ID != savedtask.SlugID("Rerun the CI matrix") {
		t.Fatalf("id = %q, want the shared slug rule", saved.ID)
	}
}

// A task not yet done carries no done key on disk, and a done one reads back
// with the time and the pull request it was marked with.
func TestTheDoneStateRoundTripsAndIsAbsentUntilDone(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "", "ship it", "", time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(lib.Dir, saved.ID+".json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(body), "done") || strings.Contains(string(body), "pullRequest") {
		t.Fatalf("an undone task carries a done state:\n%s", body)
	}

	at := time.Date(2026, 9, 24, 12, 0, 0, 0, time.UTC)
	const pr = "https://github.com/morris-frank/cappy/pull/465"
	if _, _, err := app.MarkTaskDone(context.Background(), lib, nil, saved.ID, pr, at); err != nil {
		t.Fatalf("MarkTaskDone: %v", err)
	}
	got, found, err := lib.Get(saved.ID)
	if err != nil || !found {
		t.Fatalf("Get = found %v, err %v", found, err)
	}
	if !got.Done.Equal(at) || got.PullRequest != pr || got.Prompt != "ship it" {
		t.Fatalf("read back %+v", got)
	}
}

// The origin a caller names survives the disk, and survives a done mark.
func TestTheOriginRoundTripsThroughTheLibrary(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "", "ship it", domain.OriginChatReply, time.Unix(0, 0))
	if err != nil {
		t.Fatalf("SaveTask: %v", err)
	}
	if _, _, err := app.MarkTaskDone(context.Background(), lib, nil, saved.ID, "https://github.com/morris-frank/cappy/pull/1", time.Unix(1, 0)); err != nil {
		t.Fatalf("MarkTaskDone: %v", err)
	}
	got, _, err := lib.Get(saved.ID)
	if err != nil || got.Origin != domain.OriginChatReply {
		t.Fatalf("origin = %q, err %v; want %q", got.Origin, err, domain.OriginChatReply)
	}
}

// A task written before origins were recorded carries no origin key, and
// reads back as unknown rather than as any surface's.
func TestATaskSavedBeforeOriginsReadsAsUnknown(t *testing.T) {
	lib := adapter.Library{Dir: filepath.Join(t.TempDir(), "tasks")}
	if err := os.MkdirAll(lib.Dir, 0o755); err != nil {
		t.Fatal(err)
	}
	old := `{"id": "old", "title": "old", "prompt": "from before", "created": "2026-09-01T00:00:00Z"}`
	if err := os.WriteFile(filepath.Join(lib.Dir, "old.json"), []byte(old), 0o644); err != nil {
		t.Fatal(err)
	}
	got, found, err := lib.Get("old")
	if err != nil || !found || got.Origin != domain.OriginUnknown {
		t.Fatalf("Get = %+v, found %v, err %v; want unknown origin", got, found, err)
	}
	saved, _, err := app.SaveTask(context.Background(), lib, nil, "", "unsaid", domain.OriginUnknown, time.Unix(0, 0))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := os.ReadFile(filepath.Join(lib.Dir, saved.ID+".json"))
	if strings.Contains(string(body), "origin") {
		t.Fatalf("an unknown origin was written as a value:\n%s", body)
	}
}

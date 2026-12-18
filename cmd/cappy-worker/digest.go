package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	agentrun "github.com/morris-frank/cappy/internal/agentrun/app"
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/contenthash"
	"github.com/morris-frank/cappy/internal/platform/provenance"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	"github.com/morris-frank/cappy/internal/workspace/adapter/tui"
)

// The task digest is composed on the watch's own tick and only read by the
// board: a board read is a desk's every few seconds, and a model call per
// read would spend for nothing a pass had not already said. Its tick is
// longer than the schedules' because the selection walks the whole run log,
// and the hash gate keeps a tick with nothing new free of the model.
const digestTick = 5 * time.Minute

func serveDigest(ctx context.Context) {
	dirs, err := agentRunDirs()
	if err != nil {
		slog.InfoContext(ctx, "serve: no task digest without a data root; the daemon is still up", "err", err)
		return
	}
	ticker := time.NewTicker(digestTick)
	defer ticker.Stop()
	for {
		composeDigest(ctx, dirs, digestModel{}, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// composeDigest is one tick: the digest selected and, where it changed,
// composed and kept. Nothing it fails at reaches chat; a decline keeps the
// last record and is one log line.
func composeDigest(ctx context.Context, dirs agentRunPaths, model agentrun.DigestModel, now time.Time) {
	digest, err := selectDigest(ctx, dirs, now)
	if err != nil {
		slog.WarnContext(ctx, "serve: the task digest could not be selected; the last one is kept", "err", err)
		return
	}
	composed, declined, err := agentrun.ComposeDigest(ctx, taskDigestFile(dirs.dataDir), model, digest, now)
	switch {
	case err != nil:
		slog.ErrorContext(ctx, "serve: the task digest could not be kept", "err", err)
	case declined != "":
		slog.WarnContext(ctx, "serve: the task digest was not composed; the last one is kept", "reason", declined)
	case composed:
		slog.InfoContext(ctx, "serve: the task digest was composed", "finished", len(digest.Finished), "open", len(digest.Open))
	}
}

// selectDigest reads SelectDigest's three inputs: the library, the queue's
// verdicts as the tasks tab reads them, and the run log's finished launches,
// joined to a saved task by its prompt's hash as boardTaskRuns joins them.
func selectDigest(ctx context.Context, dirs agentRunPaths, now time.Time) (agentrun.Digest, error) {
	tasks, err := taskLibrary(dirs.dataDir).List()
	if err != nil {
		return agentrun.Digest{}, fmt.Errorf("read the task library: %w", err)
	}
	queue, err := launchQueue(dirs)
	if err != nil {
		return agentrun.Digest{}, err
	}
	claims, err := boardTaskStates{queue: queue}.claims(ctx)
	if err != nil {
		return agentrun.Digest{}, fmt.Errorf("read the queue: %w", err)
	}
	verdicts := make(map[string]agentrun.TaskVerdict, len(tasks))
	for _, task := range tasks {
		switch claims[task.ID] {
		case tui.TaskRunning:
			verdicts[task.ID] = agentrun.VerdictRunning
		case tui.TaskDone:
			verdicts[task.ID] = agentrun.VerdictDone
		default:
			verdicts[task.ID] = agentrun.VerdictSaved
		}
	}

	objects, err := dataStore()
	if err != nil {
		return agentrun.Digest{}, err
	}
	logged, err := runstore.New(objects).ListRuns(ctx)
	if err != nil {
		return agentrun.Digest{}, fmt.Errorf("read the run log: %w", err)
	}
	var runs []agentrun.FinishedRun
	for _, run := range logged {
		if run.Tool != agentrun.ToolAgentLaunch {
			continue
		}
		finished := agentrun.FinishedRun{FinishedAt: run.FinishedAt}
		for _, task := range tasks {
			if run.HasInputHash(contenthash.String(task.Prompt)) {
				finished.TaskID = task.ID
				break
			}
		}
		runs = append(runs, finished)
	}
	return agentrun.SelectDigest(tasks, verdicts, runs, now), nil
}

// digestModel is llm's TaskRecapper and TaskSummariser over the OpenRouter
// key, resolved per pass as boardTaskDrafter resolves it: no key is a decline.
type digestModel struct{}

func (digestModel) Recap(ctx context.Context, finished []agentrun.FinishedTask) (string, string, provenance.Block) {
	tasks := make([]llmapp.DigestTask, 0, len(finished))
	for _, f := range finished {
		tasks = append(tasks, llmapp.DigestTask{Title: f.Task.Title, Prompt: f.Task.Prompt, PullRequest: f.Task.PullRequest})
	}
	recapper := llmapp.NewTaskRecapper(digestCompleter())
	text, declined := recapper.Recap(ctx, tasks)
	return text, declined, recapper.Provenance()
}

func (digestModel) Summarise(ctx context.Context, open []agentrundomain.SavedTask) (string, string, provenance.Block) {
	tasks := make([]llmapp.DigestTask, 0, len(open))
	for _, task := range open {
		tasks = append(tasks, llmapp.DigestTask{Title: task.Title, Prompt: task.Prompt})
	}
	summariser := llmapp.NewTaskSummariser(digestCompleter())
	text, declined := summariser.Summarise(ctx, tasks)
	return text, declined, summariser.Provenance()
}

func digestCompleter() llmapp.Completer {
	apiKey, err := secrets.Resolve(openrouterCredentialNames...)
	if err != nil {
		return declining{err}
	}
	return newCompleter(apiKey)
}

// digestFile is the one record, beside the task library under the data root,
// replaced whole by each pass that composed one.
type digestFile string

func taskDigestFile(dataDir string) digestFile {
	return digestFile(filepath.Join(dataDir, "task-digest.json"))
}

func (f digestFile) Read() (agentrun.DigestRecord, bool, error) {
	body, err := os.ReadFile(string(f))
	if errors.Is(err, fs.ErrNotExist) {
		return agentrun.DigestRecord{}, false, nil
	}
	if err != nil {
		return agentrun.DigestRecord{}, false, err
	}
	var record agentrun.DigestRecord
	if err := json.Unmarshal(body, &record); err != nil {
		return agentrun.DigestRecord{}, false, fmt.Errorf("read %s: %w", f, err)
	}
	return record, true, nil
}

func (f digestFile) Write(record agentrun.DigestRecord) error {
	body, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	return atomicfile.Replace(string(f), append(body, '\n'), 0o600)
}

// boardDigest is the board's reading of the kept record: unreadable is its
// error, and none composed yet the zero record, whose ComposedAt says so, so
// the desk tells "no summary yet" from a record it could not read.
func boardDigest(dataDir string) (agentrun.DigestRecord, error) {
	record, _, err := taskDigestFile(dataDir).Read()
	return record, err
}

var _ agentrun.DigestStore = digestFile("")

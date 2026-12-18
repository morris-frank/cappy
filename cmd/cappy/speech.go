package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// The speech verbs: each uploads or posts to the worker's row of the same
// name and renders what comes back. The speech and model keys are the
// worker's; cappy holds neither, so none of these can spend one.

// openAudio hands a file or a url to the desktop's opener, for a press that
// opens a link, a page or a sign-in; despite its name it never plays audio,
// since nothing cappy writes is played. It is the operation, so it is run
// rather than reimplemented.
var openAudio = func(ctx context.Context, path string) error {
	name := "xdg-open"
	if goruntime.GOOS == "darwin" {
		name = "open"
	}
	return exec.CommandContext(ctx, name, path).Run() //nolint:gosec // the desktop's own opener, on a path or url cappy chose
}

// uploadFrom is a recording verb's one path: the dev's file.
func uploadFrom(cmd *cobra.Command, args []string, name string) (answer, error) {
	if len(args) != 1 {
		return answer{}, cli.InvalidInvocation(cmd, "name a recording file")
	}
	w, err := newWorker(os.Getenv)
	if err != nil {
		return answer{}, err
	}
	return w.upload(cmd.Context(), name, args[0])
}

// printWords prints a dictation's words, and its note on stderr.
func printWords(cmd *cobra.Command, a answer) error {
	d, err := a.dictated()
	if err != nil {
		return err
	}
	if d.Note != "" {
		cli.Writef(theme.NewWriter(cmd.ErrOrStderr()), "%s\n", theme.CLI(cmd.Context(), "cappy", cmd.ErrOrStderr()).Note("cappy", d.Note))
	}
	cli.Writef(cmd.OutOrStdout(), "%s\n", strings.TrimSuffix(d.Text, "\n"))
	return nil
}

func newTranscribeCmd() *cobra.Command { return wordsUpload("recording-transcribe") }

func newDictateCmd() *cobra.Command { return wordsUpload("recording-clean") }

// wordsUpload is a recording verb whose result is the words the worker heard.
func wordsUpload(name string) *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", name)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := uploadFrom(cmd, args, name)
		if err != nil {
			return err
		}
		return printWords(cmd, a)
	}
	return cmd
}

// envVaultDir is the dev's Obsidian vault.
const envVaultDir = "CAPPY_VAULT_DIR"

// newSaveCmd writes a task down on the worker: typed words or stdin.
// The task is the dev's own unless --shared releases it to the team, and
// starts whenever the loop picks it unless --idle holds it for low demand.
// --raw saves the words as typed, without the worker's draft, and --review
// leaves its pull requests open for a person to merge, as cappy-worker's do.
func newSaveCmd() *cobra.Command {
	var shared, idle, raw, review bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "backlog-add")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		words, err := textOf(cmd, args)
		if err != nil {
			return err
		}
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		var a answer
		if shared || idle || raw || review {
			a, err = w.writeJSON(cmd.Context(), "backlog-add", map[string]any{"task": words, "shared": shared, "idle": idle, "raw": raw, "review": review})
		} else {
			a, err = w.write(cmd.Context(), "backlog-add", words)
		}
		if err != nil {
			return err
		}
		cli.Writef(cmd.OutOrStdout(), "%s\n", a.Summary)
		return nil
	}
	cmd.Flags().BoolVar(&shared, "shared", false, "release the task to the team rather than save it as yours")
	cmd.Flags().BoolVar(&idle, "idle", false, "start the task only while the work loop's demand is low")
	cmd.Flags().BoolVar(&raw, "raw", false, "save the words as typed, without the worker's draft")
	cmd.Flags().BoolVar(&review, "review", false, "leave the task's pull requests open for a person to merge")
	return cmd
}

// newBacklogListCmd lists the worker's open saved tasks, one per line.
func newBacklogListCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "backlog-list")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		a, err := w.read(cmd.Context(), "backlog-list")
		if err != nil {
			return err
		}
		var data struct {
			Tasks []struct{ ID, Title string } `json:"tasks"`
		}
		if err := json.Unmarshal(a.Data, &data); err != nil {
			return fmt.Errorf("backlog list: the worker's answer is not a task list: %w", err)
		}
		out := cmd.OutOrStdout()
		cli.Writef(out, "%s\n", a.Summary)
		for _, t := range data.Tasks {
			cli.Writef(out, "%s\t%s\n", t.ID, t.Title)
		}
		return nil
	}
	return cmd
}

// textOf is a text verb's words: the argument, or stdin.
func textOf(cmd *cobra.Command, args []string) (string, error) {
	if len(args) == 1 {
		return args[0], nil
	}
	raw, err := io.ReadAll(cmd.InOrStdin())
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(string(raw)) == "" {
		return "", cli.InvalidInvocation(cmd, "nothing on stdin")
	}
	return string(raw), nil
}

func newDispatchCmd() *cobra.Command { return summaryUpload("recording-start") }

func newRouteCmd() *cobra.Command { return summaryUpload("recording-decide") }

// summaryUpload is a recording verb whose result is what the worker did.
func summaryUpload(name string) *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", name)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := uploadFrom(cmd, args, name)
		if err != nil {
			return err
		}
		cli.Writef(cmd.OutOrStdout(), "%s\n", a.Summary)
		return nil
	}
	return cmd
}

func newSpeakCmd() *cobra.Command { return spokenCmd("speech-say") }

func newExplainCmd() *cobra.Command { return spokenCmd("speech-narrate") }

func newDialogueCmd() *cobra.Command { return spokenCmd("speech-dialogue") }

func newRevoiceCmd() *cobra.Command { return spokenCmd("speech-revoice") }

// newSpeechModelCmd switches the worker's speech model; the worker says
// which it was, or which it knows.
func newSpeechModelCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "speech-model-set")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		a, err := w.write(cmd.Context(), "speech-model-set", args[0])
		if err != nil {
			return err
		}
		cli.Writef(cmd.OutOrStdout(), "%s\n", a.Summary)
		return nil
	}
	return cmd
}

// spokenCmd posts a file's text, or stdin, and writes the audio the worker
// returns to a file, never playing it: a caller, person or skill, finds the
// file at the path printed last on stdout. --out names the file; otherwise it
// lands beside the input, named for it, or for stdin in the working directory
// under spokenName. narrate's script is printed before the path.
func spokenCmd(name string) *cobra.Command {
	var out string
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", name)
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		var (
			raw []byte
			err error
		)
		if len(args) == 1 {
			if raw, err = os.ReadFile(args[0]); err != nil {
				return cli.NewExitError(cli.ExitInvalidInvocation, err)
			}
		} else if raw, err = io.ReadAll(cmd.InOrStdin()); err != nil {
			return err
		}
		if strings.TrimSpace(string(raw)) == "" {
			return cli.InvalidInvocation(cmd, "nothing to %s", name)
		}
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		s, err := askSpoken(cmd.Context(), w, name, string(raw))
		if err != nil {
			return err
		}
		path := out
		switch {
		case path != "":
		case len(args) == 1:
			path = strings.TrimSuffix(args[0], filepath.Ext(args[0])) + "." + s.Format
		default:
			path = spokenName(string(raw), s.Format, time.Now())
		}
		if err := atomicfile.Replace(path, s.Audio, 0o600); err != nil {
			return err
		}
		if s.Script != "" {
			cli.Writef(cmd.OutOrStdout(), "%s\n", s.Script)
		}
		cli.Writef(cmd.OutOrStdout(), "%s\n", path)
		return nil
	}
	cmd.Flags().StringVarP(&out, "out", "o", "", "write the audio to this path")
	return cmd
}

// spokenName names stdin's audio so a listing says what it holds: the time,
// the text's first words, and a short random tail so two runs a minute apart
// on the same words never overwrite each other.
func spokenName(text, format string, now time.Time) string {
	var words []string
	for _, f := range strings.Fields(strings.ToLower(text)) {
		w := strings.Map(func(r rune) rune {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				return r
			}
			return -1
		}, f)
		if w != "" {
			words = append(words, w)
		}
		if len(words) == 6 {
			break
		}
	}
	tail := make([]byte, 2)
	_, _ = rand.Read(tail)
	parts := []string{now.Format("2006-01-02-1504")}
	if slug := strings.Join(words, "-"); slug != "" {
		parts = append(parts, slug)
	}
	parts = append(parts, fmt.Sprintf("cappy-%x", tail))
	return strings.Join(parts, "-") + "." + format
}

// spoken is the audio a speech row's answer carries.
type spoken struct {
	Audio  []byte `json:"audio"`
	Format string `json:"format"`
	Script string `json:"script"`
}

func askSpoken(ctx context.Context, w *worker, name, text string) (spoken, error) {
	a, err := w.write(ctx, name, text)
	if err != nil {
		return spoken{}, err
	}
	var s spoken
	if err := json.Unmarshal(a.Data, &s); err != nil || len(s.Audio) == 0 {
		return spoken{}, fmt.Errorf("cappy: the worker's %s answer carried no audio", name)
	}
	return s, nil
}

package main

import (
	"bytes"
	"errors"
	"net"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

// noWorker names a worker on a port nothing listens on, so a test reaches
// the unreachable path rather than a developer's own `cappy-worker watch`.
func noWorker(t *testing.T) string {
	t.Helper()
	l, err := (&net.ListenConfig{}).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	url := "http://" + l.Addr().String()
	_ = l.Close()
	t.Setenv(envWorkerURL, url)
	t.Setenv(envWorkerToken, "")
	t.Setenv("CAPPY_DATA_DIR", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	return url
}

func TestExecute_UnknownCommandIsAnInvalidInvocation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"no-such-verb"}, &stdout, &stderr); code != cli.ExitInvalidInvocation {
		t.Fatalf("execute = %d, want %d; stderr = %s", code, cli.ExitInvalidInvocation, stderr.String())
	}
}

// The help lists the desk's topics and none of the worker's verbs: cappy
// holds no credential, so nothing that spends one is typeable here. Its own upgrade
// is the desk's, vouched for by a release signature rather than a worker, and
// its install is the desk's own launchd agent, not cappy-worker's loop schedule.
func TestExecute_HelpListsTheDeskAndNoneOfTheWorker(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"--help"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("execute(--help) = %d; stderr = %s", code, stderr.String())
	}
	for _, want := range []string{"Speech:", "Recordings:", "Backlog:", "Capture:", "Desk:", "launch", "watch", "upgrade", "recording"} {
		if !strings.Contains(stdout.String(), want) {
			t.Errorf("stdout = %q, want %q", stdout.String(), want)
		}
	}
	for _, name := range []string{"quota", "run-as", "tasks"} {
		if strings.Contains(stdout.String(), "\n  "+name+" ") {
			t.Errorf("stdout lists %s, which is the worker's", name)
		}
	}
}

// A worker that is not answering is said in words, as a dependency, and
// nothing is answered from disk.
func TestAnUnreachableWorkerIsSaidInWordsAsExit4(t *testing.T) {
	url := noWorker(t)
	var stdout, stderr bytes.Buffer
	code := execute([]string{"launch"}, &stdout, &stderr)
	if code != cli.ExitDependencyUnavailable {
		t.Fatalf("launch = %d, want %d; stderr = %s", code, cli.ExitDependencyUnavailable, stderr.String())
	}
	if !strings.Contains(stderr.String(), url) || !strings.Contains(stderr.String(), "cappy-worker watch") {
		t.Errorf("stderr = %q, want the worker named and how to start one", stderr.String())
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing drawn without a worker", stdout.String())
	}
}

func TestEveryCommandRejectsSurplusArgumentsAsExit2(t *testing.T) {
	var walk func(*cobra.Command)
	walk = func(cmd *cobra.Command) {
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
		if !cmd.Runnable() {
			return
		}
		t.Run(cmd.CommandPath(), func(t *testing.T) {
			if cmd.Args == nil {
				t.Fatal("Args is nil, so the command accepts any number of arguments in silence")
			}
			err := cmd.Args(cmd, []string{"a", "b", "c", "d"})
			var exitErr *cli.ExitError
			if !errors.As(err, &exitErr) || exitErr.Code() != cli.ExitInvalidInvocation || exitErr.Usage() == nil {
				t.Fatalf("four arguments = %v, want exit 2 with usage", err)
			}
		})
	}
	walk(newRootCmd())
}

// TestNoLegacyPathRemains holds the area-first rename's grace as spent: no
// old path resolves, hidden or not. fetch is document-read's now, not the old render.
func TestNoLegacyPathRemains(t *testing.T) {
	root := newRootCmd()
	if was, _, err := root.Find([]string{"capture", "library"}); err == nil && was.CommandPath() == "cappy capture library" {
		t.Error("cappy capture library still resolves; `capture render` replaced it")
	}
	var stdout, stderr bytes.Buffer
	execute([]string{"--help"}, &stdout, &stderr)
	for _, old := range []string{"speak", "save", "open", "publish"} {
		if strings.Contains(stdout.String(), "\n  "+old+" ") {
			t.Errorf("--help lists %s; a legacy path is gone", old)
		}
	}
}

func TestEveryVerbIsListedUnderATopic(t *testing.T) {
	root := newRootCmd()
	declared := map[string]bool{}
	for _, group := range root.Groups() {
		declared[group.ID] = true
	}
	if len(declared) == 0 {
		t.Fatal("the root declares no topics")
	}
	for _, cmd := range root.Commands() {
		if !declared[cmd.GroupID] {
			t.Errorf("%s is in topic %q, which the root does not declare", cmd.Name(), cmd.GroupID)
		}
	}
}

// cappy is the released asset, so it says which release it is.
func TestVersionFlagReportsTheStampedVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := execute([]string{"--version"}, &stdout, &stderr); code != cli.ExitOK {
		t.Fatalf("--version = %d; stderr = %s", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "cappy version dev") {
		t.Errorf("stdout = %q", stdout.String())
	}
}

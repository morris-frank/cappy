package osascript_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/surface/notification/adapter/osascript"
	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

// fakeOsascript writes its argv, one per line, where the test can read it.
func fakeOsascript(t *testing.T) (path, argv string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake is a shell script")
	}
	dir := t.TempDir()
	argv = filepath.Join(dir, "argv")
	path = filepath.Join(dir, "osascript")
	body := "#!/bin/sh\nfor a in \"$@\"; do printf '%s\\n' \"$a\"; done > " + argv + "\n"
	if err := os.WriteFile(path, []byte(body), 0o700); err != nil {
		t.Fatal(err)
	}
	return path, argv
}

// An agent's words are data: they reach osascript as arguments after "--",
// and the script it runs is the same three statements whatever they say.
func TestTheWordsAreArgumentsAndNeverTheScript(t *testing.T) {
	path, argv := fakeOsascript(t)
	hostile := `-x" & (do shell script "touch /tmp/pwned") & "`
	card := app.Card{Title: "🎉 done", Subtitle: "morris-frank/cappy", Body: hostile}
	if err := (&osascript.Poster{Path: path}).Post(context.Background(), card); err != nil {
		t.Fatalf("Post: %v", err)
	}
	raw, err := os.ReadFile(argv)
	if err != nil {
		t.Fatal(err)
	}
	got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
	want := []string{
		"-e", "on run argv",
		"-e", "display notification (item 1 of argv) with title (item 2 of argv) subtitle (item 3 of argv)",
		"-e", "end run",
		"--", hostile, "🎉 done", "morris-frank/cappy",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("argv =\n%q\nwant\n%q", got, want)
	}
}

func TestAFailedPostSaysWhatOsascriptSaid(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "osascript")
	if err := os.WriteFile(path, []byte("#!/bin/sh\necho 'no such thing' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	err := (&osascript.Poster{Path: path}).Post(context.Background(), app.Card{})
	if err == nil || !strings.Contains(err.Error(), "no such thing") {
		t.Errorf("err = %v, want osascript's own words", err)
	}
}

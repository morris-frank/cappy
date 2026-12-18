package main

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
)

func TestABundleWithNoTerminalSetsUpOrStartsTheDesk(t *testing.T) {
	dir := t.TempDir()
	bundled := filepath.Join(dir, "Cappy.app", "Contents", "MacOS", "cappy")
	absent := filepath.Join(dir, "absent.plist")
	installed := filepath.Join(dir, "installed.plist")
	if err := os.WriteFile(installed, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name     string
		exe      string
		terminal bool
		plist    string
		want     bareOpen
	}{
		{"opened from Finder before setup runs setup", bundled, false, absent, openSetup},
		{"opened from Finder after a quit starts the desk", bundled, false, installed, openDesk},
		{"a terminal runs launch", bundled, true, installed, openLaunch},
		{"a bare executable runs launch", filepath.Join(dir, "cappy"), false, installed, openLaunch},
	} {
		if got := opens(c.exe, c.terminal, c.plist); got != c.want {
			t.Errorf("%s: opens = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestFirstOpenPostsEveryStepAndStopsAtARefusal(t *testing.T) {
	var cards []notificationapp.Card
	post := func(_ context.Context, c notificationapp.Card) error {
		cards = append(cards, c)
		return nil
	}
	var ran []string
	step := func(name, says string, err error) firstOpenStep {
		return firstOpenStep{name, func(_ context.Context, out io.Writer) error {
			ran = append(ran, name)
			_, _ = io.WriteString(out, says)
			return err
		}}
	}
	refused := errors.New("Entra refused the sign-in")
	err := firstOpen(context.Background(), []firstOpenStep{
		step("move", "Cappy.app: already in place\n", nil),
		step("sign in", "", refused),
		step("set up", "never said\n", nil),
	}, post)

	if !errors.Is(err, refused) {
		t.Fatalf("err = %v, want the refusal", err)
	}
	if want := []string{"move", "sign in"}; !slices.Equal(ran, want) {
		t.Errorf("ran %v, want %v: a refusal stops what follows", ran, want)
	}
	want := []notificationapp.Card{
		{Title: "Cappy setup", Subtitle: "move", Body: "Cappy.app: already in place"},
		{Title: "Cappy setup stopped", Subtitle: "sign in", Body: refused.Error()},
	}
	if !slices.Equal(cards, want) {
		t.Errorf("cards = %+v, want %+v", cards, want)
	}
}

// The Terminal window runs setup bare: cappy-worker is no component, so naming it
// would be the exit 2 every first open met.
func TestFirstOpensScriptRunsSetupBare(t *testing.T) {
	script := setupScript("/Users/someone/Applications/Cappy.app/Contents/MacOS/cappy")
	if !strings.Contains(script, "'/Users/someone/Applications/Cappy.app/Contents/MacOS/cappy' setup\n") || strings.Contains(script, "--without") {
		t.Errorf("script = %q, want a bare setup", script)
	}
}

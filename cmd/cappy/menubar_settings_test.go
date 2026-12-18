package main

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/config"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

func TestTheTilesSayFetchAndSetupAndOpenWhereEachIsChanged(t *testing.T) {
	var opened []string
	pane := &fakePane{}
	s := deskSettings{
		opens: deskOpens{
			browse: func(_ context.Context, path string) error { opened = append(opened, path); return nil },
			pane:   pane,
			binary: "/Applications/Cappy.app/Contents/MacOS/cappy",
		},
		fetch: func() (config.Fetch, error) { return config.Fetch{Sources: []string{"slack"}}, nil },
		present: func(c string) string {
			if c == "claude-code" {
				return ""
			}
			return "/somewhere/" + c
		},
		config: "/data/config.toml",
		vault:  "/vault",
	}
	tips := map[string]menubar.TileView{}
	var bar menubar.Bar
	walk := func(b menubar.Bar) {
		bar = b
		for _, tile := range b.Page.Settings.Sources {
			tips[tile.Tip] = tile
		}
		for _, c := range b.Page.Settings.Components {
			tips[c.Tip] = c.TileView
		}
	}
	press := func(tip string) { bar.Actions.Run(context.Background(), tips[tip].Action, "") }
	walk(menubar.For(s.with(func() menubar.Desk { return menubar.Desk{} })()))
	for _, want := range []string{"slack on", "hubspot off: edit config.toml", "claude-code absent: run setup", "Vault off"} {
		if _, ok := tips[want]; !ok {
			t.Errorf("tiles %v lack %q", slices.Collect(maps.Keys(tips)), want)
		}
	}
	for tip, tile := range tips {
		if strings.Contains(tip, "cappy-worker") {
			t.Errorf("a tile says %q, though no desk runs cappy-worker", tip)
		}
		if tile.Icon == "" {
			t.Errorf("tile %q draws a letter, not an icon", tip)
		}
	}
	press("hubspot off: edit config.toml")
	press("claude-code absent: run setup")
	press("Vault off")
	if want := []string{"/data/config.toml", "/vault"}; !slices.Equal(opened, want) {
		t.Errorf("opened %v, want %v", opened, want)
	}
	s.present = func(c string) string { return "/somewhere/" + c }
	walk(menubar.For(s.with(func() menubar.Desk { return menubar.Desk{} })()))
	press("Claude Code present")
	if want := []string{"'/Applications/Cappy.app/Contents/MacOS/cappy' setup", "'/somewhere/claude-code'"}; !slices.Equal(pane.lines, want) {
		t.Errorf("pane typed %q, want %q", pane.lines, want)
	}
}

// An unset [fetch] sources draws Slack and sessions off, as accountScope
// leaves them unfetched, and every other source on.
func TestTheTilesShowSlackAndSessionsOffWhenSourcesAreUnset(t *testing.T) {
	s := deskSettings{
		fetch:   func() (config.Fetch, error) { return config.Fetch{}, nil },
		present: func(string) string { return "" },
	}
	on := map[string]bool{}
	for _, tile := range s.with(func() menubar.Desk { return menubar.Desk{} })().Settings.Sources {
		on[tile.Name] = tile.On
	}
	if on["slack"] || on["sessions"] || !on["hubspot"] {
		t.Errorf("tiles on %v, want slack and sessions off, hubspot on", on)
	}
}

// The agent tile's version is the one its launcher links to: the native
// installer keeps each release in a directory named for it under versions/.
// A claude found anywhere else has no version read, never a guessed one.
func TestTheAgentsVersionIsWhereItsLauncherLinks(t *testing.T) {
	root := t.TempDir()
	release := filepath.Join(root, "share", "claude", "versions", "2.1.337")
	link := filepath.Join(root, "bin", "claude")
	for _, dir := range []string{filepath.Dir(release), filepath.Dir(link)} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(release, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(release, link); err != nil {
		t.Fatal(err)
	}
	if got := claudeVersion(link); got != "2.1.337" {
		t.Errorf("version = %q, want the release the launcher links to", got)
	}
	plain := filepath.Join(root, "bin", "other")
	if err := os.WriteFile(plain, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := claudeVersion(plain); got != "" {
		t.Errorf("an unlinked claude's version = %q, want none read", got)
	}
}

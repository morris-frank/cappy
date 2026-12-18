package main

import (
	"strings"
	"testing"
)

// The plist is what launchd runs on every login, so a path it misquotes is a
// desk that installs and never starts: the binary is this one's resolved
// path, escaped, running `watch`, kept alive and interactive.
func TestTheLaunchAgentRunsThisBinarysWatch(t *testing.T) {
	body, err := launchAgent{
		Binary: "/Users/x&b/bin/cappy",
		LogDir: "/Users/x&b/Library/Logs/mario",
		Path:   "/opt/homebrew/bin:/usr/bin",
		Home:   "/Users/x&b",
	}.render()
	if err != nil {
		t.Fatal(err)
	}
	plist := string(body)
	for _, want := range []string{
		"<string>" + deskLabel + "</string>",
		"<array>\n    <string>/Users/x&amp;b/bin/cappy</string>\n    <string>watch</string>\n  </array>",
		"<key>RunAtLoad</key>\n  <true/>",
		"<key>KeepAlive</key>\n  <true/>",
		"<key>ProcessType</key>\n  <string>Interactive</string>",
		"<string>/Users/x&amp;b/Library/Logs/mario/cappy.log</string>",
		"<string>/Users/x&amp;b/Library/Logs/mario/cappy.error.log</string>",
		"<string>/opt/homebrew/bin:/usr/bin</string>",
	} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
	if strings.Contains(plist, "a&b") {
		t.Errorf("an unescaped ampersand is a plist launchd will not parse:\n%s", plist)
	}
}

// A plist running a bundle's executable says whose it is, so Login Items
// shows Cappy rather than a bare label; one running a bare binary says nothing.
func TestTheLaunchAgentPointsIntoTheBundle(t *testing.T) {
	exe := "/Applications/Cappy.app/Contents/MacOS/cappy"
	body, err := launchAgent{Binary: exe, LogDir: "/l", Path: "/p", Home: "/h"}.render()
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"<array>\n    <string>" + exe + "</string>\n    <string>watch</string>\n  </array>",
		"<key>AssociatedBundleIdentifiers</key>\n  <array>\n    <string>" + bundleID + "</string>\n  </array>",
	} {
		if !strings.Contains(string(body), want) {
			t.Errorf("plist lacks %q:\n%s", want, body)
		}
	}
	bare, err := launchAgent{Binary: "/Users/x/bin/cappy", LogDir: "/l", Path: "/p", Home: "/h"}.render()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(bare), "AssociatedBundleIdentifiers") {
		t.Errorf("a bare binary's plist claims a bundle:\n%s", bare)
	}
}

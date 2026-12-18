package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeLaunchctl records every call and answers `print` as launchd does for a
// label it no longer holds.
type fakeLaunchctl struct{ calls []string }

func (f *fakeLaunchctl) run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, strings.Join(args, " "))
	if args[0] == "print" {
		return errors.New("could not find service")
	}
	return nil
}

func testDeskService(t *testing.T, live string) (deskService, *fakeLaunchctl) {
	t.Helper()
	home := t.TempDir()
	fake := &fakeLaunchctl{}
	return newDeskService(home, live, "/usr/bin", "gui/501", fake.run), fake
}

func TestInstallThenRemoveLeavesNothingBehind(t *testing.T) {
	s, fake := testDeskService(t, "/Users/someone/bin/cappy")
	var out bytes.Buffer

	if err := s.install(context.Background(), &out); err != nil {
		t.Fatalf("install: %v", err)
	}
	plist := filepath.Join(s.home, "Library", "LaunchAgents", deskLabel+".plist")
	body, err := os.ReadFile(plist)
	if err != nil {
		t.Fatalf("install wrote no plist: %v", err)
	}
	if !strings.Contains(string(body), "<string>/Users/someone/bin/cappy</string>") {
		t.Errorf("the plist does not run the installing binary:\n%s", body)
	}
	if !strings.Contains(strings.Join(fake.calls, "\n"), "bootstrap gui/501 "+plist) {
		t.Errorf("launchctl calls %q; want the plist bootstrapped into gui/501", fake.calls)
	}

	fake.calls = nil
	if err := s.remove(context.Background(), &out); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if fake.calls[0] != "bootout gui/501/"+deskLabel {
		t.Errorf("launchctl calls %q; want the label booted out first", fake.calls)
	}
	agents, err := os.ReadDir(filepath.Dir(plist))
	if err != nil {
		t.Fatal(err)
	}
	if len(agents) != 0 {
		t.Errorf("remove left %v in LaunchAgents", agents)
	}
}

// Quit under launchd boots the agent out, or KeepAlive starts it again, and
// leaves its plist for the next login; outside launchd it only stops.
func TestQuitBootsTheAgentOutOnlyUnderLaunchd(t *testing.T) {
	for service, want := range map[string]string{deskLabel: "bootout gui/501/" + deskLabel, "": ""} {
		fake, stopped := &fakeLaunchctl{}, false
		getenv := func(k string) string {
			if k == "XPC_SERVICE_NAME" {
				return service
			}
			return ""
		}
		deskQuit(getenv, "gui/501", fake.run, func() { stopped = true })(context.Background())
		if got := strings.Join(fake.calls, "\n"); got != want {
			t.Errorf("under %q: launchctl calls %q, want %q", service, got, want)
		}
		if !stopped {
			t.Errorf("under %q: the desk did not stop", service)
		}
	}
}

// Removing what was never installed is what the dev asked for already: the
// desk is not run by launchd.
func TestRemovingWhatWasNeverInstalledSucceeds(t *testing.T) {
	s, _ := testDeskService(t, "/Users/someone/bin/cappy")
	if err := s.remove(context.Background(), &bytes.Buffer{}); err != nil {
		t.Fatalf("remove: %v", err)
	}
}

// `cappy upgrade` installs over the path the service runs, and the handover
// keeps the pid launchd supervises, so the service runs the new bytes without
// being reinstalled.
func TestUpgradeHandsTheServiceTheNewBinaryAtTheSamePath(t *testing.T) {
	u, _, _ := testUpgrade(t, servedRelease(t, nil))
	s, _ := testDeskService(t, u.svc.Live)
	if err := s.install(context.Background(), &bytes.Buffer{}); err != nil {
		t.Fatal(err)
	}

	if err := u.run(context.Background(), &bytes.Buffer{}); err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	body, err := os.ReadFile(filepath.Join(s.home, "Library", "LaunchAgents", deskLabel+".plist"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(body), "<string>"+u.svc.Live+"</string>") {
		t.Fatalf("the service does not run %s, where upgrade installed:\n%s", u.svc.Live, body)
	}
	want, _ := os.ReadFile(filepath.Join("testdata", "release", "asset"))
	if got, _ := os.ReadFile(u.svc.Live); !bytes.Equal(got, want) {
		t.Errorf("the service's binary = %q, want the released asset", got)
	}
}

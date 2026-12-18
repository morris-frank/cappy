package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/morris-frank/cappy/internal/platform/theme"
	menubar "github.com/morris-frank/cappy/internal/surface/menubar/app"
)

func TestTheMenuBarIsOfferedOnlyUnderABundle(t *testing.T) {
	for exe, want := range map[string]bool{
		"/Applications/Cappy.app/Contents/MacOS/cappy": true,
		"/usr/local/bin/cappy":                         false,
	} {
		var drawn []menubar.Bar
		drew := make(chan struct{})
		bar := func(ctx context.Context, bars <-chan menubar.Bar, _ <-chan menubar.Key) error {
			drawn = append(drawn, <-bars)
			close(drew)
			<-ctx.Done()
			return nil
		}
		desk := func() menubar.Desk { return menubar.Desk{Worker: "local"} }
		served := false
		// Under a bundle the desk serves until the bar has drawn, and its end
		// is what removes the item.
		serve := func(context.Context) error {
			if want {
				<-drew
			}
			served = true
			return nil
		}
		if err := watchDesk(context.Background(), exe, bar, desk, nil, serve); err != nil {
			t.Fatalf("%s: watchDesk: %v", exe, err)
		}
		if !served {
			t.Errorf("%s: the desk was not served", exe)
		}
		if got := len(drawn) > 0; got != want {
			t.Errorf("%s: menu bar offered = %v, want %v", exe, got, want)
		}
		if want && drawn[0].Title != "Cappy unknown" {
			t.Errorf("%s: first bar %q, want the idle title, unknown before the stream", exe, drawn[0].Title)
		}
	}
}

// streamOnce reads the active worker's event stream once, as follow does.
func streamOnce(t *testing.T, w *worker, handle func(event)) {
	t.Helper()
	op, err := w.operation("events")
	if err != nil {
		t.Fatal(err)
	}
	target := w.workers.active()
	w.stream(t.Context(), target, w.path(target, op), 0, handle)
}

// The header's word on the worker is the event stream's last: unknown before
// the stream said anything, nothing while it answers, offline once it ended.
func TestTheHeaderSaysWhatTheEventStreamLastSaid(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		rw.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(rw, "id: 1\nevent: log\ndata: \"a line\"\n\n")
	}))
	w := mustWorker(t, srv.URL, "")
	menu := deskMenu(w, &vaultSaid{}, nil, theme.PlainWords())
	if got := menu().Version; got != version {
		t.Errorf("Version = %q, want --version's %q", got, version)
	}
	pill := func() menubar.Status { return menubar.For(menu()).Page.Status }

	if got := menubar.For(menu()).Title; got != "Cappy unknown" || pill().State != "unknown" {
		t.Fatalf("before the stream: %+v under %q, want unknown", pill(), got)
	}
	during := menubar.Status{State: "unread"}
	streamOnce(t, w, func(event) { during = pill() })
	if during != (menubar.Status{}) {
		t.Errorf("while connected: %+v, want the worker answering", during)
	}
	if got := pill(); got.Text != "offline" || !strings.HasSuffix(got.Detail, " not answering: its event stream ended") {
		t.Errorf("after the stream ended: %+v", got)
	}
	srv.Close()
	streamOnce(t, w, func(event) {})
	if got := pill(); !strings.Contains(got.Detail, " not answering: ") || menubar.For(menu()).Title != "Cappy failed" {
		t.Errorf("with the worker down: %+v under %q", got, menubar.For(menu()).Title)
	}
}

// The vault tile is the keeper's last word, and off where nothing is named.
func TestTheSettingsSayWhatTheVaultKeeperLastSaid(t *testing.T) {
	said := &vaultSaid{}
	read := func() string {
		desk := menubar.Desk{Vault: said.read(), Settings: menubar.Settings{Components: []menubar.Setting{{Name: "team-vault", On: true}}}}
		return menubar.For(desk).Page.Settings.Components[0].Tip
	}
	serveVault(t.Context(), envOf(map[string]string{}), said)
	if got := read(); got != "Vault off" {
		t.Errorf("unnamed: %q", got)
	}
	serveVault(t.Context(), envOf(map[string]string{envVaultURL: "https://vault.example"}), said)
	if got := read(); !strings.HasPrefix(got, "Vault failed: ") {
		t.Errorf("named with nowhere to live: %q", got)
	}
	said = &vaultSaid{}
	said.synced(time.Time{}, nil)
	if got := read(); got != "Vault pending" {
		t.Errorf("kept, unsynced: %q", got)
	}
	said.synced(time.Date(2026, 10, 11, 9, 30, 0, 0, time.Local), nil)
	if got := read(); got != "Vault synced 09:30" {
		t.Errorf("synced: %q", got)
	}
}

// A card reading that changed alone is a bar to draw again, and an unchanged
// desk is not.
func TestAChangedCardIsANewBar(t *testing.T) {
	unread := menubar.For(menubar.Desk{Claude: menubar.Claude{Unread: true}})
	if !sameBar(unread, menubar.For(menubar.Desk{Claude: menubar.Claude{Unread: true}})) {
		t.Error("an unchanged desk was a new bar")
	}
	read := menubar.For(menubar.Desk{Claude: menubar.Claude{Burn: menubar.Burn{Known: true, Ratio: 1.4}}})
	if sameBar(unread, read) {
		t.Error("a burn card that changed alone was the same bar")
	}
}

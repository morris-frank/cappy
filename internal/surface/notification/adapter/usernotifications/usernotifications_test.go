package usernotifications

import (
	"context"
	"errors"
	"testing"

	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

type named string

func (named) Post(context.Context, app.Card) error { return nil }

// The notification centre serves a bundle and raises for anything else, so
// a cappy outside Cappy.app, or one built without cgo, posts through
// osascript exactly as before.
func TestABundledBuildPostsNativelyAndAnythingElseThroughOsascript(t *testing.T) {
	osa := func() (app.Poster, error) { return named("osascript"), nil }
	none := func() (app.Poster, error) { return nil, errors.New("no osascript") }
	for _, c := range []struct {
		name    string
		bundled bool
		native  bool
		osa     func() (app.Poster, error)
		want    app.Poster
	}{
		{"bundled with cgo", true, true, osa, native{}},
		{"unbundled", false, true, osa, named("osascript")},
		{"bundled without cgo", true, false, osa, named("osascript")},
	} {
		got, err := choose(c.bundled, c.native, c.osa)
		if err != nil || got != c.want {
			t.Errorf("%s: got %v, %v; want %v", c.name, got, err, c.want)
		}
	}
	if _, err := choose(false, true, none); err == nil {
		t.Error("unbundled with no osascript: want osascript's refusal")
	}
}

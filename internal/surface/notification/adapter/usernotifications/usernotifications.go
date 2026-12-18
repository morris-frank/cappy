// Package usernotifications posts a notification through the UserNotifications
// framework when cappy runs as Cappy.app, and through osascript otherwise.
//
// The notification centre is per bundle: it serves a process whose main bundle
// has an identifier and raises for a bare executable, which is why osascript
// was the only adapter until cappy shipped inside a bundle. Natively, the card
// is Cappy's, the permission is Cappy's in System Settings, and a withheld one
// is an error rather than osascript's silent success. A cappy run outside the
// bundle, or built without cgo, keeps osascript and everything its doc says it
// costs.
package usernotifications

import (
	"context"

	"github.com/morris-frank/cappy/internal/surface/notification/adapter/osascript"
	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

// native is the UserNotifications poster; post is per build.
type native struct{}

func (native) Post(ctx context.Context, c app.Card) error { return post(ctx, c) }

// New answers the native poster inside a bundle, else osascript's, or
// osascript's ErrUnavailable.
func New() (app.Poster, error) {
	return choose(bundled(), nativeBuilt, func() (app.Poster, error) { return osascript.New() })
}

func choose(bundled, built bool, fallback func() (app.Poster, error)) (app.Poster, error) {
	if bundled && built {
		return native{}, nil
	}
	return fallback()
}

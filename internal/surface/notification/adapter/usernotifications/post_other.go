//go:build !darwin || !cgo

package usernotifications

import (
	"context"
	"errors"

	"github.com/morris-frank/cappy/internal/surface/notification/app"
)

const nativeBuilt = false

func bundled() bool { return false }

func post(context.Context, app.Card) error {
	return errors.New("usernotifications: this build has no UserNotifications")
}

package app

import "context"

// Opens are the Open entries: Board, `cappy launch` in a terminal pane
// [focus]'s open places, the settings' Open Terminal and the link out for the
// plan, upcoming and history. It writes nothing: opening is not work.
type Opens struct {
	Board func(context.Context)
}

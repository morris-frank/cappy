//go:build lintfixture

// These imports must be reported by the depguard
// `surface-crosstalk-notification`,
// `surface-crosstalk-corpus`, `surface-crosstalk-api`, `surface-crosstalk-menubar` and `surface-crosstalk-slack` rules: one surface reaching into another. They
// name each surface's app package rather than its adapter deliberately — the
// crosstalk that would actually be tempting is a second surface reusing the
// first's rendering, not its client, and a rule that only caught the obvious
// half would not be the rule this is meant to be.
//
// `surface-crosstalk-mcp` left with internal/surface/mcp,
// `surface-crosstalk-http` with internal/surface/http, and `mcp-sdk` with
// internal/surface/corpus/adapter/mcp. One fixture proves
// every rule, because this package is outside every surface and therefore
// foreign to each.
//
// The websocket import is `slack-websocket`'s: this package is outside
// internal/surface/slack/adapter, the one place it may be linked.
package boundaryfixture

import (
	"github.com/coder/websocket"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
	menubarapp "github.com/morris-frank/cappy/internal/surface/menubar/app"
	notificationapp "github.com/morris-frank/cappy/internal/surface/notification/app"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
)

var (
	_ = notificationapp.Render
	_ = corpusapp.NewAnswers
	_ = surfaceapi.New
	_ = menubarapp.Content{}
	_ = slackapp.Routed
	_ = websocket.Dial
)

//go:build lintfixture

// These imports must be reported by the `foreign-<context>-internals` rules
// and by `surface-crosstalk-slack`: reaching into another context's adapter
// is never a collaboration point, its domain types are not a collaboration
// point either, and a surface is not one at any depth. They sit in an
// `adapter` directory rather than an `app` one precisely so the `app` rule
// cannot claim them first — see the note in ../app/violations.go.
package adapter

import (
	agentrundomain "github.com/morris-frank/cappy/internal/agentrun/domain"
	automationcloudrun "github.com/morris-frank/cappy/internal/automation/adapter/cloudrun"
	launchpadfocus "github.com/morris-frank/cappy/internal/launchpad/adapter/focus"
	lineargraphql "github.com/morris-frank/cappy/internal/linear/adapter/graphql"
	llmopenrouter "github.com/morris-frank/cappy/internal/llm/adapter/openrouter"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	publishvault "github.com/morris-frank/cappy/internal/publish/adapter/vault"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	slackapp "github.com/morris-frank/cappy/internal/surface/slack/app"
	workloopadapter "github.com/morris-frank/cappy/internal/workloop/adapter"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

var (
	_ = runstore.New                   // another context's adapter
	_ = meetingdomain.Assemble         // another context's domain types
	_ = agentrundomain.TitleFromPrompt // the same, for a context that arrived with the move
	_ = automationcloudrun.New         // the hosted job's handle is the automation context's
	_ = launchpadfocus.New             // the desk's focus adapter is an adapter like any other
	_ = lineargraphql.New              // the one adapter in the tree that writes into another system of record
	_ = llmopenrouter.New              // a provider binding is one context's adapter: ask through llm's app port
	_ = publishvault.New               // publish's note store: meeting reaches it through publish's app API instead
	_ = slackapp.RenderWave            // a surface is never imported from outside itself
	_ = searchdomain.Search            // search's match is cmd/cappy-corpus's to call, not another context's to copy
	// How wide a wave may be is the work loop's rule, and cutting the checkout
	// an agent runs in is its adapter. A context that reached for either would
	// be running half a wave of its own, with nothing saying which of the two
	// decided the cap.
	_ = workloopdomain.CapOf
	_ = workloopadapter.PlanFile{}
)

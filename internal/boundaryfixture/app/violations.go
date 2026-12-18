//go:build lintfixture

// Each import below must be reported by the depguard `app` rule (an
// application layer reaching for an adapter, a generated interchange type, or
// the terminal), except
// runlog/domain, which `app` says nothing about and `foreign-runlog-internals`
// must catch instead.
//
// depguard reports only the first rule that matches a given import, so every
// expectation in scripts/lint-boundaries.sh needs an import that exactly one
// rule can claim. That is why the foreign-adapter case lives in the sibling
// `adapter` fixture rather than here: here, `app` would claim it first.
package app

import (
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	"github.com/morris-frank/cappy/internal/runlog/domain"
)

var (
	_ = runstore.New              // app must declare ports, not import their implementations
	_ = runenvelope.RunEnvelope{} // app must not speak generated interchange types
	_ = domain.NewRun             // one context must not import another's domain types
	_ = lipgloss.NewStyle         // app must not depend on the terminal UI
)

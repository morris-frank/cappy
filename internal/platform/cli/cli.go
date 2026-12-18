// Package cli holds the machinery the interaction contract runs on, for every
// binary in this repository that presents a Cobra command tree.
//
// AGENTS.md requires the contract's *walk* to be per-binary, and it stays
// per-binary: nothing can reach into a `main` package, so each composition root
// owns its own interaction_test.go driving its own tree. It does not require
// the machinery underneath to be copied, and copying it is what a second Cobra
// binary otherwise costs — roughly three hundred lines of exit-code table,
// error classifier, arity helpers and catalogue-driven command builder, in two
// places, with nothing to notice when the two drift.
//
// So the table lives here once and the walks stay where they were. The
// division is: this package knows how a CLI reports and classifies, a `main`
// package knows what its commands are.
//
// It imports Cobra, which until now appeared only under cmd/. That is the same
// exception internal/platform/theme already is — a platform package may exist
// to render, and this one exists to render an interaction — and it is bounded
// by the dependency law's `platform` rule, which keeps it from reaching up into
// any bounded context.
package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"
)

// The interaction contract's exit codes. AGENTS.md states the contract; these
// constants are it in code, once.
//
// The table is the repository's and not a binary's: a binary that never asks a
// question simply never returns ExitUserDeclined, which is a fact about its
// commands rather than a reason for it to hold a second table. What each binary
// still owes is the walk that proves *its* tree returns these — see any
// cmd/*/interaction_test.go.
const (
	ExitOK                    = 0
	ExitCapabilityFailure     = 1
	ExitInvalidInvocation     = 2
	ExitUserDeclined          = 3
	ExitDependencyUnavailable = 4
	ExitConflict              = 5
	ExitInterrupted           = 130
)

// ExitError carries a specific process exit code alongside an error, for the
// two cases a command classifies for itself: an invalid invocation, and a
// fail-closed refusal to clobber. Everything else is classified centrally by
// ExitCodeFor, so a command does not have to remember the table.
//
// usage, when set, names the command whose description and usage should follow
// the message — the arity helpers set it, because they are the only place that
// holds the *cobra.Command needed to render it.
type ExitError struct {
	code  int
	err   error
	usage *cobra.Command
}

func (e *ExitError) Error() string { return e.err.Error() }
func (e *ExitError) Unwrap() error { return e.err }

// Code is the process exit code this error carries.
func (e *ExitError) Code() int { return e.code }

// Usage is the command whose description and usage should follow the message,
// or nil. A per-binary contract walk reads it to assert that an arity refusal
// carries something to print rather than failing in silence.
func (e *ExitError) Usage() *cobra.Command { return e.usage }

// NewExitError classifies err with a specific exit code and no usage.
func NewExitError(code int, err error) error { return &ExitError{code: code, err: err} }

// InvalidInvocation builds the exit-2 error the arity helpers return: the
// message, and the command whose usage should follow it.
func InvalidInvocation(cmd *cobra.Command, format string, args ...any) error {
	return &ExitError{code: ExitInvalidInvocation, err: fmt.Errorf(format, args...), usage: cmd}
}

// Writef writes the formatted text to w and discards the write error: a
// command has no further recovery available once its own stdout or stderr
// fails. It is the one best-effort print every binary and this package use.
func Writef(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

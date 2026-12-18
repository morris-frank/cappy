//go:build lintfixture

// This import must be reported by the depguard `platform` rule. It names a
// context's `app` package rather than its domain or adapter so that no
// `foreign-*-internals` rule can claim it first — see the note in
// ../../boundaryfixture/app/violations.go.
package boundaryfixture

import runlogapp "github.com/morris-frank/cappy/internal/runlog/app"

var _ = runlogapp.NewRecorder

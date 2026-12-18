//go:build lintfixture

// This import must be reported by the depguard `tui` rule. A board that opens
// its own database has stopped rendering an application API's answer and
// started deciding what the answer is.
package tui

import "database/sql"

var _ = sql.Open

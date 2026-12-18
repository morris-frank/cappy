// Package tui is the fixture package for the depguard `tui` rule, which holds
// a terminal UI to rendering what an application API gives it. It is named
// `tui` because that rule's glob is "**/internal/**/tui/**": the rule finds a
// UI by where it sits, so its fixture has to sit somewhere that looks like
// one. Its violation lives in violations.go behind the `lintfixture` build
// tag; this file exists only so the package still compiles without that tag.
package tui

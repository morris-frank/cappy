// Package boundaryfixture is the fixture package for the depguard
// `surface-crosstalk-*` rules — `notification`, `corpus`, `api`, `menubar`
// and `slack` today. Each rule excludes
// only the surface that owns it, so a package sitting directly under
// internal/surface is foreign to every one of them, and one fixture proves the
// whole family can fire.
//
// It was written standing in for a second surface cappy did not have, so that
// the first surface's rule would not match zero files for its whole life; the
// second surface arrived, and the fixture kept its job rather than losing it.
//
// Its violation lives in violations.go behind the `lintfixture` build tag;
// this file exists only so the package still compiles without that tag.
package boundaryfixture

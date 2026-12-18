// Package boundaryfixture is the fixture package for the depguard `kernel`
// rule, which holds the shared kernel to values: no other platform package and
// no filesystem. It lives under internal/platform/kernel because that is where
// the rule looks; see internal/boundaryfixture for the rest of the fixtures.
//
// Its violations live in violations.go behind the `lintfixture` build tag;
// this file exists only so the package still compiles without that tag.
package boundaryfixture

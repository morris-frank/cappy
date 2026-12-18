// Package boundaryfixture is the fixture package for the depguard `platform`
// rule, which forbids shared infrastructure from depending on a bounded
// context. It has to live under internal/platform because that is where the
// rule looks; see internal/boundaryfixture for the rest of the fixtures and
// the reasoning behind them.
//
// Its violation lives in violations.go behind the `lintfixture` build tag;
// this file exists only so the package still compiles without that tag.
package boundaryfixture

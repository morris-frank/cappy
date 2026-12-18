// Package boundaryfixture is the fixture package for the depguard rules whose
// glob covers cmd/cappy-worker: `no-tenant-connectors`, which makes "the binary an
// operator runs all day cannot read the company's calendar, inbox and
// channels" a property of the import graph rather than of where eleven files
// happen to sit, and `cmd-styles`.
//
// `cappy-worker-only`, the mirror that said what this binary may link, left for
// TestBinaryLinks, which reads the linker's whole graph rather than this
// directory's direct imports.
//
// It sits inside cmd/cappy-worker because that is where the rules' globs look.
// Nothing imports it and it declares no `main`, so `mise run build` compiles
// it and links it into nothing.
//
// Its violations live in violations.go behind the `lintfixture` build tag; this
// file exists only so the package still compiles without that tag.
package boundaryfixture

// Package boundaryfixture holds deliberate violations of AGENTS.md's
// dependency law, used to prove that .golangci.yml's depguard rules actually
// fire. It is not part of cappy's behavior and nothing imports it.
//
// Every file carrying a violation is behind the `lintfixture` build tag, so
// the ordinary build, vet, test and lint runs never see it. `mise run
// lint-boundaries` lints this tree *with* the tag and fails if any expected
// violation goes unreported.
//
// This exists because D-01 happened: the repository's only machine-enforced
// boundary matched zero files for its entire life, and nothing noticed,
// because no test asserted that the rule could fail. A boundary rule without
// a fixture proving it fires is indistinguishable from no rule at all.
//
// The `doc.go` in each subdirectory is deliberately untagged and empty: a
// package whose every file is excluded by a build constraint breaks `go build
// ./...`, so each fixture package needs one file that always compiles.
package boundaryfixture

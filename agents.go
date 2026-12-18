// Package cappy makes this repository's agent definitions and its secret
// rules readable by a running binary. It declares no behaviour of its own: the
// Markdown files under .claude/agents/ are the definitions, human-edited, and
// Claude Code reads them out of that directory by name.
//
// It sits at the module root because that is the only package directory that
// can reach them. A //go:embed pattern cannot leave its own package's
// directory, and .claude/agents cannot hold the package itself — Go ignores a
// directory whose name begins with a dot, and an import path cannot name one.
// The alternative is a copy of the pass definitions under internal/, which is
// the second place this repository refuses to keep a fact in.
// schemas/schemas.go is the same decision taken where the data already sat in
// a directory a package could live in.
//
// What the bytes are for: `cappy-worker loop step` hands an agent its own definition,
// and a binary somebody copied to a machine with no checkout beside it has no
// .claude/agents/ to point at. A definition on disk still wins — the
// precedence, and the refusal when a named one cannot be read, are
// internal/workloop/adapter's.
package cappy

import (
	"embed"
	"io/fs"
	"path"
)

// definitions is .claude/agents/, verbatim. Every file there is embedded and
// not only the four the schedule may launch: which agents are passes is an
// enumeration in internal/workloop/domain, and this supplies words rather than
// a decision — a definition here that is not a pass is still unlaunchable.
//
//go:embed .claude/agents/*.md
var definitions embed.FS

// AgentDefinition is the named agent's definition as it was at build time,
// reporting false for a name nothing was embedded for.
func AgentDefinition(agent string) (string, bool) {
	b, err := fs.ReadFile(definitions, path.Join(".claude/agents", agent+".md"))
	if err != nil {
		return "", false
	}
	return string(b), true
}

// gitleaksRules is .gitleaks.toml, the rule set `mise run check`'s gitleaks scans the
// checkout with, embedded for the same reason as the definitions: a hosted
// job redacting an agent session has no checkout to read it from, and a copy
// under internal/ would be a second rule set that drifts from the one the
// scan proves.
//
//go:embed .gitleaks.toml
var gitleaksRules []byte

// GitleaksRules is .gitleaks.toml as it was at build time.
func GitleaksRules() []byte { return gitleaksRules }

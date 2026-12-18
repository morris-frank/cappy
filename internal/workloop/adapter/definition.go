package adapter

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// ErrNoDefinition is what a pass has instead of the words it was going to
// follow. It is a sentinel because the composition root reports it as a
// dependency that is not there rather than as a pass that failed: nothing ran,
// and the difference is what a schedule reads.
var ErrNoDefinition = errors.New("no agent definition")

// AgentDefinitions answers with a pass's definition, preferring a file on disk
// to the copy built into the binary.
//
// The order is override, then the checkout, then the embed, and the three are
// not the same kind of answer. Dir is somebody's own directory of definitions,
// named deliberately, so a file missing from it is ErrNoDefinition and never a
// quiet fall back to the built-in words — an operator who pointed cappy at a
// directory and got the binary's own auditor would have no way of telling.
// Dir is cmd/cappy-worker's CAPPY_AGENT_DIR, and a named directory cappy could not
// read is exit 4.
// The checkout's own .claude/agents is not named by anybody and its absence is
// ordinary: that is the case the embed exists for, a copied binary with no
// checkout beside it.
//
// A file that is there is handed over as a path rather than as words, so the
// agent opens the same file the operator edits. It is read here anyway,
// because "there is a file" and "the file can be read" are two claims and only
// the second is worth acting on.
type AgentDefinitions struct {
	// Dir is a directory of agent definitions this operator named, or empty.
	Dir string
}

// Definition resolves what this pass's agent is to follow.
func (a AgentDefinitions) Definition(ctx context.Context, pass domain.Pass, project string) (domain.Definition, error) {
	if err := ctx.Err(); err != nil {
		return domain.Definition{}, err
	}
	if a.Dir != "" {
		path := filepath.Join(a.Dir, pass.Agent+".md")
		if _, err := os.ReadFile(path); err != nil {
			return domain.Definition{}, fmt.Errorf("workloop: %w: %s: %w", ErrNoDefinition, path, err)
		}
		return domain.Definition{Path: path}, nil
	}
	if path := pass.File(project); readable(path) {
		return domain.Definition{Path: path}, nil
	}
	text, ok := cappy.AgentDefinition(pass.Agent)
	if !ok {
		return domain.Definition{}, fmt.Errorf("workloop: %w for %s, and none is embedded in this binary", ErrNoDefinition, pass.Agent)
	}
	return domain.Definition{Text: text}, nil
}

func readable(path string) bool {
	_, err := os.ReadFile(path)
	return err == nil
}

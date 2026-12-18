// Package adapter implements the work loop's ports against the files and the
// git checkout the loop actually runs over.
package adapter

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// PlanFile reads the machine-readable tail of the plan: one tab-separated line
// per item the orchestrator decided should begin now.
//
// Tab-separated and not JSON, because the file is written by an agent and read
// by this: a format an LLM composes correctly every time is worth more here
// than one that can express nesting nothing needs. A blank line and a `#`
// comment are skipped so the orchestrator can leave a note in the file it is
// writing.
type PlanFile struct{ Path string }

// Items reads the plan. A file that is not there is no items and not an error:
// a loop that has never planned has no LAUNCH, and an empty one is how the
// orchestrator says "nothing should start" — the two mean the same thing to a
// wave and must not be told apart by whether one of them fails.
func (p PlanFile) Items(ctx context.Context) ([]domain.Item, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := os.Open(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workloop: read %s: %w", p.Path, err)
	}
	defer func() { _ = f.Close() }()

	var items []domain.Item
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.SplitN(line, "\t", 3)
		if len(fields) < 3 {
			// Reported rather than dropped: a row the orchestrator wrote and
			// this could not read is a lane that silently never starts, which
			// looks exactly like a lane with nothing to do.
			return nil, fmt.Errorf("workloop: %s: a plan line needs branch, lane and request separated by tabs: %q", p.Path, line)
		}
		items = append(items, domain.Item{
			Branch:  strings.TrimSpace(fields[0]),
			Lane:    strings.TrimSpace(fields[1]),
			Request: strings.TrimSpace(fields[2]),
		})
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("workloop: read %s: %w", p.Path, err)
	}
	return items, nil
}

// PlanLanes reads PLAN's lane headers, which scope each lane to the
// repositories it may launch in. A PLAN that is not there is no lanes, so
// every item LAUNCH names is refused for want of a header rather than
// launched somewhere nobody said.
type PlanLanes struct{ Path string }

// Lanes reads and parses the file.
func (p PlanLanes) Lanes(ctx context.Context) ([]domain.Lane, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	text, err := os.ReadFile(p.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("workloop: read %s: %w", p.Path, err)
	}
	return domain.ParseLanes(string(text))
}

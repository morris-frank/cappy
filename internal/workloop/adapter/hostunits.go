package adapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// HostUnits reads whether the work loop's schedule is installed from the
// worker host's systemd units, which the deployment's Terraform stacks/core/worker
// (local.loop_jobs) owns and writes: the schedule's one owner, so cappy keeps
// no copy of it. Dir is the host's /etc/systemd/system, bound read-only into
// cappy-worker's container.
type HostUnits struct{ Dir string }

// Installed is whether the host enables any mario-loop-* timer or path unit.
// No Dir, or one that is not there, is an error, never "not installed".
func (h HostUnits) Installed(context.Context) (bool, error) {
	if h.Dir == "" {
		return false, errors.New("no host systemd directory to read the loop's schedule from")
	}
	if _, err := os.Stat(h.Dir); err != nil {
		return false, fmt.Errorf("read the host's loop units: %w", err)
	}
	for _, wants := range []string{"timers.target.wants", "paths.target.wants"} {
		entries, err := os.ReadDir(filepath.Join(h.Dir, wants))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return false, fmt.Errorf("read the host's loop units: %w", err)
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), "mario-loop-") {
				return true, nil
			}
		}
	}
	return false, nil
}

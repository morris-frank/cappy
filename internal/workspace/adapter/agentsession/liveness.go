package agentsession

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// claudeRegistryEntry is the part of a Claude Code session record cappy reads.
// The file is named for the process id and repeats it inside, and cappy
// believes the field rather than the name: a name is a convention, a field is
// what the program wrote.
type claudeRegistryEntry struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
	CWD       string `json:"cwd"`
}

// claudeRoster is the set of sessions Claude Code says it is running, keyed by
// session id. A nil roster is "not measured" and never "none running" — the
// distinction is the whole of why liveness is a tri-state.
type claudeRoster map[string]claudeRegistryEntry

// readClaudeRoster reads Claude Code's registry of live sessions.
//
// Claude Code writes one JSON file per running session under
// ~/.claude/sessions, named for the process id, and removes it when that
// process exits — so the directory *is* the roster, and a transcript with no
// entry is a session nothing is holding any more. That is the one inference
// this file makes, and it is worth naming because it is what could stop being
// true: a version that stopped cleaning up would make every finished session
// read as running rather than dead, and a version that stopped writing the
// directory at all makes every session unknown, which is the safe direction.
//
// An absent or unreadable directory yields nil, which every caller reports as
// unknown. A single unreadable or malformed file is skipped: the store belongs
// to another program and may be mid-write.
func readClaudeRoster(dir string) claudeRoster {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}

	roster := claudeRoster{}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			continue
		}
		var record claudeRegistryEntry
		if err := json.Unmarshal(body, &record); err != nil || record.SessionID == "" {
			continue
		}
		roster[record.SessionID] = record
	}
	return roster
}

// liveness reports what the roster says about one session id, and the working
// directory it was started in where the roster knows it.
//
// A roster entry whose process is gone is a session that exited between the
// registry being written and this read; it is dead exactly as an absent entry
// is. The one thing this cannot distinguish is a reused process id — a pid the
// operating system handed to something unrelated reads as running — which is
// the cost of not attaching to the process, and it is bounded: it can only
// ever make a dead session look alive for as long as that transcript stays in
// the board's window.
func (r claudeRoster) liveness(sessionID string) (domain.Liveness, string) {
	if r == nil {
		return domain.LivenessUnknown, ""
	}
	entry, ok := r[sessionID]
	if !ok {
		return domain.LivenessDead, ""
	}
	if !processAlive(entry.PID) {
		return domain.LivenessDead, entry.CWD
	}
	return domain.LivenessRunning, entry.CWD
}

// processAlive asks the kernel whether a process id is still there, with the
// null signal — the cheapest question available and the only one that does not
// disturb what it is asking about. A signal refused for permissions is
// evidence the process exists, so EPERM is alive: another user's agent is not
// a dead one.
func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	process, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	err = process.Signal(syscall.Signal(0))
	return err == nil || errors.Is(err, syscall.EPERM)
}

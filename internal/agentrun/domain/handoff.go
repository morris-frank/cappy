package domain

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
)

// AgentContainer is the hosted worker's one container every saved task's
// launch runs in (the deployment's Terraform core/worker), its homes folders side by
// side: isolation between owners is by folder, not by container (platform
// ADR-033).
const AgentContainer = "agent"

// AgentHome is owner's home folder, a roster email's, under the agent
// container's homes: mario- and its local part, lowercased, every character
// outside a-z0-9 a hyphen; mario-shared for no owner. The names the
// per-member containers had, so their homes stay where they are.
func AgentHome(owner string) string {
	local, _, _ := strings.Cut(strings.ToLower(owner), "@")
	if local == "" {
		return "mario-shared"
	}
	return "mario-" + strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, local)
}

// Handoff is what the worker hands an owner's `cappy-worker agent launch` on its
// stdin, one JSON line ahead of the agent's own input: the repository to clone
// into the owner's home, the GitHub token to clone and push with, and the
// subscription's environment. Stdin because argv and a `docker exec --env` are
// readable to anyone who can inspect the container, and a file the worker
// wrote would have to sit in the owner's home, outlasting the launch.
type Handoff struct {
	// Origin is the HTTPS clone URL of the launch's repository; empty runs
	// the agent in a directory of its own holding Repositories.
	Origin string `json:"origin,omitempty"`
	// Repositories are a workspace root's members, each cloned at its path
	// under the agent's directory, as a workstation's root holds them; handed
	// only where Origin is empty.
	Repositories []HandedRepository `json:"repositories,omitempty"`
	GitHubToken  string             `json:"github_token,omitempty"`
	Env          []string           `json:"env,omitempty"`
	// Slice is the owner's slice, its files' bytes following this line back
	// to back in this order, ahead of the agent's own input. nil hands none;
	// empty is a slice fetched that held nothing, never one not fetched.
	Slice []SliceFile `json:"slice"`
}

// HandedRepository is one workspace member: its path under the root, local,
// and its HTTPS clone URL.
type HandedRepository struct {
	Path   string `json:"path"`
	Origin string `json:"origin"`
}

// SliceFile is one object of an owner's slice: its custody key, which is also
// its path under the slice directory, and its length on the stream.
type SliceFile struct {
	Key  string `json:"key"`
	Size int64  `json:"size"`
}

// SliceEnv names the directory an attributed saved task's agent finds its
// owner's slice in, removed when its launch ends.
const SliceEnv = "CAPPY_SLICE_DIR"

// LaunchEnv marks an agent cappy launched, set in its environment wherever
// one starts (adapter.ExecStarter, and OwnerEnv in the agent container). It
// exists so a task the agent writes down through `cappy-worker backlog add` is
// saved as the loop's (OriginLoop) rather than the terminal's: the agent types
// at a shell as a person would, and only this tells its follow-up from their
// request, which the Linear projection lists and the loop's own skips.
const LaunchEnv = "CAPPY_AGENT_LAUNCH"

// Line is h as the one line ReadHandoff reads.
func (h Handoff) Line() ([]byte, error) {
	line, err := json.Marshal(h)
	if err != nil {
		return nil, fmt.Errorf("agentrun: handoff: %w", err)
	}
	return append(line, '\n'), nil
}

// ReadHandoff reads one Handoff line from r a byte at a time, so nothing after
// it is consumed: what follows is the agent's stdin, read by the agent itself.
func ReadHandoff(r io.Reader) (Handoff, error) {
	var line []byte
	b := make([]byte, 1)
	for {
		n, err := r.Read(b)
		if n == 1 {
			if b[0] == '\n' {
				break
			}
			line = append(line, b[0])
		}
		if errors.Is(err, io.EOF) {
			return Handoff{}, fmt.Errorf("agentrun: handoff ended before its line did")
		}
		if err != nil {
			return Handoff{}, fmt.Errorf("agentrun: handoff: %w", err)
		}
	}
	var h Handoff
	if err := json.Unmarshal(line, &h); err != nil {
		return Handoff{}, fmt.Errorf("agentrun: handoff: %w", err)
	}
	return h, nil
}

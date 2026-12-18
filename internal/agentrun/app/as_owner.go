package app

import (
	"bytes"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/agentrun/domain"
	"github.com/morris-frank/cappy/internal/platform/idgen"
)

// AsOwner starts a saved task's launch on the hosted worker in the one agent
// container the deployment's Terraform core/worker runs, in its owner's home folder
// there (domain.AgentHome):
// `docker exec -i -e HOME=<Homes>/<home> agent <cappy-worker> agent launch <branch> -- <agent argv>`.
// That launch clones into the owner's home, out of cappy-worker's container,
// whose lanes never see the homes. A launch at the workspace root,
// which names no one repository, is handed every member's origin, so it runs
// among them as it would at a workstation's root. nil, a workstation's, where
// no such container exists, starts every launch as the worker as before; so
// does a launch carrying no saved task — a loop lane, a review, a free
// dispatch — which works in the worker's own checkouts.
type AsOwner struct {
	// cappy-worker is cappy-worker's path inside the agent container.
	Worker string
	// Homes is the directory holding every owner's home in the agent container.
	Homes string
	// GitHubToken is asked at each launch and handed to it on stdin, to
	// clone and push. The agent container cannot mint another, so a GitHub App
	// token, living an hour, is all an owner's launch pushes with. nil hands none.
	GitHubToken func() string
	// Origins names the clone URL of a launch's working directory.
	Origins OriginReader
	// Members lists a workspace root's member checkouts; nil hands none.
	Members MemberReader
	// Slices stages an attributed task's owner's slice, handed on after the
	// handoff line; nil fetches none, and every such launch says so.
	Slices SliceSource
}

// OriginReader is dir's HTTPS clone URL, empty where it has none.
type OriginReader interface {
	Origin(dir string) string
}

// MemberReader is the member checkouts' directories under root.
type MemberReader interface {
	Members(root string) []string
}

// wrap is inv's argv started in req's owner's home in the agent container, and the stdin that
// hands it the token, environment and any slice ahead of the agent's own input.
func (o AsOwner) wrap(req SessionRequest, inv domain.Invocation, slice *StagedSlice, stdin io.Reader) ([]string, io.Reader, error) {
	id, err := idgen.New()
	if err != nil {
		return nil, nil, err
	}
	// A stored token's config directory is the worker's, which the agent
	// container does not mount; its claude keeps its own under the owner's home.
	env := slices.DeleteFunc(slices.Clone(inv.Env), func(kv string) bool { return strings.HasPrefix(kv, "CLAUDE_CONFIG_DIR=") })
	handoff := domain.Handoff{Env: env}
	if o.GitHubToken != nil {
		handoff.GitHubToken = o.GitHubToken()
	}
	if o.Origins != nil {
		handoff.Origin = o.Origins.Origin(req.WorkDir)
		if handoff.Origin == "" && o.Members != nil {
			for _, dir := range o.Members.Members(req.WorkDir) {
				rel, err := filepath.Rel(req.WorkDir, dir)
				origin := o.Origins.Origin(dir)
				if err == nil && filepath.IsLocal(rel) && origin != "" {
					handoff.Repositories = append(handoff.Repositories, domain.HandedRepository{Path: rel, Origin: origin})
				}
			}
		}
	}
	sliced := io.Reader(strings.NewReader(""))
	if slice != nil {
		handoff.Slice, sliced = slice.Files, slice.Bytes
	}
	line, err := handoff.Line()
	if err != nil {
		return nil, nil, err
	}
	if stdin == nil {
		stdin = strings.NewReader("")
	}
	argv := append([]string{
		"docker", "exec", "-i", "-e", "HOME=" + filepath.Join(o.Homes, domain.AgentHome(req.Owner)),
		domain.AgentContainer, o.Worker, "agent", "launch",
		domain.WorktreeName(id), "--",
	}, inv.Argv...)
	return argv, io.MultiReader(bytes.NewReader(line), sliced, stdin), nil
}

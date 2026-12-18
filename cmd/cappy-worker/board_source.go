package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"

	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	githubsource "github.com/morris-frank/cappy/internal/workspace/adapter/github"
	"github.com/morris-frank/cappy/internal/workspace/adapter/gogit"
	"github.com/morris-frank/cappy/internal/workspace/adapter/worktreestatus"
)

// envStatusSources selects which of the two optional sources the board
// consults: a comma- or space-separated list drawn from "github" and "agents",
// or "none" for neither. Unset means both, which is the whole point of the
// board.
//
// It is an environment variable rather than a flag because it is a property of
// where cappy is running — a CI machine with no GitHub token, a tour sandbox
// that must not touch the network — not a choice made per invocation.
const envStatusSources = "CAPPY_STATUS_SOURCES"

// boardSource binds the collector to this machine's workspace, which is what
// the dashboard's Source port asks for: a board, with no arguments.
type boardSource struct {
	collector *workspaceapp.Collector
	root      string
}

func (s boardSource) Collect(ctx context.Context) (workspacedomain.Board, error) {
	return s.collector.Collect(ctx, s.root)
}

// boardKept is what a worker keeps across its board reads, each reading read
// again only as its own doc says. A nil field reads afresh, and a nil prs
// attaches no GitHub reading at all.
type boardKept struct {
	// prs is GitHub's pull requests, which a board draws without waiting on
	// GitHub.
	prs *workspaceapp.KeptPullRequests
	// repos and trees are each repository's go-git reading and each working
	// tree's count, read again when its own files move.
	repos *workspaceapp.KeptRepos
	trees *workspaceapp.KeptTrees
	// tasks is the tasks tab's states, read again when the library, the
	// queue or the run log moves.
	tasks *keptTaskStates
}

// keepBoard is a worker's boardKept, each GitHub reading landing announced
// on events.
func keepBoard(events *surfaceapi.Broker) boardKept {
	reader, counter := gogit.NewReader(), worktreestatus.New()
	return boardKept{
		prs:   boardPullRequests(events),
		repos: workspaceapp.KeepRepos(reader, reader),
		trees: workspaceapp.KeepTrees(counter, counter),
		tasks: &keptTaskStates{},
	}
}

// newBoardSource wires the collector. Every optional source that is enabled is
// attached; one that is off is simply not attached, and the board reports it as
// skipped rather than as empty. kept's readings are read through where held.
func newBoardSource(kept boardKept) boardSource {
	enabled := statusSources()

	opts := []workspaceapp.CollectorOption{}
	// No token is the GitHub source off, and so not attached.
	if kept.prs != nil && enabled["github"] && githubToken() != "" {
		opts = append(opts, workspaceapp.WithPullRequests(kept.prs))
	}
	if enabled["agents"] {
		if home, err := os.UserHomeDir(); err == nil {
			opts = append(opts, workspaceapp.WithAgents(agentSessions(home)))
		}
	}

	var repos workspaceapp.RepoReader = gogit.NewReader()
	if kept.repos != nil {
		repos = kept.repos
	}
	var trees workspaceapp.TreeCounter = worktreestatus.New()
	if kept.trees != nil {
		trees = kept.trees
	}
	return boardSource{
		collector: workspaceapp.NewCollector(repos, trees, opts...),
		root:      workspaceapp.Root(),
	}
}

// boardPullRequests is the board's GitHub reading, kept across board reads
// and refreshed behind them, each refresh announced on events as EventBoard
// so a desk reads the board again.
func boardPullRequests(events *surfaceapi.Broker) *workspaceapp.KeptPullRequests {
	return workspaceapp.KeepPullRequests(boardGitHub{}, func() {
		if events != nil {
			events.Publish(surfaceapi.EventBoard, map[string]string{"source": string(workspacedomain.SourceGitHub)})
		}
	})
}

// boardGitHub resolves its token at each reading, not once: the worker's
// GitHub App mints one with an hour to live, and a kept source outlives it.
type boardGitHub struct{}

func (boardGitHub) PullRequests(ctx context.Context, remotes []workspacedomain.Remote) (map[string][]workspacedomain.PullRequest, error) {
	token := githubToken()
	if token == "" {
		return nil, errors.New("github: no token")
	}
	return githubsource.New(token).PullRequests(ctx, remotes)
}

func statusSources() map[string]bool {
	raw, set := os.LookupEnv(envStatusSources)
	if !set {
		return map[string]bool{"github": true, "agents": true}
	}

	enabled := map[string]bool{}
	for _, field := range strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' }) {
		if field != "none" {
			enabled[field] = true
		}
	}
	return enabled
}

// workspaceSessions is the board's agentSessions reading over the workspace,
// flattened, and none of the rest of the board: no tree is counted and GitHub
// is not asked. A session source that failed is its error, never an empty
// list — a source not consulted is not one that found nothing.
func workspaceSessions(ctx context.Context) ([]workspacedomain.AgentSession, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("find home: %w", err)
	}
	collector := workspaceapp.NewCollector(gogit.NewReader(), worktreestatus.New(), workspaceapp.WithAgents(agentSessions(home)))
	return collector.Sessions(ctx, workspaceapp.Root())
}

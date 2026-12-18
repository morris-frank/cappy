// Package claudesession finds Claude Code session files and reads each into
// the normalised turns internal/platform/kernel/agentlog parses and the
// session's own facts in schemas/agent-session-sidecar.schema.json. It reads
// and nothing else: it takes no custody, so the sidecar's contentHash and
// redaction — facts about bytes as held, after redaction — are left for the
// custody path.
//
// A session lives at <profile>/projects/<dir>/<session>.jsonl under every
// profile directory the composition root resolves — CAPPY_CLAUDE_CONFIG_DIRS,
// else ~/.claude, burnRoots' rule — because a rotation member's sessions are
// written under that member's directory. The format is agentlog's, the one
// parser the agent context's burn and transcript pane read the same files
// with; what is this package's is where the files are and what a sidecar
// says of one.
//
// A subagent is recorded as it appears and never merged into its parent: its
// file under <session>/subagents/, or a parent record marked isSidechain, is a
// Sidechain of its own turns, and the parent's turn count and tokens exclude
// it. A line that will not parse is reported in Session.Unparsed and costs the
// rest of the file nothing.
package claudesession

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v6"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// ErrNoConversation is a file holding no user record, so no session facts: a
// file Claude Code created and wrote only its own bookkeeping into.
var ErrNoConversation = errors.New("claudesession: no user record")

// Found is one session file under one profile directory.
type Found struct {
	ProfileDir string
	Path       string
}

// Session is one session file read.
type Session struct {
	// Sidecar is the session's facts. ContentHash and Redaction are zero: they
	// describe bytes as held, and this package holds nothing.
	Sidecar    agentsessionsidecar.AgentSessionSidecar
	Turns      []agentlog.Turn
	Sidechains []Sidechain
	Unparsed   []agentlog.Unparsed
	// Title is the operator's custom-title where they set one, else Claude
	// Code's ai-title, the last of each; empty where the file holds neither.
	Title string
}

// Sidechain is one subagent's turns, kept apart from its parent's.
type Sidechain struct {
	AgentID string
	// AgentType, Description and ToolUseID are the subagent's meta.json, where
	// Claude Code wrote one: the parent's call that started it is ToolUseID.
	AgentType   string
	Description string
	ToolUseID   string
	Turns       []agentlog.Turn
}

// Find lists every session file under each profile directory. A profile with
// no projects directory holds no sessions; one that could not be read is an
// error, because a profile nothing consulted is not one that holds nothing.
func Find(profiles []string) ([]Found, error) {
	var found []Found
	for _, profile := range profiles {
		projects := filepath.Join(profile, "projects")
		dirs, err := os.ReadDir(projects)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("claudesession: read %s: %w", projects, err)
		}
		for _, dir := range dirs {
			if !dir.IsDir() {
				continue
			}
			entries, err := os.ReadDir(filepath.Join(projects, dir.Name()))
			if err != nil {
				return nil, fmt.Errorf("claudesession: read %s: %w", dir.Name(), err)
			}
			for _, e := range entries {
				if !e.IsDir() && strings.HasSuffix(e.Name(), ".jsonl") {
					found = append(found, Found{ProfileDir: profile, Path: filepath.Join(projects, dir.Name(), e.Name())})
				}
			}
		}
	}
	return found, nil
}

// Read reads one session file and the subagent files beside it.
func Read(f Found) (Session, error) {
	file, err := os.Open(f.Path)
	if err != nil {
		return Session{}, fmt.Errorf("claudesession: %w", err)
	}
	defer func() { _ = file.Close() }()
	s, err := parse(f, file)
	if err != nil {
		return Session{}, err
	}
	subs, err := s.readSubagents(strings.TrimSuffix(f.Path, ".jsonl"))
	if err != nil {
		return Session{}, err
	}
	s.Sidechains = append(s.Sidechains, subs...)
	// Only here, on the machine that ran it: Parse reads bytes elsewhere.
	if origin := originOf(s.Sidecar.Capture.LocalFile.Cwd); origin != "" {
		if s.Sidecar.Capture.LocalFile.Git == nil {
			s.Sidecar.Capture.LocalFile.Git = &agentsessionsidecar.Git{}
		}
		s.Sidecar.Capture.LocalFile.Git.Origin = &origin
	}
	return s, nil
}

// Parse reads a session's bytes already in hand — custody's redaction, or one
// redacted in place — as though they were at f.Path. The subagent files beside
// a session are not among those bytes, so only its inline sidechains are read.
func Parse(f Found, jsonl []byte) (Session, error) {
	return parse(f, bytes.NewReader(jsonl))
}

func parse(f Found, r io.Reader) (Session, error) {
	parent, err := agentlog.ParseClaude(f.Path, r)
	if err != nil {
		return Session{}, fmt.Errorf("claudesession: %w", err)
	}
	if parent.First == nil {
		return Session{}, fmt.Errorf("%w in %s", ErrNoConversation, f.Path)
	}
	s := Session{Turns: parent.Main(), Unparsed: parent.Unparsed, Title: parent.CustomTitle}
	if s.Title == "" {
		s.Title = parent.AITitle
	}
	for _, chain := range parent.Chains {
		if chain.AgentID != "" {
			s.Sidechains = append(s.Sidechains, Sidechain{AgentID: chain.AgentID, Turns: chain.Turns})
		}
	}
	s.Sidecar = sidecar(f, parent, s.Turns)
	return s, nil
}

func (s *Session) readSubagents(dir string) ([]Sidechain, error) {
	dir = filepath.Join(dir, "subagents")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("claudesession: read %s: %w", dir, err)
	}
	var chains []Sidechain
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasPrefix(name, "agent-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		path := filepath.Join(dir, name)
		read, err := readFile(path)
		if err != nil {
			return nil, err
		}
		s.Unparsed = append(s.Unparsed, read.Unparsed...)
		meta := s.readMeta(strings.TrimSuffix(path, ".jsonl") + ".meta.json")
		for _, chain := range read.Chains {
			// Every record of a subagent's file is its own sidechain; the
			// file name is the id where a record did not say.
			agentID := chain.AgentID
			if agentID == "" {
				agentID = strings.TrimPrefix(strings.TrimSuffix(name, ".jsonl"), "agent-")
			}
			chains = append(chains, Sidechain{
				AgentID: agentID, AgentType: meta.AgentType, Description: meta.Description,
				ToolUseID: meta.ToolUseID, Turns: chain.Turns,
			})
		}
	}
	return chains, nil
}

func readFile(path string) (agentlog.ClaudeFile, error) {
	file, err := os.Open(path)
	if err != nil {
		return agentlog.ClaudeFile{}, fmt.Errorf("claudesession: %w", err)
	}
	defer func() { _ = file.Close() }()
	read, err := agentlog.ParseClaude(path, file)
	if err != nil {
		return agentlog.ClaudeFile{}, fmt.Errorf("claudesession: %w", err)
	}
	return read, nil
}

type subagentMeta struct {
	AgentType   string `json:"agentType"`
	Description string `json:"description"`
	ToolUseID   string `json:"toolUseId"`
}

func (s *Session) readMeta(path string) subagentMeta {
	var meta subagentMeta
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return meta
	}
	if err == nil {
		err = json.Unmarshal(data, &meta)
	}
	if err != nil {
		s.Unparsed = append(s.Unparsed, agentlog.Unparsed{Path: path, Err: err})
	}
	return meta
}

func sidecar(f Found, file agentlog.ClaudeFile, turns []agentlog.Turn) agentsessionsidecar.AgentSessionSidecar {
	first := file.First
	out := agentsessionsidecar.AgentSessionSidecar{
		SchemaVersion: 2,
		Harness:       agentsessionsidecar.AgentSessionSidecarHarnessClaudeCode,
		// The file's name and not a record's: a forked session's file opens
		// with the records it copied, which carry the session they came from.
		SessionId: strings.TrimSuffix(filepath.Base(f.Path), ".jsonl"),
		Capture: agentsessionsidecar.Capture{
			Source:         agentsessionsidecar.CaptureSourceLocalFile,
			HarnessVersion: first.Version,
			StartedAt:      file.Earliest,
			EndedAt:        file.Latest,
			TurnCount:      len(turns),
			LocalFile:      &agentsessionsidecar.LocalFile{Cwd: first.Cwd, ProfileDir: f.ProfileDir},
		},
	}
	if first.Entrypoint != "" {
		entrypoint := first.Entrypoint
		out.Capture.LocalFile.Client = &agentsessionsidecar.Client{Entrypoint: &entrypoint}
	}
	if first.GitBranch != "" {
		branch := first.GitBranch
		out.Capture.LocalFile.Git = &agentsessionsidecar.Git{Branch: &branch}
	}
	said, reasoning := false, 0
	for _, t := range turns {
		if u := t.Usage; u != nil {
			out.Capture.Tokens.InputTokens += u.InputTokens
			out.Capture.Tokens.OutputTokens += u.OutputTokens
			out.Capture.Tokens.CacheReadTokens += u.CacheReadTokens
			out.Capture.Tokens.CacheWriteTokens += u.CacheWriteTokens
			if u.ReasoningTokens != nil {
				said, reasoning = true, reasoning+*u.ReasoningTokens
			}
		}
	}
	// Absent where no turn said, rather than a zero nobody measured.
	if said {
		out.Capture.Tokens.ReasoningTokens = &reasoning
	}
	return out
}

// originOf is the origin remote's URL, verbatim, of the repository holding
// cwd as it is on disk when read, since Claude Code records none: empty where
// cwd is gone, in no repository, or its repository has no origin.
func originOf(cwd string) string {
	if cwd == "" {
		return ""
	}
	repo, err := git.PlainOpenWithOptions(cwd, &git.PlainOpenOptions{DetectDotGit: true})
	if err != nil {
		return ""
	}
	remote, err := repo.Remote(git.DefaultRemoteName)
	if err != nil || len(remote.Config().URLs) == 0 {
		return ""
	}
	origin := remote.Config().URLs[0]
	// A URL's userinfo can be a token, and the sidecar is held unredacted.
	if u, err := url.Parse(origin); err == nil && u.User != nil {
		u.User = nil
		origin = u.String()
	}
	return origin
}

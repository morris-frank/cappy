// Package agentsession reports which local coding agents have recently been
// writing, and in which working directory.
//
// It reads the transcript files the agents already keep — Claude Code under
// ~/.claude/projects, Codex under ~/.codex/sessions — for a kind, a session id,
// a directory, and when the file was last appended to. A transcript's
// modification time is evidence that something wrote and nothing more, so it
// is never reported as an agent working or finished.
//
// Liveness is a second, separate reading, and it is the only thing here that
// claims a process. Claude Code keeps a registry of its running sessions under
// ~/.claude/sessions, so a Claude session is measured against that registry —
// see liveness.go, which names the one inference it makes. A Codex session is
// measured by its writer lock under thread-writer-locks, which codex holds for
// the session's life — see codexlock.go, which names what was measured.
//
// Both formats are internal/platform/kernel/agentlog's to read; which
// directories hold them and what a session's file says about liveness are
// this package's. Both layouts are read-only and belong to other programs. Neither is a
// documented interface, so both are treated as observations that may stop
// matching: a layout cappy no longer recognises yields no sessions, never a
// wrong attribution.
package agentsession

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/claudeproj"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/workspace/domain"
)

const (
	// DefaultWindow is how far back a transcript's last write can be and still
	// be worth reporting. The board only distinguishes "writing now" from
	// "wrote earlier today", so a week is generous; its real job is keeping
	// the scan proportional to recent work rather than to everything on disk.
	DefaultWindow = 7 * 24 * time.Hour
)

// Source reads both agents' session stores.
type Source struct {
	claude        []claudeProfile
	codexSessions string
	codexLocks    string
	window        time.Duration
}

// claudeProfile is one Claude Code config directory: its transcripts and the
// registry of the sessions it is running, which are read together because a
// session is only ever registered in the profile it writes under.
type claudeProfile struct {
	projects  string
	sessions  string
	configDir string
}

func profileAt(root string) claudeProfile {
	return claudeProfile{projects: filepath.Join(root, "projects"), sessions: filepath.Join(root, "sessions"), configDir: root}
}

// Option configures a Source.
type Option func(*Source)

// WithClaudeRoots reads Claude Code under each of roots — a CLAUDE_CONFIG_DIR
// apiece — instead of the default ~/.claude. A launch run under a rotation
// member keeps its transcript and its registry entry in that member's
// directory, so a reading of the default alone draws it as not running.
// Every profile's sessions are merged under the same longest-root rule, and a
// root named twice is read once.
func WithClaudeRoots(roots ...string) Option {
	return func(s *Source) {
		s.claude = nil
		seen := map[string]bool{}
		for _, root := range roots {
			if root == "" || seen[filepath.Clean(root)] {
				continue
			}
			seen[filepath.Clean(root)] = true
			s.claude = append(s.claude, profileAt(root))
		}
	}
}

// WithCodexHome reads Codex under dir — a CODEX_HOME — instead of ~/.codex,
// its transcripts and its writer locks both. An empty dir changes nothing.
func WithCodexHome(dir string) Option {
	return func(s *Source) {
		if dir == "" {
			return
		}
		s.codexSessions = filepath.Join(dir, "sessions")
		s.codexLocks = filepath.Join(dir, codexLockDir)
	}
}

// New builds a Source reading the standard locations under home.
func New(home string, opts ...Option) Source {
	s := Source{
		claude:        []claudeProfile{{projects: filepath.Join(home, ".claude", "projects"), sessions: filepath.Join(home, ".claude", "sessions")}},
		codexSessions: filepath.Join(home, ".codex", "sessions"),
		codexLocks:    filepath.Join(home, ".codex", codexLockDir),
		window:        DefaultWindow,
	}
	for _, opt := range opts {
		opt(&s)
	}
	return s
}

// Sessions returns the recent sessions rooted at or beneath each of roots,
// keyed by the root they belong to.
//
// A session is attributed to the *longest* root that contains it. That rule is
// what makes worktrees work: a checkout at <repo>/.claude/worktrees/x sits
// inside <repo>, and an agent writing there is working on the worktree, not on
// the repository it was spawned from.
//
// A store that is absent contributes nothing and is not an error — most
// machines have one of these agents installed, not both. A store that is there
// and cannot be read fails the whole reading, in any one profile: the sessions
// the others hold would be drawn as everything there is.
func (s Source) Sessions(ctx context.Context, roots []string) (map[string][]domain.AgentSession, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	out := map[string][]domain.AgentSession{}
	cutoff := time.Now().Add(-s.window)

	// Roots are matched longest-first, so the first hit is the deepest one.
	ordered := longestFirst(roots)

	for _, profile := range s.claude {
		if err := profile.read(ctx, ordered, cutoff, out, readClaudeRoster(profile.sessions)); err != nil {
			return nil, err
		}
	}
	if err := s.readCodex(ctx, ordered, cutoff, out); err != nil {
		return nil, err
	}

	return out, nil
}

// read walks one profile's Claude Code project directories.
//
// Claude Code names each directory after the working directory it was launched
// in; the rule is claudeproj's, because the agent context reads the same
// directories to find a recorded launch's transcript. Encoding each root and
// matching forwards is both exact and cheap, and it attributes an agent
// launched somewhere inside a checkout to that checkout.
func (s claudeProfile) read(ctx context.Context, roots []string, cutoff time.Time, out map[string][]domain.AgentSession, roster claudeRoster) error {
	entries, err := os.ReadDir(s.projects)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return fmt.Errorf("agentsession: read %s: %w", s.projects, err)
	}

	encoded := make([]string, len(roots))
	for i, root := range roots {
		encoded[i] = claudeproj.Dir(root)
	}

	for _, entry := range entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		if !entry.IsDir() {
			continue
		}

		root, ok := matchEncodedRoot(entry.Name(), roots, encoded)
		if !ok {
			continue
		}

		sessions, err := os.ReadDir(filepath.Join(s.projects, entry.Name()))
		if err != nil {
			continue
		}
		for _, session := range sessions {
			name, ok := strings.CutSuffix(session.Name(), ".jsonl")
			if !ok {
				continue
			}
			info, err := session.Info()
			if err != nil || info.ModTime().Before(cutoff) {
				continue
			}
			live, dir := roster.liveness(name)
			out[root] = append(out[root], domain.AgentSession{
				Identity:  agentlog.Identity{Harness: agentlog.HarnessClaudeCode, SessionID: name},
				Path:      root,
				LastWrite: info.ModTime(),
				Live:      live,
				Dir:       dir,
				ConfigDir: s.configDir,
				// Only Claude Code's transcripts carry a usage record. A Codex
				// session reports no context rather than a guessed one.
				ContextTokens: lastContextTokens(filepath.Join(s.projects, entry.Name(), session.Name())),
			})
		}
	}

	return nil
}

// matchEncodedRoot finds the deepest root whose encoding the directory name
// equals or begins.
func matchEncodedRoot(dirName string, roots, encoded []string) (string, bool) {
	for i, prefix := range encoded {
		if claudeproj.UnderEncoded(dirName, prefix) {
			return roots[i], true
		}
	}
	return "", false
}

// readCodex walks the Codex rollout transcripts.
//
// Codex records the working directory inside the file rather than in its name,
// so the path is read back exactly and matched as a path. Files outside the
// window are skipped on their modification time alone, which is what keeps
// this from opening hundreds of transcripts on every refresh.
func (s Source) readCodex(ctx context.Context, roots []string, cutoff time.Time, out map[string][]domain.AgentSession) error {
	locks := readCodexLocks(s.codexLocks)
	err := filepath.WalkDir(s.codexSessions, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			// An unreadable subdirectory is skipped rather than failing the
			// walk: the store is another program's and may be mid-write.
			return nil //nolint:nilerr // deliberate: one bad entry must not lose the rest
		}
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "rollout-") || !strings.HasSuffix(entry.Name(), ".jsonl") {
			return nil
		}

		info, err := entry.Info()
		if err != nil || info.ModTime().Before(cutoff) {
			return nil
		}

		cwd, id, ok := readCodexHeader(path)
		if !ok {
			return nil
		}
		root, ok := matchPathRoot(cwd, roots)
		if !ok {
			return nil
		}

		out[root] = append(out[root], domain.AgentSession{
			Identity:  agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: id},
			Path:      root,
			LastWrite: info.ModTime(),
			Live:      locks.liveness(id),
			Dir:       cwd,
		})
		return nil
	})

	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("agentsession: walk %s: %w", s.codexSessions, err)
	}
	return nil
}

// readCodexHeader pulls the working directory and session id out of a rollout
// transcript's head.
func readCodexHeader(path string) (cwd, id string, ok bool) {
	file, err := os.Open(path)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = file.Close() }()
	meta, ok := agentlog.ReadCodexMeta(file)
	return meta.Cwd, meta.ID, ok
}

// matchPathRoot finds the deepest root that contains path.
func matchPathRoot(path string, roots []string) (string, bool) {
	clean := filepath.Clean(path)
	for _, root := range roots {
		if clean == root || strings.HasPrefix(clean, root+string(filepath.Separator)) {
			return root, true
		}
	}
	return "", false
}

// longestFirst copies roots, cleaned and ordered by descending length, so the
// first match is always the deepest.
func longestFirst(roots []string) []string {
	out := make([]string, 0, len(roots))
	for _, root := range roots {
		if root != "" {
			out = append(out, filepath.Clean(root))
		}
	}
	// Insertion sort: a workspace has tens of worktrees, not thousands, and
	// this keeps the ordering obvious at the point it matters.
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && len(out[j]) > len(out[j-1]); j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

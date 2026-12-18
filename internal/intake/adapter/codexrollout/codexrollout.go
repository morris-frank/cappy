// Package codexrollout finds Codex rollouts and reads each into the
// normalised turns internal/platform/kernel/agentlog parses — the same form a
// Claude Code session is read into — and the session's own facts in
// schemas/agent-session-sidecar.schema.json. It reads and nothing else: it
// takes no custody, so the sidecar's contentHash and redaction are left for
// the custody path.
//
// A rollout lives under every Codex home the composition root resolves —
// CODEX_HOME, else ~/.codex — at sessions/YYYY/MM/DD/rollout-*.jsonl, or under
// archived_sessions/ once archived. Its format is agentlog's.
//
// state_5.sqlite's threads table, opened read-only, adds the title Codex gave
// the thread and fills a git field the rollout did not record, and never
// overrides one it did: the rollout is the session's own record. A database
// missing, locked or without the session's row is said in Session.Threads and
// costs the rollout nothing.
package codexrollout

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	// Pure Go, as the Telegram store's is; see go.mod.
	_ "modernc.org/sqlite"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// stateBusy is how long a read waits on a database Codex is writing before it
// says the database was locked.
const stateBusy = 250 * time.Millisecond

var (
	// ErrNoSessionMeta is a file with no session_meta record, so no session.
	ErrNoSessionMeta = errors.New("codexrollout: no session_meta record")
	// ErrNoThread is a threads table holding no row for the session.
	ErrNoThread = errors.New("codexrollout: no threads row")
)

// Found is one rollout under one Codex home.
type Found struct {
	ProfileDir string
	Path       string
}

// Session is one rollout read.
type Session struct {
	// Sidecar is the session's facts. ContentHash and Redaction are zero: they
	// describe bytes as held, and this package holds nothing.
	Sidecar agentsessionsidecar.AgentSessionSidecar
	Turns   []agentlog.Turn
	// Originator is session_meta's: which client ran Codex, e.g. "codex_exec"
	// or "Codex Desktop". The sidecar has no field for it.
	Originator string
	// Title is the threads table's, empty where it did not answer.
	Title string
	// Threads is why the threads table added nothing, nil where it answered.
	Threads  error
	Unparsed []agentlog.Unparsed
}

// Find lists every rollout under each Codex home, live and archived. A home
// without either directory holds none; one that could not be read is an
// error, because a home nothing consulted is not one that holds nothing.
func Find(homes []string) ([]Found, error) {
	var found []Found
	for _, home := range homes {
		for _, dir := range []string{"sessions", "archived_sessions"} {
			err := filepath.WalkDir(filepath.Join(home, dir), func(path string, d fs.DirEntry, err error) error {
				if err != nil {
					return err
				}
				if !d.IsDir() && strings.HasPrefix(d.Name(), "rollout-") && strings.HasSuffix(d.Name(), ".jsonl") {
					found = append(found, Found{ProfileDir: home, Path: path})
				}
				return nil
			})
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, fmt.Errorf("codexrollout: %w", err)
			}
		}
	}
	return found, nil
}

// Read reads one rollout and asks the threads table beside it for the rest.
func Read(ctx context.Context, f Found) (Session, error) {
	file, err := os.Open(f.Path)
	if err != nil {
		return Session{}, fmt.Errorf("codexrollout: %w", err)
	}
	defer func() { _ = file.Close() }()
	s, err := parse(f, file)
	if err != nil {
		return Session{}, err
	}
	var t thread
	if t, s.Threads = readThread(ctx, filepath.Join(f.ProfileDir, "state_5.sqlite"), s.Sidecar.SessionId); s.Threads == nil {
		s.Title = t.title
		t.fill(s.Sidecar.Capture.LocalFile)
	}
	return s, nil
}

// Parse reads a rollout's bytes already in hand — custody's redaction, or one
// redacted in place — as though they were at f.Path, and asks no threads
// table: what it answers is not in the bytes, so Title and Threads stay zero.
func Parse(f Found, jsonl []byte) (Session, error) {
	return parse(f, bytes.NewReader(jsonl))
}

func parse(f Found, from io.Reader) (Session, error) {
	r, err := agentlog.ParseCodex(f.Path, from)
	if err != nil {
		return Session{}, fmt.Errorf("codexrollout: %w", err)
	}
	if r.Meta == nil {
		return Session{}, fmt.Errorf("%w in %s", ErrNoSessionMeta, f.Path)
	}
	s := Session{Turns: r.Turns, Originator: r.Meta.Originator, Unparsed: r.Unparsed}
	s.Sidecar = sidecar(f, r, s.Turns)
	return s, nil
}

type thread struct {
	title                string
	commit, branch, from sql.NullString
}

func readThread(ctx context.Context, path, id string) (thread, error) {
	// Stat first, because a read-only open of a missing file says only that
	// it could not open it.
	if _, err := os.Stat(path); err != nil {
		return thread{}, fmt.Errorf("codexrollout: %w", err)
	}
	dsn := "file:" + path + fmt.Sprintf("?mode=ro&_pragma=busy_timeout(%d)", stateBusy.Milliseconds())
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return thread{}, fmt.Errorf("codexrollout: open %s: %w", path, err)
	}
	defer func() { _ = db.Close() }()
	var t thread
	err = db.QueryRowContext(ctx, `SELECT title, git_sha, git_branch, git_origin_url FROM threads WHERE id = ?`, id).
		Scan(&t.title, &t.commit, &t.branch, &t.from)
	if errors.Is(err, sql.ErrNoRows) {
		return thread{}, fmt.Errorf("%w for %s in %s", ErrNoThread, id, path)
	}
	if err != nil {
		return thread{}, fmt.Errorf("codexrollout: read %s: %w", path, err)
	}
	return t, nil
}

// fill sets each git field the rollout left empty and the row holds.
func (t thread) fill(s *agentsessionsidecar.LocalFile) {
	for _, f := range []struct {
		from sql.NullString
		to   func(*agentsessionsidecar.Git) **string
	}{
		{t.commit, func(g *agentsessionsidecar.Git) **string { return &g.Commit }},
		{t.branch, func(g *agentsessionsidecar.Git) **string { return &g.Branch }},
		{t.from, func(g *agentsessionsidecar.Git) **string { return &g.Origin }},
	} {
		if !f.from.Valid || f.from.String == "" {
			continue
		}
		if s.Git == nil {
			s.Git = &agentsessionsidecar.Git{}
		}
		if to := f.to(s.Git); *to == nil {
			v := f.from.String
			*to = &v
		}
	}
}

func sidecar(f Found, r agentlog.CodexFile, turns []agentlog.Turn) agentsessionsidecar.AgentSessionSidecar {
	m := r.Meta
	out := agentsessionsidecar.AgentSessionSidecar{
		SchemaVersion: 2,
		Harness:       agentsessionsidecar.AgentSessionSidecarHarnessCodex,
		SessionId:     m.ID,
		Capture: agentsessionsidecar.Capture{
			Source:         agentsessionsidecar.CaptureSourceLocalFile,
			HarnessVersion: m.CliVersion,
			StartedAt:      r.Earliest,
			EndedAt:        r.Latest,
			TurnCount:      len(turns),
			LocalFile:      &agentsessionsidecar.LocalFile{Cwd: m.Cwd, ProfileDir: f.ProfileDir},
		},
	}
	out.Capture.LocalFile.Client = client(*m)
	if g := m.Git; g != nil {
		git := &agentsessionsidecar.Git{}
		for _, f := range []struct {
			v  string
			to **string
		}{{g.CommitHash, &git.Commit}, {g.Branch, &git.Branch}, {g.RepositoryURL, &git.Origin}} {
			if f.v != "" {
				v := f.v
				*f.to = &v
			}
		}
		if *git != (agentsessionsidecar.Git{}) {
			out.Capture.LocalFile.Git = git
		}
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
	if said {
		out.Capture.Tokens.ReasoningTokens = &reasoning
	}
	return out
}

// client is what session_meta says about the client that started the thread,
// nil where it says nothing. A source is a string, or an object keyed
// subagent for a thread another thread spawned, which is all of it read: a
// shape neither is recorded as nothing rather than coerced into a string.
func client(m agentlog.CodexMeta) *agentsessionsidecar.Client {
	var c agentsessionsidecar.Client
	if m.Originator != "" {
		originator := m.Originator
		c.Originator = &originator
	}
	var source string
	var spawned map[string]json.RawMessage
	switch {
	case json.Unmarshal(m.Source, &source) == nil && source != "":
		c.Source = &source
	case json.Unmarshal(m.Source, &spawned) == nil && spawned["subagent"] != nil:
		subagent := true
		c.Subagent = &subagent
	}
	if c == (agentsessionsidecar.Client{}) {
		return nil
	}
	return &c
}

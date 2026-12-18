// Package localsession finds this machine's Claude Code and Codex session
// files, measures whether each has ended, and reads one for upload: cappy's,
// the desk that sends them to hosted custody. It links no intake/app, which
// the desk may not: redaction and custody are serve's, at upload.
//
// Liveness is read from each harness's own records under the profile the
// session was found in, and nothing here imports agentrun or workspace, which
// read the same records for questions of their own:
//
//   - Claude Code writes one JSON file per running session under
//     <profile>/sessions, naming its pid and sessionId, and removes it when
//     the process exits. An entry whose pid answers the null signal is
//     running; an entry whose pid does not, or no entry, is ended.
//   - Codex holds an flock on <home>/thread-writer-locks/<id>.lock while a
//     session writes and removes the file after (measured 2026-09-25 against
//     codex-cli 0.156.1). A held lock is running; an absent one, or a free
//     one a crashed writer left, is ended.
//
// A registry or lock directory that is absent or unreadable measures nothing,
// and a session nothing measured is not ended. A reused pid reads as running,
// which is the safe direction: it only ever delays a capture.
package localsession

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/adapter/claudesession"
	"github.com/morris-frank/cappy/internal/intake/adapter/codexrollout"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

const (
	claude = agentlog.HarnessClaudeCode
	codex  = agentlog.HarnessCodex

	// codexIDLen is a thread id's length at the end of a rollout's name,
	// rollout-<timestamp>-<uuid>.jsonl.
	codexIDLen = 36
)

// File is one agent session's file on this machine, found and stated but not
// yet read.
type File struct {
	Harness agentlog.Harness
	// ProfileDir is the CLAUDE_CONFIG_DIR or CODEX_HOME it was found under,
	// which is also where its harness says whether it is still running.
	ProfileDir string
	Path       string
	// ID is the harness's session id as the file's name states it.
	ID      string
	Size    int64
	ModTime time.Time
}

// Liveness is what was measured about whether a session's harness is done
// with it. Ended and Running are uploaded, a running one as it stands so far;
// one nothing could measure is neither, and waits.
type Liveness struct {
	Ended bool
	// Running is a harness measured still writing the session.
	Running bool
	// Reason says why a session is not uploaded, and is empty when Ended.
	Reason string
}

// ErrNotASession is a file its harness wrote that holds no conversation, so
// no session: skipped with its reason, never a failed pass.
var ErrNotASession = errors.New("not a session")

// Find lists every session file under each Claude profile and Codex home,
// with its size and modification time.
func Find(claudeProfiles, codexHomes []string) ([]File, error) {
	var files []File
	claudes, err := claudesession.Find(claudeProfiles)
	if err != nil {
		return nil, err
	}
	for _, f := range claudes {
		id := strings.TrimSuffix(filepath.Base(f.Path), ".jsonl")
		if files, err = appendStated(files, claude, f.ProfileDir, f.Path, id); err != nil {
			return nil, err
		}
	}
	codexes, err := codexrollout.Find(codexHomes)
	if err != nil {
		return nil, err
	}
	for _, f := range codexes {
		stem := strings.TrimSuffix(filepath.Base(f.Path), ".jsonl")
		id := stem[max(0, len(stem)-codexIDLen):]
		if files, err = appendStated(files, codex, f.ProfileDir, f.Path, id); err != nil {
			return nil, err
		}
	}
	return files, nil
}

func appendStated(files []File, harness agentlog.Harness, profile, path, id string) ([]File, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("localsession: %w", err)
	}
	return append(files, File{Harness: harness, ProfileDir: profile, Path: path, ID: id, Size: info.Size(), ModTime: info.ModTime()}), nil
}

// Probe measures sessions, reading each Claude profile's registry once.
type Probe struct {
	registries map[string]registry
}

// NewProbe returns a Probe that has read nothing yet.
func NewProbe() *Probe { return &Probe{registries: map[string]registry{}} }

// registry is one profile's running sessions by id; nil is one that could not
// be read, which measures nothing.
type registry map[string]int

// Liveness measures one session from its harness's own records.
func (l *Probe) Liveness(f File) Liveness {
	if f.Harness == codex {
		return codexLiveness(filepath.Join(f.ProfileDir, "thread-writer-locks"), f.ID)
	}
	dir := filepath.Join(f.ProfileDir, "sessions")
	r, read := l.registries[dir]
	if !read {
		r = readRegistry(dir)
		l.registries[dir] = r
	}
	switch pid, listed := r[f.ID]; {
	case r == nil:
		return Liveness{Reason: "unmeasured: Claude Code's session registry " + dir + " could not be read"}
	case listed && alive(pid):
		return Liveness{Running: true, Reason: fmt.Sprintf("running: Claude Code's registry names pid %d, which is alive", pid)}
	}
	return Liveness{Ended: true}
}

type registryEntry struct {
	PID       int    `json:"pid"`
	SessionID string `json:"sessionId"`
}

// readRegistry reads every entry it can; one malformed or mid-write file is
// skipped, since the directory belongs to another program.
func readRegistry(dir string) registry {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	r := registry{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		var entry registryEntry
		if err != nil || json.Unmarshal(body, &entry) != nil || entry.SessionID == "" {
			continue
		}
		r[entry.SessionID] = entry.PID
	}
	return r
}

// alive asks with the null signal, which disturbs nothing; EPERM is another
// user's process, and alive.
func alive(pid int) bool {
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

// codexLiveness probes a thread's lock with a shared, non-blocking flock,
// which conflicts with the writer's and is released at once.
func codexLiveness(dir, id string) Liveness {
	if _, err := os.ReadDir(dir); err != nil {
		return Liveness{Reason: "unmeasured: Codex's writer locks " + dir + " could not be read"}
	}
	lock, err := os.Open(filepath.Join(dir, id+".lock"))
	if errors.Is(err, os.ErrNotExist) {
		return Liveness{Ended: true}
	}
	if err != nil {
		return Liveness{Reason: "unmeasured: " + err.Error()}
	}
	defer func() { _ = lock.Close() }()
	switch err := syscall.Flock(int(lock.Fd()), syscall.LOCK_SH|syscall.LOCK_NB); {
	case err == nil:
		_ = syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		return Liveness{Ended: true}
	case errors.Is(err, syscall.EWOULDBLOCK):
		return Liveness{Running: true, Reason: "running: Codex holds its writer lock"}
	default:
		return Liveness{Reason: "unmeasured: " + err.Error()}
	}
}

// Sent is one session as a desk sends it: its bytes as written, the sidecar
// its harness's records state and the harness's own title, unredacted, since
// serve redacts at upload.
type Sent struct {
	Raw     []byte
	Sidecar agentsessionsidecar.AgentSessionSidecar
	Title   string
	// Running is a session read while its harness still writes it.
	Running bool
}

// Read reads one session for upload.
func Read(ctx context.Context, f File) (Sent, error) {
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		return Sent{}, fmt.Errorf("localsession: %w", err)
	}
	// A running harness may be midway through a line: what is sent ends at
	// the last whole one.
	sent := Sent{Raw: raw[:bytes.LastIndexByte(raw, '\n')+1]}
	if f.Harness == codex {
		var s codexrollout.Session
		s, err = codexrollout.Read(ctx, codexrollout.Found{ProfileDir: f.ProfileDir, Path: f.Path})
		sent.Sidecar, sent.Title = s.Sidecar, s.Title
	} else {
		var s claudesession.Session
		s, err = claudesession.Read(claudesession.Found{ProfileDir: f.ProfileDir, Path: f.Path})
		sent.Sidecar, sent.Title = s.Sidecar, s.Title
	}
	if errors.Is(err, claudesession.ErrNoConversation) || errors.Is(err, codexrollout.ErrNoSessionMeta) {
		return Sent{}, fmt.Errorf("%w: %w", ErrNotASession, err)
	}
	return sent, err
}

// UploadPath is serve's route for sessions, which reads the form NewUpload
// and NewUploads write.
const UploadPath = "/upload/session"

// OutcomesMediaType is what a desk sending NewUploads' batch accepts: serve
// answers 200 with one Outcome per session sent, in order, rather than one
// session's status.
const OutcomesMediaType = "application/json"

// Outcome is what serve did with one session of a batch: its status as the
// single-session route would answer it (201 held, 409 already held) and the
// reason for any other.
type Outcome struct {
	Status int    `json:"status"`
	Reason string `json:"reason,omitempty"`
}

// Outcomes is serve's answer to a batch. It is shorter than the batch when
// serve stopped reading the form, and the sessions it does not name were not
// held.
type Outcomes struct {
	Sessions []Outcome `json:"sessions"`
}

// NewUpload is s as UploadPath reads it against base, alone: form parts in
// order, sidecar, title, running (for a running session alone) and data, the
// bytes gzipped, since a session
// can outgrow the 32 MiB a Cloud Run request may carry. The sidecar is sent
// without its contentHash and redaction, which name bytes custody holds and
// only serve's redaction makes.
func NewUpload(ctx context.Context, base string, s Sent) (*http.Request, error) {
	return newUpload(ctx, base, []Sent{s})
}

// NewUploads is sessions as one request, each NewUpload's parts in
// turn, answered with Outcomes: the gateway bans an address that sends a
// request per session of a first push of thousands.
func NewUploads(ctx context.Context, base string, sessions []Sent) (*http.Request, error) {
	post, err := newUpload(ctx, base, sessions)
	if err != nil {
		return nil, err
	}
	post.Header.Set("Accept", OutcomesMediaType)
	return post, nil
}

func newUpload(ctx context.Context, base string, sessions []Sent) (*http.Request, error) {
	var body bytes.Buffer
	form := multipart.NewWriter(&body)
	for _, s := range sessions {
		if err := writeSession(form, s); err != nil {
			return nil, err
		}
	}
	if err := form.Close(); err != nil {
		return nil, err
	}
	post, err := http.NewRequestWithContext(ctx, http.MethodPost, base+UploadPath, &body)
	if err != nil {
		return nil, err
	}
	post.Header.Set("Content-Type", form.FormDataContentType())
	return post, nil
}

func writeSession(form *multipart.Writer, s Sent) error {
	described, err := unheld(s.Sidecar)
	if err != nil {
		return err
	}
	if err := form.WriteField("sidecar", string(described)); err != nil {
		return err
	}
	if err := form.WriteField("title", s.Title); err != nil {
		return err
	}
	if s.Running {
		if err := form.WriteField("running", "1"); err != nil {
			return err
		}
	}
	part, err := form.CreateFormFile("data", "session.jsonl.gz")
	if err != nil {
		return err
	}
	zipped := gzip.NewWriter(part)
	if _, err := zipped.Write(s.Raw); err != nil {
		return err
	}
	return zipped.Close()
}

// unheld is sidecar as JSON without the facts only custody states.
func unheld(sidecar agentsessionsidecar.AgentSessionSidecar) ([]byte, error) {
	encoded, err := json.Marshal(sidecar)
	if err != nil {
		return nil, err
	}
	var doc map[string]any
	if err := json.Unmarshal(encoded, &doc); err != nil {
		return nil, err
	}
	if capture, ok := doc["capture"].(map[string]any); ok {
		if local, ok := capture["localFile"].(map[string]any); ok {
			delete(local, "contentHash")
			delete(local, "redaction")
		}
	}
	return json.Marshal(doc)
}

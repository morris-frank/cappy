package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/claudeproj"
	"github.com/morris-frank/cappy/internal/platform/httpx"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	surfaceapi "github.com/morris-frank/cappy/internal/surface/api/app"
	workspaceapp "github.com/morris-frank/cappy/internal/workspace/app"
	workspacedomain "github.com/morris-frank/cappy/internal/workspace/domain"
)

// workerHost is where a desk reaches this machine over ssh: on GCE the
// instance, its zone and project, as `gcloud compute ssh` names them, read
// from the metadata server; anywhere else the hostname, zone and project
// empty.
type workerHost struct {
	Host, Zone, Project string
}

func hostOf(ctx context.Context, metadata string) (workerHost, error) {
	if !secrets.OnGCE(ctx, metadata) {
		name, err := os.Hostname()
		return workerHost{Host: name}, err
	}
	var h workerHost
	for _, read := range []struct {
		key  string
		into *string
	}{{"instance/name", &h.Host}, {"instance/zone", &h.Zone}, {"project/project-id", &h.Project}} {
		v, err := metadataValue(ctx, metadata, read.key)
		if err != nil {
			return workerHost{}, err
		}
		*read.into = v
	}
	// The zone is answered as projects/<number>/zones/<zone>.
	h.Zone = path.Base(h.Zone)
	return h, nil
}

func metadataValue(ctx context.Context, metadata, key string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimSuffix(metadata, "/")+"/computeMetadata/v1/"+key, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := httpx.New().Do(req)
	if err != nil {
		return "", fmt.Errorf("read the metadata server's %s: %w", key, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<10))
	if err != nil || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("read the metadata server's %s: %s %w", key, resp.Status, err)
	}
	return strings.TrimSpace(string(body)), nil
}

// Locate says where a session the worker's disk holds is reopened by hand:
// this machine, the session's directory and the harness's resume command,
// under the subscription its directory names. It starts nothing and records
// no run; the desk opens a pane there, and what runs is the dev's.
func (apiWorker) Locate(ctx context.Context, _ string, id string) (surfaceapi.Answer, error) {
	sessions, err := locatable(ctx)
	if err != nil {
		return surfaceapi.Answer{}, fmt.Errorf("%w: %w", surfaceapi.ErrUnavailable, err)
	}
	host, err := hostOf(ctx, secrets.MetadataURL)
	if err != nil {
		return surfaceapi.Answer{}, fmt.Errorf("%w: %w", surfaceapi.ErrUnavailable, err)
	}
	return locate(sessions, id, host)
}

// locatable is the workspace's sessions and those run in its root itself, as
// the overview is, which no repository's walk reaches; a session elsewhere
// under the root has no directory known to resume it in.
func locatable(ctx context.Context) ([]workspacedomain.AgentSession, error) {
	sessions, err := workspaceSessions(ctx)
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	root := workspaceapp.Root()
	found, err := agentSessions(home).Sessions(ctx, []string{root})
	if err != nil {
		return nil, err
	}
	for _, s := range found[root] {
		if _, err := os.Stat(filepath.Join(s.ConfigDir, "projects", claudeproj.Dir(root), s.SessionID+".jsonl")); err == nil {
			sessions = append(sessions, s)
		}
	}
	return sessions, nil
}

// locate is Locate over a reading: a session the reading does not hold is
// one the worker no longer knows, and one still running is refused, because
// resuming it is a second agent in one session.
func locate(sessions []workspacedomain.AgentSession, id string, host workerHost) (surfaceapi.Answer, error) {
	var session *workspacedomain.AgentSession
	for i := range sessions {
		if sessions[i].SessionID == id {
			session = &sessions[i]
			break
		}
	}
	switch {
	case session == nil:
		return surfaceapi.Answer{}, fmt.Errorf("%w: the worker knows no session %q", surfaceapi.ErrNotFound, id)
	case session.Live == workspacedomain.LivenessRunning:
		return surfaceapi.Answer{}, fmt.Errorf("%w: the session is still running on the worker, and resuming it would be a second agent", surfaceapi.ErrRefused)
	}
	dir := session.Dir
	if dir == "" {
		dir = session.Path
	}
	command := "codex resume " + shellQuote(id)
	if session.Harness != agentlog.HarnessCodex {
		command = "claude --resume " + shellQuote(id)
		if session.ConfigDir != "" {
			command = "CLAUDE_CONFIG_DIR=" + shellQuote(session.ConfigDir) + " " + command
		}
	}
	return surfaceapi.Answer{
		Summary: fmt.Sprintf("%s on %s", id, host.Host),
		Data: map[string]any{
			"host": host.Host, "zone": host.Zone, "project": host.Project,
			"dir": dir, "harness": session.Agent(), "command": command,
		},
	}, nil
}

// shellQuote is POSIX single quoting: the desk types the command into a
// shell on this machine.
func shellQuote(v string) string {
	return "'" + strings.ReplaceAll(v, "'", `'\''`) + "'"
}

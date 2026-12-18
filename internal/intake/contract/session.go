package contract

import (
	"encoding/json"
	"fmt"
	"maps"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionturn"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// AgentSessionSchemaVersion is the agent-session sidecar version this package
// writes and the only one it reads, for SchemaVersion's reason. Version 1,
// the local-file capture flattened, is no longer read: custody was checked
// for it before its decoder went.
const AgentSessionSchemaVersion = 2

// These mappings are lossless in both directions: a nil pointer, map or slice
// stays nil and an empty one stays empty, because the projection's bytes are
// compared to decide whether anything changed.

// ToAgentSessionSidecar maps one capture of a session to the sidecar written
// beside it.
func ToAgentSessionSidecar(s domain.SessionCapture) agentsessionsidecar.AgentSessionSidecar {
	c := s.Capture
	out := agentsessionsidecar.AgentSessionSidecar{
		SchemaVersion: AgentSessionSchemaVersion,
		Harness:       agentsessionsidecar.AgentSessionSidecarHarness(s.Harness),
		SessionId:     s.SessionID,
		Capture: agentsessionsidecar.Capture{
			Source:         agentsessionsidecar.CaptureSource(c.Source),
			HarnessVersion: c.HarnessVersion,
			StartedAt:      c.StartedAt,
			EndedAt:        c.EndedAt,
			TurnCount:      c.TurnCount,
			Tokens:         agentsessionsidecar.Usage(c.Tokens),
		},
	}
	if l := c.Local; l != nil {
		out.Capture.LocalFile = &agentsessionsidecar.LocalFile{
			Cwd:         l.Cwd,
			ProfileDir:  l.ProfileDir,
			ContentHash: l.ContentHash,
			Redaction: agentsessionsidecar.Redaction{
				Redactor: l.Redaction.Redactor,
				Version:  l.Redaction.Version,
				RuleSet:  l.Redaction.RuleSet,
				Findings: maps.Clone(l.Redaction.Findings),
			},
			Supersedes: l.Supersedes,
		}
		if l.Git != nil {
			out.Capture.LocalFile.Git = &agentsessionsidecar.Git{Branch: l.Git.Branch, Commit: l.Git.Commit, Origin: l.Git.Origin}
		}
		out.Capture.LocalFile.Client = toClient(l.Client)
	}
	return out
}

// FromAgentSessionSidecar maps a sidecar, read or freshly built, to one
// capture of a session. A capture without the session file its source names
// is refused: the schema's generator reads no conditional, so this is where
// it is held.
func FromAgentSessionSidecar(s agentsessionsidecar.AgentSessionSidecar) (domain.SessionCapture, error) {
	c := s.Capture
	out := domain.SessionCapture{
		Identity: agentlog.Identity{Harness: agentlog.Harness(s.Harness), SessionID: s.SessionId},
		Capture: domain.Capture{
			Source:         agentlog.CaptureSource(c.Source),
			HarnessVersion: c.HarnessVersion,
			StartedAt:      c.StartedAt,
			EndedAt:        c.EndedAt,
			TurnCount:      c.TurnCount,
			Tokens:         agentlog.Usage(c.Tokens),
		},
	}
	switch {
	case c.Source == agentsessionsidecar.CaptureSourceLocalFile && c.LocalFile != nil:
		out.Capture.Local = &domain.LocalFile{
			Cwd:         c.LocalFile.Cwd,
			ProfileDir:  c.LocalFile.ProfileDir,
			ContentHash: c.LocalFile.ContentHash,
			Redaction: domain.Redaction{
				Redactor: c.LocalFile.Redaction.Redactor,
				Version:  c.LocalFile.Redaction.Version,
				RuleSet:  c.LocalFile.Redaction.RuleSet,
				Findings: maps.Clone(c.LocalFile.Redaction.Findings),
			},
			Supersedes: c.LocalFile.Supersedes,
		}
		if g := c.LocalFile.Git; g != nil {
			out.Capture.Local.Git = &domain.Git{Branch: g.Branch, Commit: g.Commit, Origin: g.Origin}
		}
		out.Capture.Local.Client = fromClient(c.LocalFile.Client)
	default:
		return domain.SessionCapture{}, fmt.Errorf("agent-session sidecar %s: a %s capture holding localFile %t", s.SessionId, c.Source, c.LocalFile != nil)
	}
	return out, nil
}

// toClient is a client's sidecar form, each empty field absent.
func toClient(c *domain.Client) *agentsessionsidecar.Client {
	if c == nil {
		return nil
	}
	out := &agentsessionsidecar.Client{Entrypoint: nonEmpty(c.Entrypoint), Originator: nonEmpty(c.Originator), Source: nonEmpty(c.Source)}
	if c.Subagent {
		subagent := true
		out.Subagent = &subagent
	}
	return out
}

func fromClient(c *agentsessionsidecar.Client) *domain.Client {
	if c == nil {
		return nil
	}
	out := &domain.Client{Subagent: c.Subagent != nil && *c.Subagent}
	for _, f := range []struct {
		from *string
		to   *string
	}{{c.Entrypoint, &out.Entrypoint}, {c.Originator, &out.Originator}, {c.Source, &out.Source}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	return out
}

func nonEmpty(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// DecodeAgentSessionSidecar reads a sidecar of any version this package
// knows, and names a version it does not rather than misreading it.
func DecodeAgentSessionSidecar(data []byte) (domain.SessionCapture, error) {
	var version struct {
		SchemaVersion int `json:"schemaVersion"`
	}
	if err := json.Unmarshal(data, &version); err != nil {
		return domain.SessionCapture{}, fmt.Errorf("agent-session sidecar: %w", err)
	}
	switch version.SchemaVersion {
	case AgentSessionSchemaVersion:
		var v2 agentsessionsidecar.AgentSessionSidecar
		if err := json.Unmarshal(data, &v2); err != nil {
			return domain.SessionCapture{}, fmt.Errorf("agent-session sidecar: %w", err)
		}
		return FromAgentSessionSidecar(v2)
	default:
		return domain.SessionCapture{}, fmt.Errorf("agent-session sidecar: schemaVersion %d is not one this build reads", version.SchemaVersion)
	}
}

// ToAgentSessionTurns maps normalised turns to their interchange form.
func ToAgentSessionTurns(turns []agentlog.Turn) []agentsessionturn.AgentSessionTurn {
	if turns == nil {
		return nil
	}
	out := make([]agentsessionturn.AgentSessionTurn, len(turns))
	for i, t := range turns {
		out[i] = agentsessionturn.AgentSessionTurn{
			Capture:     agentsessionturn.AgentSessionTurnCapture(t.Capture),
			Role:        agentsessionturn.AgentSessionTurnRole(t.Role),
			Timestamp:   t.Timestamp,
			Text:        t.Text,
			Model:       t.Model,
			ToolCallId:  t.ToolCallID,
			ToolName:    t.ToolName,
			Truncated:   t.Truncated,
			MessageUuid: t.MessageUUID,
		}
		if t.ToolCalls != nil {
			out[i].ToolCalls = make([]agentsessionturn.ToolCall, len(t.ToolCalls))
			for j, c := range t.ToolCalls {
				out[i].ToolCalls[j] = agentsessionturn.ToolCall{Id: c.ID, Name: c.Name, Summary: c.Summary}
			}
		}
		if t.Usage != nil {
			u := agentsessionturn.Usage(*t.Usage)
			out[i].Usage = &u
		}
	}
	return out
}

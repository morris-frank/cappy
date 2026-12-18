package domain_test

import (
	"testing"

	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

func TestASessionsOriginIsWhatItsRecordsSayAndUnknownWhereNoneDoes(t *testing.T) {
	claude, codex := agentlog.HarnessClaudeCode, agentlog.HarnessCodex
	for _, c := range []struct {
		name     string
		harness  agentlog.Harness
		client   *domain.Client
		launched bool
		want     domain.SessionOrigin
	}{
		{"typed at Claude Code's terminal", claude, &domain.Client{Entrypoint: "cli"}, false, domain.SessionPerson},
		{"typed in Claude's desktop app", claude, &domain.Client{Entrypoint: "claude-desktop"}, false, domain.SessionPerson},
		{"typed in Codex's desktop app", codex, &domain.Client{Source: "vscode", Originator: "Codex Desktop"}, false, domain.SessionPerson},
		{"a cappy launch", claude, &domain.Client{Entrypoint: "sdk-cli"}, true, domain.SessionCappy},
		{"a cappy launch of codex exec", codex, &domain.Client{Source: "exec", Originator: "codex_exec"}, true, domain.SessionCappy},
		{"a run log entry outranks a terminal", claude, &domain.Client{Entrypoint: "cli"}, true, domain.SessionCappy},
		{"a thread codex spawned", codex, &domain.Client{Subagent: true}, false, domain.SessionSubagent},
		{"a subagent mark outranks a run", codex, &domain.Client{Subagent: true}, true, domain.SessionSubagent},
		{"the SDK no run names", claude, &domain.Client{Entrypoint: "sdk-cli"}, false, domain.SessionOriginUnknown},
		{"codex exec no run names", codex, &domain.Client{Source: "exec"}, false, domain.SessionOriginUnknown},
		{"a capture held before its client was", claude, nil, false, domain.SessionOriginUnknown},
		{"another harness's word for a terminal", codex, &domain.Client{Entrypoint: "cli"}, false, domain.SessionOriginUnknown},
	} {
		if got := domain.OriginOf(c.harness, c.client, c.launched); got != c.want {
			t.Errorf("%s: Origin = %s, want %s", c.name, got, c.want)
		}
	}
}

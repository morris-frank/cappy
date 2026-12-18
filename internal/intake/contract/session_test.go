package contract_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/gen/contract/agentsessionsidecar"
	"github.com/morris-frank/cappy/internal/intake/contract"
	"github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

func agentSessionFixtures(t *testing.T, pattern string) []string {
	t.Helper()
	paths, err := filepath.Glob(filepath.Join("..", "..", "..", "testdata", "agentsession", pattern))
	if err != nil || len(paths) == 0 {
		t.Fatalf("glob %s: %v, %d fixtures", pattern, err, len(paths))
	}
	return paths
}

func marshal(t *testing.T, v any) []byte {
	t.Helper()
	out, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return out
}

// A sidecar mapped into the domain and back is the same bytes, since the
// session projection decides whether it changed by comparing them.
func TestAgentSessionSidecarRoundTrip(t *testing.T) {
	for _, path := range agentSessionFixtures(t, "*/sidecar.json") {
		rel, _ := filepath.Rel(filepath.Join("..", "..", "..", "testdata", "agentsession"), path)
		t.Run(rel, func(t *testing.T) {
			data, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			var sidecar agentsessionsidecar.AgentSessionSidecar
			if err := json.Unmarshal(data, &sidecar); err != nil {
				t.Fatalf("decode: %v", err)
			}

			session, err := contract.FromAgentSessionSidecar(sidecar)
			if err != nil {
				t.Fatal(err)
			}
			if session.SessionID != sidecar.SessionId || string(session.Harness) != string(sidecar.Harness) || string(session.Capture.Source) != string(sidecar.Capture.Source) {
				t.Fatalf("FromAgentSessionSidecar() = %+v, lost the sidecar's identity", session)
			}
			if (session.Capture.Local == nil) != (sidecar.Capture.LocalFile == nil) {
				t.Fatalf("FromAgentSessionSidecar() = %+v, lost the capture's provenance", session)
			}
			// app.SessionRow serialises the domain Usage directly.
			if got, want := marshal(t, session.Capture.Tokens), marshal(t, sidecar.Capture.Tokens); !bytes.Equal(got, want) {
				t.Fatalf("domain Usage JSON = %s, want %s", got, want)
			}
			if got, want := marshal(t, contract.ToAgentSessionSidecar(session)), marshal(t, sidecar); !bytes.Equal(got, want) {
				t.Fatalf("round trip = %s, want %s", got, want)
			}
			decoded, err := contract.DecodeAgentSessionSidecar(data)
			if err != nil || !reflect.DeepEqual(decoded, session) {
				t.Fatalf("DecodeAgentSessionSidecar() = %+v, %v; want %+v", decoded, err, session)
			}
		})
	}
}

// Version 1 is among them: its decoder went once custody held none.
func TestASidecarThisBuildCannotReadIsSaidNotMisread(t *testing.T) {
	for _, version := range []int{1, 3} {
		data := fmt.Sprintf(`{"schemaVersion":%d}`, version)
		if _, err := contract.DecodeAgentSessionSidecar([]byte(data)); err == nil || !strings.Contains(err.Error(), fmt.Sprintf("schemaVersion %d", version)) {
			t.Fatalf("%s: err = %v, want the unknown version named", data, err)
		}
	}
}

// The schema's generator reads no conditional, so the mapping is where a
// capture's provenance is held to the source it names. otel-telemetry is a
// source a held capture may still name, and none this build reads.
func TestACaptureWhoseProvenanceIsNotItsSourcesIsRefused(t *testing.T) {
	local := &agentsessionsidecar.LocalFile{Cwd: "/w", ProfileDir: "/p", ContentHash: "sha256:" + strings.Repeat("0", 64)}
	for _, c := range []agentsessionsidecar.Capture{
		{Source: agentsessionsidecar.CaptureSourceLocalFile},
		{Source: agentsessionsidecar.CaptureSource("otel-telemetry"), LocalFile: local},
	} {
		if got, err := contract.FromAgentSessionSidecar(agentsessionsidecar.AgentSessionSidecar{SchemaVersion: 2, SessionId: "s", Capture: c}); err == nil {
			t.Errorf("a %s capture with localFile %t mapped to %+v", c.Source, c.LocalFile != nil, got)
		}
	}
}

// Nil and empty stay apart: a nil findings map is JSON null, an empty one {}.
func TestAgentSessionSidecarKeepsNilApartFromEmpty(t *testing.T) {
	for _, findings := range []agentsessionsidecar.RedactionFindings{nil, {}} {
		sidecar := agentsessionsidecar.AgentSessionSidecar{SchemaVersion: 2, Capture: agentsessionsidecar.Capture{
			Source:    agentsessionsidecar.CaptureSourceLocalFile,
			LocalFile: &agentsessionsidecar.LocalFile{Redaction: agentsessionsidecar.Redaction{Findings: findings}},
		}}
		session, err := contract.FromAgentSessionSidecar(sidecar)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := marshal(t, contract.ToAgentSessionSidecar(session)), marshal(t, sidecar); !bytes.Equal(got, want) {
			t.Fatalf("round trip = %s, want %s", got, want)
		}
	}
	if got := contract.ToAgentSessionTurns(nil); got != nil {
		t.Fatalf("nil turns = %#v, want nil", got)
	}
	if got := contract.ToAgentSessionTurns([]agentlog.Turn{}); got == nil || len(got) != 0 {
		t.Fatalf("empty turns = %#v, want empty", got)
	}
}

// A session file's client round-trips field by field, and a capture held
// before the field existed reads as no client — unknown — never an empty one.
func TestASessionsClientRoundTripsAndItsAbsenceStaysAbsent(t *testing.T) {
	for _, client := range []*domain.Client{
		nil,
		{Entrypoint: "cli"},
		{Originator: "codex_exec", Source: "exec"},
		{Originator: "codex_exec", Subagent: true},
	} {
		capture := domain.SessionCapture{
			Identity: agentlog.Identity{Harness: agentlog.HarnessCodex, SessionID: "s"},
			Capture: domain.Capture{Source: agentlog.CaptureLocalFile, HarnessVersion: "1", Local: &domain.LocalFile{
				Cwd: "/w", ProfileDir: "/p", ContentHash: "sha256:" + strings.Repeat("0", 64),
				Redaction: domain.Redaction{Redactor: "r", Version: "1", RuleSet: "x"}, Client: client,
			}},
		}
		sidecar := contract.ToAgentSessionSidecar(capture)
		decoded, err := contract.DecodeAgentSessionSidecar(marshal(t, sidecar))
		if err != nil {
			t.Fatal(err)
		}
		if got := decoded.Capture.Local.Client; !reflect.DeepEqual(got, client) {
			t.Errorf("client %+v round-trips to %+v", client, got)
		}
		if client != nil && !client.Subagent && strings.Contains(string(marshal(t, sidecar)), "subagent") {
			t.Errorf("client %+v writes subagent: never false, only absent", client)
		}
	}
}

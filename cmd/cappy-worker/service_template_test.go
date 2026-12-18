package main

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/datadir"
	workloopdomain "github.com/morris-frank/cappy/internal/workloop/domain"
)

// Every path from a host to a running daemon has to say where cappy's data
// lives, and none of them did. datadir.Root reads exactly one variable, and .env.example — the only mechanism the launchd and
// systemd paths have, since both templates pass nothing but PATH and let `mise
// exec` load .env — named neither.
//
// The failure is silent, which is why it needs a test rather than a comment.
// Nothing exits non-zero and nothing warns: cappy resolves a fresh, empty root
// under ~/.local/share/mario, comes up healthy, and answers from an empty queue
// with no saved tasks and no update offset while the populated volume sits
// unopened beside it. A deployment defect that looks exactly like a working
// deployment is not one an operator finds by watching the logs.
func TestEveryDeploymentPathNamesTheDataRoot(t *testing.T) {
	for _, path := range []string{
		// Not a template but the mechanism the supervised paths use, and the
		// file whose own first line says to name each variable with its consumer.
		".env.example",
	} {
		if !strings.Contains(readFile(t, filepath.Join("../..", path)), datadir.EnvRoot) {
			t.Errorf("%s never names %s, so the daemon it starts resolves a fresh empty root and leaves the volume unread", path, datadir.EnvRoot)
		}
	}
}

// The deploy writes an empty LOOP-DENY.md at the worker's workspace root only
// where none is, so a saved task can start there; one already there,
// unreadable included, is left for the launch to read or refuse.
func TestTheWorkerDeployWritesLoopDenyOnlyWhereNoneIs(t *testing.T) {
	deploy := readFile(t, "../../scripts/deploy.sh")
	want := `[ -e "$root/` + workloopdomain.DenyFile + `" ] || { : >"$root/` + workloopdomain.DenyFile + `";`
	if !strings.Contains(deploy, want) {
		t.Errorf("scripts/deploy.sh does not write an empty %s where none is: want %s", workloopdomain.DenyFile, want)
	}
}

// The deploy refuses before it does anything when any identifier of the tenant
// is unset, naming it; run with every other one set to a fake value.
func TestTheDeployRefusesAnUnsetTenantVariableByName(t *testing.T) {
	env := map[string]string{
		"RELEASE_GCP_PROJECT":       "example-project",
		"ENTRA_TENANT":              "00000000-0000-0000-0000-000000000000",
		"ENTRA_AUDIENCE":            "11111111-1111-1111-1111-111111111111",
		"HOSTED_CORPUS_URL":         "https://corpus.example.com",
		"DEPLOY_GCP_REGION":         "example-region1",
		"DEPLOY_JOB":                "example-job",
		"DEPLOY_IMAGE":              "example-region1-docker.pkg.dev/example-project/mario/mario",
		"DEPLOY_CORPUS_BUCKET":      "example-bucket",
		"DEPLOY_IAP_WORKFORCE_POOL": "locations/global/workforcePools/example-pool",
		"DEPLOY_IAP_AUDIENCE":       "/projects/1/global/backendServices/2",
	}
	script, err := filepath.Abs("../../scripts/deploy.sh")
	if err != nil {
		t.Fatal(err)
	}
	deploy := readFile(t, script)
	for name := range env {
		if !strings.Contains(deploy, "#   "+name) && !strings.Contains(deploy, ", "+name+" ") {
			t.Errorf("scripts/deploy.sh's header does not list %s", name)
		}
		t.Run(name, func(t *testing.T) {
			// Not in the checkout's directory, so a deploy that did not refuse
			// would find no repository rather than build one.
			cmd := exec.CommandContext(t.Context(), "bash", script)
			cmd.Dir = t.TempDir()
			cmd.Env = []string{"PATH=/usr/bin:/bin"}
			for other, value := range env {
				if other != name {
					cmd.Env = append(cmd.Env, other+"="+value)
				}
			}
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if !errors.As(err, &exit) || exit.ExitCode() != 4 {
				t.Fatalf("deploy.sh without %s: %v, want exit 4\n%s", name, err, out)
			}
			if want := "deploy: " + name + " is unset"; strings.TrimSpace(string(out)) != want+"; scripts/deploy.sh's header says what it names" {
				t.Errorf("deploy.sh without %s said %q, want %q alone", name, out, want)
			}
		})
	}
}

func readFile(t *testing.T, name string) string {
	t.Helper()

	body, err := os.ReadFile(filepath.Clean(name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(body)
}

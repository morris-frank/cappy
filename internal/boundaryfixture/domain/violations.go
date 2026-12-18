//go:build lintfixture

// Each import below must be reported by the depguard `domain` rule. If any of
// them stops being reported, `scripts/lint-boundaries.sh` fails — which is the
// point: it is the only thing standing between a dependency-law rule and the
// silent no-op D-01 turned out to be. The shared kernel is the one platform
// import a domain may make, and lint-boundaries.sh fails if it is reported.
package domain

import (
	"net/http"
	"os"
	"os/exec"

	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/gen/contract/runenvelope"
	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

var (
	_ = banner.Line               // domain must not import platform code
	_ = agentlog.Identity{}       // save the shared kernel, which it may
	_ = runenvelope.RunEnvelope{} // domain must not import generated interchange types
	_ = lipgloss.NewStyle         // domain must not depend on the terminal UI
	_ = http.DefaultClient        // domain must stay independent of networks
	_ = os.Open                   // domain must stay independent of filesystems
	_ = exec.Command              // domain must stay independent of deployment runtimes
)

//go:build lintfixture

// Each import below must be reported by the depguard `kernel` rule. The
// kernel's own sibling is imported too, and must not be.
package boundaryfixture

import (
	"os"

	"github.com/morris-frank/cappy/internal/platform/banner"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

var (
	_ = os.Open               // a kernel is handed bytes; it never opens a file
	_ = banner.Line           // a kernel leans on no other platform package
	_ = agentlog.HarnessCodex // a kernel package may use another
)

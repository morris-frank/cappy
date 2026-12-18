package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	launchpadapp "github.com/morris-frank/cappy/internal/launchpad/app"
	"github.com/morris-frank/cappy/internal/platform/config"
)

// deskQuotaStatus is a board row's quota reading, for the tests that serve one.
var deskQuotaStatus = launchpadapp.QuotaStatus{
	Subscriptions: []launchpadapp.SubscriptionReading{
		{
			Name: "max", Measured: true,
			FiveHour: launchpadapp.WindowReading{Known: true, Remaining: 0.7},
			SevenDay: launchpadapp.WindowReading{Known: true, Remaining: 0.05},
		},
		{
			Name: "pro", Measured: true, Spent: true,
			FiveHour: launchpadapp.WindowReading{Known: true},
		},
	},
	Burn: launchpadapp.BurnReading{Known: true, LastFiveHours: 100, MedianFiveHours: 100, Ratio: 1},
}

// [focus] splits per harness: a strategy name reaches the desktop adapter, and
// anything else is the operator's template, which the desk runs itself.
func TestFocusConfigRoutesEachHarnessToItsTarget(t *testing.T) {
	var ran []string
	routes := focusRoutes(config.Focus{Claude: "terminal", Codex: "echo %i"}, func(_ context.Context, name string, args ...string) ([]byte, error) {
		ran = append(ran, name+" "+strings.Join(args, " "))
		return nil, nil
	})

	if _, ok := routes.templates["codex"].(focusCommand); !ok {
		t.Errorf("codex's template is %v, want the operator's command", routes.templates["codex"])
	}
	if _, ok := routes.templates["claude"]; ok {
		t.Error("a strategy name was taken for a template")
	}
	if runtime.GOOS != "darwin" {
		return
	}
	if err := routes.Focus(context.Background(), launchpadapp.Session{Tool: "claude", ID: "abc", Dir: "/w/repo", Ended: true}); err != nil {
		t.Fatalf("claude: %v", err)
	}
	if len(ran) != 1 || !strings.Contains(ran[0], `"Terminal"`) {
		t.Errorf("claude ran %q, want Terminal.app", ran)
	}
}

// CAPPY_LAUNCHPAD_FOCUS still wins over config.toml, and a config.toml that
// will not parse is said on the press rather than defaulted past.
func TestTheFocusVariableWinsAndABrokenConfigIsSaid(t *testing.T) {
	data := t.TempDir()
	t.Setenv("CAPPY_DATA_DIR", data)
	if err := os.WriteFile(filepath.Join(data, config.FileName), []byte("[focus\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(envFocus, "true")
	if _, ok := focusAction().(focusCommand); !ok {
		t.Error("the variable did not win over config.toml")
	}

	t.Setenv(envFocus, "")
	if err := focusAction().Focus(context.Background(), launchpadapp.Session{Tool: "claude"}); err == nil {
		t.Error("a config.toml that does not parse was defaulted past")
	}
}

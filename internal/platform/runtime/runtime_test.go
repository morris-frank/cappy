package runtime

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// Detect is the whole of the deployment-shape decision, so its table is the
// specification: an explicit profile wins, an unqualified bucket is a Job, and
// everything else is the interactive default.
func TestDetect(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile string // CAPPY_PROFILE, "" for unset
		bucket  string // CAPPY_GCS_BUCKET, "" for unset
		want    Profile
	}{
		{"nothing set is a workstation", "", "", Workstation},
		{"a bucket alone is a job", "", "example-project", Job},
		{"an explicit daemon has no other signal", "daemon", "", Daemon},
		{"an explicit job", "job", "", Job},
		{"an explicit workstation", "workstation", "", Workstation},
		{"an explicit profile wins over a bucket", "daemon", "example-project", Daemon},
		{"an explicit workstation wins over a bucket", "workstation", "example-project", Workstation},
		{"an unrecognised profile falls back to inference", "laptop", "example-project", Job},
		{"an unrecognised profile with no bucket is a workstation", "laptop", "", Workstation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(EnvProfile, tc.profile)
			t.Setenv(EnvBucket, tc.bucket)

			if got := Detect(); got != tc.want {
				t.Errorf("Detect() = %v, want %v", got, tc.want)
			}
		})
	}
}

// String and Detect are inverses over the three named tokens: what a profile
// prints is what EnvProfile accepts to reach it again.
func TestStringRoundTripsThroughDetect(t *testing.T) {
	for _, p := range []Profile{Workstation, Daemon, Job} {
		t.Run(p.String(), func(t *testing.T) {
			t.Setenv(EnvProfile, p.String())
			t.Setenv(EnvBucket, "")

			if got := Detect(); got != p {
				t.Errorf("Detect(%q) = %v, want %v", p.String(), got, p)
			}
		})
	}
}

// A workstation's routine logs stay off the human's stream; a hosted profile's
// go to the machine as one structured record per line. The empty-stderr
// contract of a plain CLI invocation depends on the first half.
func TestNewLoggerLevelByProfile(t *testing.T) {
	var human bytes.Buffer
	NewLogger(&human, Workstation).Info("routine")
	if human.Len() != 0 {
		t.Errorf("a workstation wrote an Info line to stderr: %q", human.String())
	}

	NewLogger(&human, Workstation).Warn("attention")
	if human.Len() == 0 {
		t.Error("a workstation dropped a Warn line a human should see")
	}

	for _, p := range []Profile{Daemon, Job} {
		t.Run(p.String(), func(t *testing.T) {
			var machine bytes.Buffer
			NewLogger(&machine, p).Info("started", "profile", p.String())

			var record map[string]any
			if err := json.Unmarshal(machine.Bytes(), &record); err != nil {
				t.Fatalf("%v profile did not log one JSON record: %v (%q)", p, err, machine.String())
			}
			if record["profile"] != p.String() {
				t.Errorf("record profile = %v, want %q", record["profile"], p.String())
			}
		})
	}
}

// Cloud Logging reads a record's level from a top-level "severity" in its own
// words, and a record without one is DEFAULT, which no alert on errors selects.
func TestAHostedRecordCarriesItsCloudLoggingSeverity(t *testing.T) {
	for level, want := range map[slog.Level]string{
		slog.LevelDebug - 4: "DEBUG",
		slog.LevelInfo:      "INFO",
		slog.LevelInfo + 2:  "INFO",
		slog.LevelWarn:      "WARNING",
		slog.LevelError:     "ERROR",
		slog.LevelError + 4: "ERROR",
	} {
		var machine bytes.Buffer
		logger := slog.New(slog.NewJSONHandler(&machine, &slog.HandlerOptions{Level: slog.LevelDebug - 4, ReplaceAttr: severity}))
		logger.WithGroup("g").Log(t.Context(), level, "line", "level", "nested")

		var record map[string]any
		if err := json.Unmarshal(machine.Bytes(), &record); err != nil {
			t.Fatalf("not one JSON record: %v (%q)", err, machine.String())
		}
		if record["severity"] != want {
			t.Errorf("%v: severity = %v, want %q", level, record["severity"], want)
		}
		if _, ok := record["level"]; ok {
			t.Errorf("%v: slog's own level is still top-level: %q", level, machine.String())
		}
		if group, _ := record["g"].(map[string]any); group["level"] != "nested" {
			t.Errorf("%v: a grouped attribute named level was rewritten: %q", level, machine.String())
		}
	}
	var job bytes.Buffer
	newLogger(&job, Job, false).Error("lost")
	if !strings.Contains(job.String(), `"severity":"ERROR"`) {
		t.Errorf("a Job's error line carries no severity: %q", job.String())
	}
}

// Nobody watching is the machine's stream under every hosted profile: no
// escape sequence reaches it, and each line is still one JSON record.
func TestANonTerminalGetsNoANSIAndStillParsesAsJSON(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	for _, p := range []Profile{Daemon, Job} {
		t.Run(p.String(), func(t *testing.T) {
			var machine bytes.Buffer
			newLogger(&machine, p, false).Warn("throttled", "account", "a@b")

			if strings.Contains(machine.String(), "\x1b[") {
				t.Errorf("a non-terminal received ANSI: %q", machine.String())
			}
			var record map[string]any
			if err := json.Unmarshal(machine.Bytes(), &record); err != nil {
				t.Fatalf("not one JSON record: %v (%q)", err, machine.String())
			}
		})
	}
}

// A daemon somebody started in a terminal is being watched, so it gets theme's
// render — and keeps the Daemon's Info threshold while it does.
func TestATerminalUnderDaemonReceivesTheThemedRender(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	t.Setenv("NO_COLOR", "")
	var human bytes.Buffer
	newLogger(&human, Daemon, true).Info("cappy-worker starting", "profile", "daemon")

	got := human.String()
	if json.Valid(human.Bytes()) || strings.Contains(got, "level=") {
		t.Errorf("a terminal received a machine record: %q", got)
	}
	if !strings.Contains(got, "\x1b[") {
		t.Errorf("a terminal received no styling: %q", got)
	}
	plain := ansi.Strip(got)
	for _, want := range []string{"INFO", "cappy-worker starting", "profile=daemon"} {
		if !strings.Contains(plain, want) {
			t.Errorf("themed line %q is missing %q", plain, want)
		}
	}

	var quiet bytes.Buffer
	newLogger(&quiet, Workstation, true).Info("routine")
	if quiet.Len() != 0 {
		t.Errorf("a workstation terminal lost its Warn threshold: %q", quiet.String())
	}
}

// The render goes through theme's writer, which is what honours NO_COLOR and
// strips styling for a destination that cannot show it; a handler that wrote
// lipgloss's output straight to w would leave its escapes in this buffer.
func TestTheThemedRenderIsWrittenThroughThemesWriter(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	var human bytes.Buffer
	newLogger(&human, Daemon, true).Info("cappy-worker starting")
	if human.Len() == 0 || strings.Contains(human.String(), "\x1b[") {
		t.Errorf("the themed line bypassed theme's writer: %q", human.String())
	}
}

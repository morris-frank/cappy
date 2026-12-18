package cli

import (
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/runtime"
)

func TestProfileForPrefersTheEnvironmentOverACommandsDeclaration(t *testing.T) {
	daemonCmd := &cobra.Command{
		Use:         "daemonish",
		Annotations: map[string]string{ProfileAnnotation: runtime.Daemon.String()},
	}
	plainCmd := &cobra.Command{Use: "plain"}

	for _, tc := range []struct {
		name    string
		cmd     *cobra.Command
		profile string // CAPPY_PROFILE, "" for unset
		bucket  string // CAPPY_GCS_BUCKET, "" for unset
		want    runtime.Profile
	}{
		{"a declaring command with nothing set", daemonCmd, "", "", runtime.Daemon},
		{"an explicit profile wins over the declaration", daemonCmd, "workstation", "", runtime.Workstation},
		// The one that would otherwise be wrong: the worker runs the daemon
		// and may also name a bucket, and Detect reads a bucket as a one-shot
		// job. A long-lived process is not a job.
		{"a bucket does not outrank the declaration", daemonCmd, "", "some-bucket", runtime.Daemon},
		{"an unrecognised profile falls back to the declaration", daemonCmd, "nonsense", "", runtime.Daemon},
		{"a command that declares nothing is detected", plainCmd, "", "", runtime.Workstation},
		{"a command that declares nothing still sees a bucket", plainCmd, "", "some-bucket", runtime.Job},
		{"no command at all is detected", nil, "", "", runtime.Workstation},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(runtime.EnvProfile, tc.profile)
			t.Setenv(runtime.EnvBucket, tc.bucket)

			if got := ProfileFor(tc.cmd); got != tc.want {
				t.Errorf("ProfileFor() = %v, want %v", got, tc.want)
			}
		})
	}
}

package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// ProfileAnnotation is how a command declares the deployment profile it runs
// under. Cobra annotations are the one place a command can carry a fact about
// itself that the composition root reads before dispatching to it, which is
// what this needs to be: the logger is installed before Execute, and by then
// the only thing known about the invocation is which command it named.
const ProfileAnnotation = "mario.profile"

// ProfileFor resolves the profile an invocation of cmd runs under: what the
// environment says, and failing that what the command itself declares.
//
// The declaration exists for the long-lived commands. runtime.Daemon has no
// filesystem or bucket signal to detect it by — CAPPY_PROFILE is its only
// producer — so a daemon on a host that forgot to set it would log Warn-level
// human output into a journal, which is the one place a human is definitely
// not reading. A long-lived process is a daemon whether or not the unit file
// says so.
//
// An explicit CAPPY_PROFILE still wins, including over the declaration: an
// operator who runs the daemon in the foreground to watch it can ask for
// workstation output and get it. A named bucket does not — the annotation is
// checked before Detect's bucket fallback, so a daemon on a host that also
// names a bucket stays a daemon rather than reporting itself a one-shot job.
// A command that declares nothing is runtime.Detect's.
func ProfileFor(cmd *cobra.Command) runtime.Profile {
	if _, named := runtime.Parse(os.Getenv(runtime.EnvProfile)); !named && cmd != nil {
		if declared, ok := runtime.Parse(cmd.Annotations[ProfileAnnotation]); ok {
			return declared
		}
	}
	return runtime.Detect()
}

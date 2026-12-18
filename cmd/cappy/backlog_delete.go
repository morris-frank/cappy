package main

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// newBacklogDeleteCmd forgets one saved task, by the id `backlog list`
// prints, on the worker's backlog-delete row. It asks nothing first: the
// worker refuses a task anything acted on, and that refusal is the error.
func newBacklogDeleteCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "backlog-delete")
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		w, err := newWorker(os.Getenv)
		if err != nil {
			return err
		}
		a, err := w.write(cmd.Context(), "backlog-delete", args[0])
		if err != nil {
			return err
		}
		cli.Writef(cmd.OutOrStdout(), "%s\n", a.Summary)
		return nil
	}
	return cmd
}

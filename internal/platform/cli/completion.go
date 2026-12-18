package cli

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

// installCompletion adds `completion zsh install` under Cobra's own completion
// command: the script written to ~/.zfunc/_<binary>, the directory a zshrc puts
// on fpath, so every binary installs its completion the one way.
func installCompletion(root *cobra.Command, args []string) {
	root.InitDefaultCompletionCmd(args...)
	zsh, _, err := root.Find([]string{"completion", "zsh"})
	if err != nil || zsh.Name() != "zsh" {
		return
	}
	zsh.AddCommand(&cobra.Command{
		Use:   "install",
		Short: "Write the zsh completion script to ~/.zfunc/_" + root.Name(),
		Args:  NoArgs(),
		RunE: func(cmd *cobra.Command, _ []string) error {
			home, err := os.UserHomeDir()
			if err != nil {
				return err
			}
			var script bytes.Buffer
			if err := root.GenZshCompletion(&script); err != nil {
				return err
			}
			dir := filepath.Join(home, ".zfunc")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return err
			}
			path := filepath.Join(dir, "_"+root.Name())
			if err := atomicfile.Replace(path, script.Bytes(), 0o644); err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
			return err
		},
	})
}

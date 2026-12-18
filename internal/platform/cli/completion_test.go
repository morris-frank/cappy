package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

// `completion zsh install` writes the binary's script where the zshrc's fpath
// looks, and a second install replaces the first.
func TestCompletionZshInstallWritesToZfunc(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	for range 2 {
		root := &cobra.Command{Use: "cappy-worker"}
		root.AddCommand(&cobra.Command{Use: "runs", Run: func(*cobra.Command, []string) {}})
		var stdout, stderr bytes.Buffer
		if code := Run(context.Background(), testBinary(root), []string{"completion", "zsh", "install"}, &stdout, &stderr); code != ExitOK {
			t.Fatalf("Run() = %d; stderr = %s", code, stderr.String())
		}
	}
	got, err := os.ReadFile(filepath.Join(home, ".zfunc", "_cappy-worker"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(got), "#compdef cappy-worker") {
		t.Errorf("_cappy-worker starts %q, want a zsh completion script", got[:min(len(got), 40)])
	}
}

package cli

import (
	"bytes"
	"io"
	"os"
	"testing"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

func appearanceTree(stdout io.Writer) *cobra.Command {
	leaf := &cobra.Command{Use: "show", Short: "show"}
	leaf.RunE = func(cmd *cobra.Command, _ []string) error {
		if theme.AppearanceFrom(cmd.Context()).Variant == theme.Light {
			_, err := io.WriteString(cmd.OutOrStdout(), "light")
			return err
		}
		_, err := io.WriteString(cmd.OutOrStdout(), "dark")
		return err
	}
	root := &cobra.Command{Use: "cappy-worker"}
	root.SilenceErrors, root.SilenceUsage = true, true
	root.AddCommand(leaf)
	root.SetOut(stdout)
	return root
}

// TestCappyThemeReachesEveryCommandOnTheContext: resolved once by Run and
// carried as --no-glyphs is.
func TestCappyThemeReachesEveryCommandOnTheContext(t *testing.T) {
	for _, want := range []string{"light", "dark"} {
		t.Setenv(theme.ThemeEnv, want)
		var stdout, stderr bytes.Buffer
		if code := Run(t.Context(), testBinary(appearanceTree(&stdout)), []string{"show"}, &stdout, &stderr); code != ExitOK {
			t.Fatalf("exit = %d, stderr = %q", code, stderr.String())
		}
		if stdout.String() != want {
			t.Errorf("CAPPY_THEME=%s drew %q", want, stdout.String())
		}
	}
}

// TestAPipedInvocationSendsNoQuery: nothing but the command's own output
// reaches a piped stdout, and with the terminal not asked the system's setting
// stands, or the default where there is none — stderr may still be read.
func TestAPipedInvocationSendsNoQuery(t *testing.T) {
	t.Setenv(theme.ThemeEnv, "")
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = r.Close() })

	var stderr bytes.Buffer
	code := Run(t.Context(), testBinary(appearanceTree(w)), []string{"show"}, w, &stderr)
	_ = w.Close()
	got, _ := io.ReadAll(r)

	want := "dark"
	if v, ok := theme.SystemAppearance(); ok && v == theme.Light {
		want = "light"
	}
	if code != ExitOK || string(got) != want {
		t.Errorf("exit = %d, the pipe read %q, want exactly %q", code, got, want)
	}
}

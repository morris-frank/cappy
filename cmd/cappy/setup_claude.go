package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/httpx"
)

// claudeInstallScript is Anthropic's native installer for Claude Code.
const claudeInstallScript = "https://claude.ai/install.sh"

// claudeInstaller is setup's claude-code step: the installer fetched and run
// with bash where no claude resolves, then ~/.local/bin, where it puts
// claude, on the shell profile's PATH as hub's setup.sh ensure_cappy does.
type claudeInstaller struct {
	url      string
	client   *http.Client
	run      func(ctx context.Context, script io.Reader, output io.Writer) error
	claude   func(ctx context.Context, path string, output io.Writer, args ...string) ([]byte, error)
	lookPath func(string) (string, error)
	home     string
	shell    string
	// githubMeta is where GitHub publishes its SSH host keys; empty trusts none.
	githubMeta string
	// marketplace is the team's plugin marketplace repository, plugins what
	// setup installs from it; empty installs none.
	marketplace string
	teamPlugins []string
}

func newClaudeInstaller() (claudeInstaller, error) {
	home, err := os.UserHomeDir()
	return claudeInstaller{
		url: claudeInstallScript, client: httpx.New(), run: runInstallScript, claude: runClaude,
		lookPath: exec.LookPath, home: home, shell: os.Getenv("SHELL"),
		githubMeta:  "https://api.github.com/meta",
		marketplace: os.Getenv(envClaudeMarketplace),
		teamPlugins: strings.FieldsFunc(os.Getenv(envClaudePlugins), func(r rune) bool { return r == ',' || r == ' ' }),
	}, err
}

// runInstallScript pipes the script into bash, as `curl … | bash` would. The
// gap AGENTS.md's shelling-out rule asks for: Anthropic ships Claude Code
// through this script installer alone, with no artifact or API a Go caller
// could install it from, so running the script is the operation.
func runInstallScript(ctx context.Context, script io.Reader, output io.Writer) error {
	cmd := exec.CommandContext(ctx, "bash")
	cmd.Stdin, cmd.Stdout, cmd.Stderr = script, output, output
	return cmd.Run()
}

// ensure says claude-code as present, installed or not installed, and
// returns claude's path, "" where there is none. A failure is said and
// nothing more, so setup goes on to its next step.
func (c claudeInstaller) ensure(ctx context.Context, out, errOut io.Writer) string {
	if path, err := c.lookPath("claude"); err == nil {
		cli.Writef(out, "claude-code: present at %s\n", path)
		return path
	}
	if err := c.install(ctx, errOut); err != nil {
		cli.Writef(out, "claude-code: not installed: %v; `curl -fsSL %s | bash` does it by hand\n", err, c.url)
		return ""
	}
	bin := filepath.Join(c.home, ".local", "bin")
	path := filepath.Join(bin, "claude")
	if !fileExists(path) {
		cli.Writef(out, "claude-code: not installed: the installer ran, but no claude is in %s\n", bin)
		return ""
	}
	cli.Writef(out, "claude-code: installed at %s\n", path)
	switch profile, added, err := c.profilePath(); {
	case err != nil:
		cli.Writef(out, "claude-code: %s is not on your PATH, and %s could not take it: %v\n", bin, profile, err)
	case added:
		cli.Writef(out, "claude-code: added ~/.local/bin to %s; a new shell finds claude\n", profile)
	}
	return path
}

// The team's plugin marketplace is a GitHub repository, owner/name, and its
// plugins are what setup installs from it, each name@marketplace; both are
// the environment's, and unset, setup installs no plugins.
const (
	envClaudeMarketplace = "CAPPY_CLAUDE_MARKETPLACE"
	envClaudePlugins     = "CAPPY_CLAUDE_PLUGINS"
)

// runClaude runs claude's plugin commands, its stdout returned and its stderr
// output's. The gap: a marketplace and its plugins are Claude Code's own
// state, kept by the claude CLI under ~/.claude in a layout no API of cappy's
// writes, so the process is the operation. The add clones a private
// repository with git's own credentials; git asks no question of a terminal
// here, so a dev without them is told, never left at a prompt.
func runClaude(ctx context.Context, path string, output io.Writer, args ...string) ([]byte, error) {
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, path, args...) //nolint:gosec // claude, resolved by ensure
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Stdout, cmd.Stderr = &stdout, output
	err := cmd.Run()
	return stdout.Bytes(), err
}

// plugins adds the team marketplace and installs teamPlugins from it, each
// said as present, installed or not installed, so a rerun changes nothing. A
// failure is said with the commands that do it by hand.
func (c claudeInstaller) plugins(ctx context.Context, path string, out, errOut io.Writer) {
	if c.marketplace == "" || len(c.teamPlugins) == 0 {
		cli.Writef(out, "team plugins: none configured (%s, %s)\n", envClaudeMarketplace, envClaudePlugins)
		return
	}
	teamMarketplace, teamPlugins := c.marketplace, c.teamPlugins
	_, teamMarketplaceName, _ := strings.Cut(teamPlugins[0], "@")
	held := func(field string, args ...string) map[string]bool {
		listed, err := c.claude(ctx, path, errOut, args...)
		var entries []map[string]any
		if err != nil || json.Unmarshal(listed, &entries) != nil {
			return nil
		}
		names := map[string]bool{}
		for _, e := range entries {
			if name, ok := e[field].(string); ok {
				names[name] = true
			}
		}
		return names
	}
	byHand := "`claude plugin marketplace add " + teamMarketplace + "`"
	for _, p := range teamPlugins {
		byHand += ", `claude plugin install " + p + "`"
	}
	if held("name", "plugin", "marketplace", "list", "--json")[teamMarketplaceName] {
		cli.Writef(out, "%s marketplace: present\n", teamMarketplaceName)
	} else if added, err := c.addMarketplace(ctx, path, errOut); err != nil {
		_, _ = errOut.Write(added)
		cli.Writef(out, "%s marketplace: not installed: %v; %s do it by hand, once git can clone github.com/%s "+
			"over SSH (a key added to your GitHub account) or HTTPS (`gh auth login && gh auth setup-git`)\n",
			teamMarketplaceName, err, byHand, teamMarketplace)
		return
	} else {
		_, _ = errOut.Write(added)
		cli.Writef(out, "%s marketplace: installed from %s\n", teamMarketplaceName, teamMarketplace)
	}
	installed := held("id", "plugin", "list", "--json")
	for _, p := range teamPlugins {
		name, _, _ := strings.Cut(p, "@")
		if installed[p] {
			cli.Writef(out, "%s: present\n", name)
			continue
		}
		said, err := c.claude(ctx, path, errOut, "plugin", "install", p)
		_, _ = errOut.Write(said)
		if err != nil {
			cli.Writef(out, "%s: not installed: %v; `claude plugin install %s` does it by hand\n", name, err, p)
			continue
		}
		cli.Writef(out, "%s: installed\n", name)
	}
}

// addMarketplace adds the team marketplace over SSH, with github.com's host
// keys trusted first so a fresh machine is not stopped at a fingerprint
// question git cannot ask here, and over HTTPS when SSH has no key.
func (c claudeInstaller) addMarketplace(ctx context.Context, path string, errOut io.Writer) ([]byte, error) {
	if c.githubMeta != "" {
		if err := trustGitHubHostKeys(ctx, c.client, c.githubMeta, c.home); err != nil {
			cli.Writef(errOut, "github.com host keys: not added: %v\n", err)
		}
	}
	added, err := c.claude(ctx, path, errOut, "plugin", "marketplace", "add", c.marketplace)
	if err == nil {
		return added, nil
	}
	_, _ = errOut.Write(added)
	return c.claude(ctx, path, errOut, "plugin", "marketplace", "add", "https://github.com/"+c.marketplace+".git")
}

// trustGitHubHostKeys appends github.com's host keys, as GitHub publishes them
// at meta over TLS, to ~/.ssh/known_hosts unless it names github.com already.
func trustGitHubHostKeys(ctx context.Context, client *http.Client, meta, home string) error {
	file := filepath.Join(home, ".ssh", "known_hosts")
	if known, err := os.ReadFile(file); err == nil {
		for line := range strings.Lines(string(known)) {
			if host, _, _ := strings.Cut(line, " "); slices.Contains(strings.Split(host, ","), "github.com") {
				return nil
			}
		}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, meta, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	var keys struct {
		SSHKeys []string `json:"ssh_keys"`
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", meta, resp.Status)
	}
	if err := json.NewDecoder(resp.Body).Decode(&keys); err != nil || len(keys.SSHKeys) == 0 {
		return fmt.Errorf("%s named no SSH keys: %w", meta, err)
	}
	var lines strings.Builder
	for _, key := range keys.SSHKeys {
		lines.WriteString("github.com " + key + "\n")
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(lines.String()); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

func (c claudeInstaller) install(ctx context.Context, output io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
	if err != nil {
		return err
	}
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching %s: %s", c.url, resp.Status)
	}
	return c.run(ctx, resp.Body, output)
}

// profilePath appends ~/.local/bin to the shell profile's PATH unless the
// profile already names it. An append to a file cappy does not own, never a
// rewrite of it.
func (c claudeInstaller) profilePath() (profile string, added bool, err error) {
	profile = filepath.Join(c.home, shellProfile(c.shell))
	switch held, err := os.ReadFile(profile); {
	case err == nil && strings.Contains(string(held), ".local/bin"):
		return profile, false, nil
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return profile, false, err
	}
	f, err := os.OpenFile(profile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600) //nolint:gosec // the dev's own profile
	if err != nil {
		return profile, false, err
	}
	if _, err := io.WriteString(f, "\nexport PATH=\"$HOME/.local/bin:$PATH\"\n"); err != nil {
		_ = f.Close()
		return profile, false, err
	}
	return profile, true, f.Close()
}

// shellProfile is hub's setup.sh shell_profile, relative to home.
func shellProfile(shell string) string {
	switch filepath.Base(shell) {
	case "zsh":
		return ".zprofile"
	case "bash":
		if runtime.GOOS == "linux" {
			return ".bashrc"
		}
		return ".bash_profile"
	}
	return ".profile"
}

package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/selfupdate/handover"
	"github.com/morris-frank/cappy/internal/platform/theme"
	teamvault "github.com/morris-frank/cappy/internal/teamvault/app"
)

// newSetupCmd is the one verb a colleague runs after downloading cappy. It is
// a sequence of what cappy already does, in the order a new desk needs it,
// and adds no operation of its own: no git binary, mise or GitHub sign-in is
// asked of anyone, since the checkout is go-git's over the dev's own token.
// Claude Code it installs, through Anthropic's script (setup_claude.go): the
// operator's reversal, 2026-10-10, of the 2026-10-04 call that it never would,
// so a hosted-team desk needs no second installer. Deliberately absent: Claude
// Desktop, which the hub links to its own installer; and cappy-worker, which
// setup placed in ~/bin with the loop's
// schedule and a local worker until the operator's 2026-10-31 decision that a
// desk is cappy alone and no workstation runs cappy-worker: the worker is the
// hosted one, and reverting that removal is what would bring it back.
func newSetupCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "setup")
	cmd.Long = "Make this machine a desk, each step said as done or skipped:\n\n" +
		"  0. choose the components, each on unless answered n or named by --without:\n" +
		"     " + strings.Join(setupComponents, ", ") + "; one already present is on\n" +
		"     and not asked about; under Windows WSL, claude-code is off unless y, and\n" +
		"     setup asks whether others use this account: yes leaves your meetings,\n" +
		"     Slack and HubSpot messages and agent sessions hosted\n" +
		"  1. on a Mac, move a Cappy.app run from anywhere else into ~/Applications\n" +
		"     and run on from there, refusing while a different one is already there;\n" +
		"     sign in as `cappy login` does, unless already signed in or " + envWorkerToken + "\n" +
		"     and, with team-vault, " + envCorpusToken + " are set\n" +
		"     with claude-code, install Claude Code where no claude resolves, then add the\n" +
		"     team marketplace " + envClaudeMarketplace + " names (cloned with your own git credentials)\n" +
		"     and install the " + envClaudePlugins + " from it\n" +
		"  2. create the vault root at " + envVaultDir + "; under Windows WSL, as a link to\n" +
		"     %USERPROFILE%\\vault, refused while that drive shows every file executable\n" +
		"  3. with team-vault, clone the team vault into its team/ from " + envVaultURL + ", as\n" +
		"     " + envVaultToken + " (a checkout already there is left as is), and install the\n" +
		"     root's shared files team/_root/MANIFEST lists, then run its\n" +
		"     .bin/vault-setup --yes --no-term for the Obsidian settings and plugins\n" +
		"  4. write the vault hosted renders for you, as `cappy capture render` does,\n" +
		"     skipped without team-vault while neither signed in nor " + envCorpusToken + " is set\n" +
		"  5. offer `cappy install`, on a Mac: yes unless n with team-vault, whose pulls and\n" +
		"     pushes are `cappy watch`'s, no unless y without it. On Windows WSL,\n" +
		"     offer to start at Windows sign-in, no unless y.\n\n" +
		"A bare Cappy.app opened from Finder before any desk is installed runs this in\n" +
		"Terminal.\n" +
		"Running it again changes nothing that is already in place."
	var without []string
	cmd.Flags().StringArrayVar(&without, "without", nil,
		"leave a component out without asking: "+strings.Join(setupComponents, ", ")+"; repeatable")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		for _, c := range without {
			if !slices.Contains(setupComponents, c) {
				return cli.NewExitError(cli.ExitInvalidInvocation,
					fmt.Errorf("--without %s: no such component; the components are %s", c, strings.Join(setupComponents, ", ")))
			}
		}
		if runtime.GOOS == "darwin" {
			if err := setupBundle(cmd.OutOrStdout()); err != nil {
				return err
			}
		}
		steps := setupIO{in: cmd.InOrStdin(), out: cmd.OutOrStdout(), errOut: cmd.ErrOrStderr(), without: without, token: newClaudeSetup(cmd)}
		if login, err := newEntraLogin(os.Getenv); err == nil {
			steps.login = &login
		}
		desk, err := localWatchService()
		if err != nil && inWSL() {
			cli.Writef(cmd.ErrOrStderr(), "desk: startup not offered: %v\n", err)
		}
		if err == nil {
			steps.desk = desk
		}
		if claude, err := newClaudeInstaller(); err == nil {
			steps.claude = &claude
		}
		return setup(cmd.Context(), steps)
	}
	return cmd
}

// setupBundle installs the running Cappy.app into ~/Applications when it runs
// from anywhere else, then becomes the installed copy, so deskBinary and the
// plist `cappy install` writes name it rather than a download.
func setupBundle(out io.Writer) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	table, err := mounts()
	if err != nil {
		return err
	}
	installed, err := installBundle(exe, bundleLocations(home), table, unquarantine, out)
	if err != nil || installed == "" {
		return err
	}
	return handover.Exec{}.Exec(installed, os.Args)
}

// setupIO is where setup reads its answers and says its steps, the
// components --without left out, and the platform services that setup uses.
type setupIO struct {
	in          io.Reader
	out, errOut io.Writer
	without     []string
	desk        watchService
	claude      *claudeInstaller
	login       *entraLogin
	token       claudeSetup
}

// setupComponents is what setup offers, each on by default. No choice is
// stored: a component is on when it is present (componentPresent), so cappy
// still keeps one choice, its worker.
var setupComponents = []string{"claude-code", "team-vault"}

// componentPresent is where a component already on is found, or "".
func componentPresent(component, root string) string {
	switch component {
	case "claude-code":
		if path, err := exec.LookPath("claude"); err == nil {
			return path
		}
	case "team-vault":
		if dir := filepath.Join(root, teamDir); fileExists(filepath.Join(dir, ".git")) {
			return dir
		}
	}
	return ""
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// chooseComponents says each component as present, left out or chosen,
// asking [Y/n] of one neither present nor named by --without.
func chooseComponents(s setupIO, root string, answers *bufio.Reader) map[string]bool {
	on := map[string]bool{}
	for _, c := range setupComponents {
		switch path := componentPresent(c, root); {
		case path != "":
			on[c] = true
			cli.Writef(s.out, "%s: present at %s\n", c, path)
		case slices.Contains(s.without, c):
			cli.Writef(s.out, "%s: left out\n", c)
		case c == "claude-code" && inWSL() && !ask(s, answers, "Set up claude-code inside WSL too? (Claude on Windows reaches cappy without it)", false):
			cli.Writef(s.out, "%s: left out\n", c)
		case c == "claude-code" && inWSL():
			on[c] = true
		case ask(s, answers, "Set up "+c+"?", true):
			on[c] = true
		default:
			cli.Writef(s.out, "%s: left out\n", c)
		}
	}
	return on
}

// chooseVaultRoot asks where a vault not yet made should live, Enter taking
// root. Another answer becomes envVaultDir for this run and is kept in
// cappy.env for every later one; chosen says the user named it.
func chooseVaultRoot(s setupIO, answers *bufio.Reader, root string) (string, bool, error) {
	if _, err := os.Stat(root); err == nil {
		return root, false, nil
	}
	hint := root
	if inWSL() {
		hint = root + ", a link to %USERPROFILE%\\vault"
	}
	cli.Writef(s.errOut, "Vault folder [%s]: ", hint)
	answer, _ := answers.ReadString('\n')
	answer = strings.TrimSpace(answer)
	if answer == "" {
		return root, false, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", false, err
	}
	if rest, ok := strings.CutPrefix(answer, "~"); ok {
		answer = home + rest
	}
	chosen, err := filepath.Abs(answer)
	if err != nil {
		return "", false, err
	}
	if err := rememberEnv(home, envVaultDir, chosen); err != nil {
		return "", false, err
	}
	return chosen, true, os.Setenv(envVaultDir, chosen)
}

// privateKinds is what a shared account leaves hosted, each only the signed-in
// person's: meetings (recordings, transcripts, huddle notes), Slack and HubSpot
// messages, which share the kind message, and agent sessions, kinded by harness.
var privateKinds = []string{"recording", "transcript", "huddle_notes", "message", "claude-code", "codex"}

// askSharedAccount asks, on Windows, whether others use this account; a yes
// writes privateKinds into config.toml's [fetch] exclude_kinds. A Mac account
// is taken as its owner's alone.
func askSharedAccount(s setupIO, answers *bufio.Reader) error {
	if !ask(s, answers, "Does anyone else use this computer account? If yes, cappy won't download your private files (meetings, Slack and HubSpot messages, agent sessions) here; shared material like the team vault and papers still syncs.", false) {
		return nil
	}
	data, err := datadir.Root()
	if err != nil {
		return err
	}
	path := filepath.Join(data, config.FileName)
	held, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if strings.Contains(string(held), "exclude_kinds") {
		cli.Writef(s.out, "private files: %s sets exclude_kinds already, left as is; add %q to it\n", path, privateKinds)
		return nil
	}
	line := fmt.Sprintf("exclude_kinds = [\"%s\"]\n", strings.Join(privateKinds, `", "`))
	var kept strings.Builder
	added := false
	for l := range strings.Lines(string(held)) {
		kept.WriteString(strings.TrimRight(l, "\n") + "\n")
		if !added && strings.TrimSpace(l) == "[fetch]" {
			kept.WriteString(line)
			added = true
		}
	}
	if !added {
		kept.WriteString("\n[fetch]\n" + line)
	}
	if err := os.MkdirAll(data, 0o700); err != nil {
		return err
	}
	if err := atomicfile.Replace(path, []byte(kept.String()), 0o600); err != nil {
		return err
	}
	cli.Writef(s.out, "private files: your meetings, messages and agent sessions stay hosted, not downloaded here (%s)\n", path)
	return nil
}

// rememberEnv sets key in cappy.env, replacing a line that sets it already.
func rememberEnv(home, key, value string) error {
	path := filepath.Join(home, ".config", "cappy", envFileName)
	held, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var kept strings.Builder
	for line := range strings.Lines(string(held)) {
		if !strings.HasPrefix(strings.TrimSpace(line), key+"=") {
			kept.WriteString(strings.TrimRight(line, "\n") + "\n")
		}
	}
	kept.WriteString(key + "=" + value + "\n")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return atomicfile.Replace(path, []byte(kept.String()), 0o600)
}

// ask asks one yes-or-no question, an empty answer or none taking yes.
func ask(s setupIO, answers *bufio.Reader, question string, yes bool) bool {
	hint := "[y/N]"
	if yes {
		hint = "[Y/n]"
	}
	cli.Writef(s.errOut, "%s %s ", question, hint)
	answer, _ := answers.ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(answer)) {
	case "":
		return yes
	case "y", "yes":
		return true
	}
	return false
}

func setup(ctx context.Context, s setupIO) error {
	root := strings.TrimSpace(os.Getenv(envVaultDir))
	if root == "" {
		return cli.NewExitError(cli.ExitInvalidInvocation,
			fmt.Errorf("%s is not set, so there is no vault root to set up; name the folder your vault should live in", envVaultDir))
	}
	answers := bufio.NewReader(s.in)
	s.step(ctx, 1, "vault folder and components")
	root, chosen, err := chooseVaultRoot(s, answers, root)
	if err != nil {
		return err
	}
	if inWSL() {
		if err := askSharedAccount(s, answers); err != nil {
			return err
		}
	}
	on := chooseComponents(s, root, answers)
	s.step(ctx, 2, "sign-in")
	signedIn, err := setupSignIn(ctx, s, os.Getenv, on["team-vault"])
	if err != nil {
		return err
	}
	s.step(ctx, 3, "Claude Code and the team plugins (can take a minute)")
	if on["claude-code"] && s.claude != nil {
		if path := s.claude.ensure(ctx, s.out, s.errOut); path != "" {
			s.claude.plugins(ctx, path, s.out, s.errOut)
		}
	}
	if err := setupClaudeToken(ctx, s, answers, on["claude-code"]); err != nil {
		return err
	}
	s.step(ctx, 4, "vault folder")
	switch _, err := os.Stat(root); {
	case err == nil:
		if inWSL() {
			if err := checkWindowsModes(root); err != nil {
				return err
			}
		}
		cli.Writef(s.out, "vault root: %s is already there\n", root)
	case errors.Is(err, fs.ErrNotExist) && inWSL() && !chosen:
		if err := linkWindowsVault(ctx, root, s.out); err != nil {
			return err
		}
	case errors.Is(err, fs.ErrNotExist):
		if err := os.MkdirAll(root, 0o750); err != nil {
			return err
		}
		if inWSL() {
			if err := checkWindowsModes(root); err != nil {
				return err
			}
		}
		cli.Writef(s.out, "vault root: created %s\n", root)
	default:
		return err
	}
	s.step(ctx, 5, "team vault")
	if on["team-vault"] {
		if err := setupTeam(ctx, root, s.out, s.errOut); err != nil {
			return err
		}
		installed, err := teamvault.InstallRoot(vaultRootFiles{root: root})
		if err != nil {
			return fmt.Errorf("shared files: %w", err)
		}
		if len(installed.Written)+len(installed.Removed) == 0 {
			cli.Writef(s.out, "shared files: already as team/_root/MANIFEST lists\n")
		} else {
			cli.Writef(s.out, "shared files: wrote %v, removed %v\n", installed.Written, installed.Removed)
		}
		setupVaultSettings(ctx, root, s.out, s.errOut)
	} else {
		cli.Writef(s.out, "team vault: not cloned, and no shared files installed\n")
		if !signedIn && strings.TrimSpace(os.Getenv(envCorpusToken)) == "" {
			cli.Writef(s.out, "vault: not rendered, since you are not signed in and %s is unset\n", envCorpusToken)
			s.step(ctx, 7, "start at login")
			return offerDesk(ctx, s, answers, false)
		}
	}

	s.step(ctx, 6, "your hosted renders (can take a few minutes)")
	cli.Writef(s.out, "render: writing the vault hosted renders for you into %s\n", root)
	if err := publish(ctx, false, s.out, s.errOut); err != nil {
		return err
	}
	s.step(ctx, 7, "start at login")
	return offerDesk(ctx, s, answers, on["team-vault"])
}

// step heads each of setup's seven steps, so a slow one reads as working
// rather than hung.
func (s setupIO) step(ctx context.Context, n int, label string) {
	c := theme.CLI(ctx, "cappy", s.out)
	cli.Writef(theme.NewWriter(s.out), "\n%s\n", c.Heading(fmt.Sprintf("%d/7  %s", n, label)))
}

// setupSignIn signs in as `cappy login` does unless the credential store holds
// a sign-in or the pasted tokens cover what the chosen components reach,
// answering whether a sign-in is held.
func setupSignIn(ctx context.Context, s setupIO, getenv func(string) string, teamVault bool) (bool, error) {
	pasted := strings.TrimSpace(getenv(envWorkerToken)) != "" &&
		(!teamVault || strings.TrimSpace(getenv(envCorpusToken)) != "")
	if s.login == nil {
		if pasted {
			return false, nil
		}
		return false, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf(
			"sign-in: browser sign-in is unavailable; set %s and %s instead", envWorkerToken, envCorpusToken))
	}
	_, held, err := s.login.store.Read(ctx)
	switch {
	case err != nil:
		return false, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("sign-in: %w", err))
	case held:
		cli.Writef(s.out, "sign-in: already signed in; `cappy login` signs in again\n")
		return true, nil
	case pasted:
		return false, nil
	}
	if err := s.login.login(ctx, s.out, s.errOut); err != nil {
		return false, err
	}
	return true, nil
}

// setupTeam clones the team checkout unless one is already there, which is
// cappy watch's to keep from then on.
func setupTeam(ctx context.Context, root string, out, errOut io.Writer) error {
	dir := filepath.Join(root, teamDir)
	if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
		cli.Writef(out, "team vault: %s is a checkout already, left as is\n", dir)
		return nil
	}
	target, err := vaultTargetFrom(ctx, os.Getenv)
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, err)
	}
	// The clone says nothing while it runs, so the spinner's clock does.
	spin := theme.NewSpinner(errOut, "cappy")
	spin.Start("cloning the team vault")
	spin.LabelSince("cloning the team vault", time.Now())
	_, err = target.open(ctx)
	spin.Stop()
	if err != nil {
		return cli.NewExitError(cli.ExitConflict, err)
	}
	cli.Writef(out, "team vault: cloned %s into %s\n", target.url, dir)
	return nil
}

// setupVaultSettings runs the team checkout's own .bin/vault-setup on the
// root: Obsidian settings from the team baseline, the community plugins and
// the brand snippets. The script owns what that means, so it changes with the
// team vault and not with cappy. Unattended: --yes takes every step but the
// terminal themes, which write outside the vault (a bare run offers them).
// Best effort, like the Claude install: a failure is said, setup goes on.
func setupVaultSettings(ctx context.Context, root string, out, errOut io.Writer) {
	script := filepath.Join(root, teamDir, ".bin", "vault-setup")
	later := "run python3 " + script + " later"
	if _, err := os.Stat(script); err != nil {
		cli.Writef(out, "vault settings: skipped, this checkout has no %s\n", script)
		return
	}
	python, err := exec.LookPath("python3")
	// cappy clones with go-git, so a new Mac may lack the Command Line Tools,
	// whose /usr/bin/python3 stub would only open an install dialog.
	if err == nil && runtime.GOOS == "darwin" && python == "/usr/bin/python3" &&
		exec.CommandContext(ctx, "xcode-select", "-p").Run() != nil {
		err = errors.New("the Command Line Tools are not installed")
	}
	if err != nil {
		cli.Writef(out, "vault settings: skipped, no python3 (%v); %s\n", err, later)
		return
	}
	cli.Writef(out, "vault settings: running team/.bin/vault-setup (downloads the Obsidian plugins)\n")
	cmd := exec.CommandContext(ctx, python, "-I", script, "--root", root, "--yes", "--no-term") //nolint:gosec // the team checkout's own script, on the dev's machine
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Run(); err != nil {
		cli.Writef(out, "vault settings: vault-setup failed (%v); %s\n", err, later)
	}
}

// offerDesk defaults to installing with the team vault on a Mac. Windows
// startup requires an affirmative answer.
func offerDesk(ctx context.Context, s setupIO, answers *bufio.Reader, byDefault bool) error {
	if s.desk == nil {
		cli.Writef(s.out, "desk: not offered; startup needs macOS or Windows WSL\n")
		return nil
	}
	name, err := s.desk.installed(ctx)
	if err != nil {
		return err
	}
	if name != "" {
		cli.Writef(s.out, "desk: already installed at %s; `cappy install` replaces it\n", name)
		return nil
	}
	question := "Start the desk at every login?"
	if _, windows := s.desk.(wslDesk); windows {
		question, byDefault = "Start Cappy Watch at Windows sign-in?", false
	}
	if !ask(s, answers, question, byDefault) {
		cli.Writef(s.out, "desk: not installed; `cappy install` does it whenever you like\n")
		return nil
	}
	return s.desk.install(ctx, s.out)
}

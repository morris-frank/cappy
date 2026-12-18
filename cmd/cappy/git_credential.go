package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
)

// newGitCredentialCmd is git's credential helper for the team vault's remote,
// so a plain git CLI reaches the checkout `cappy watch` keeps:
//
//	git config --global credential.https://<serve>.helper '!cappy git-credential'
func newGitCredentialCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "git-credential")
	cmd.Long = "Answer git's credential helper protocol for " + envVaultURL + "'s host alone,\n" +
		"with `cappy login`'s token, or " + envVaultToken + "'s overriding it, as a bearer\n" +
		"token, which `cappy-corpus serve` takes and a password it does not; so it needs\n" +
		"git 2.46 or later. Any other host is answered nothing, and store and erase keep\n" +
		"and forget nothing.\n\n" +
		"  git config --global credential.https://<serve>.helper '!cappy git-credential'"
	// git hands the helper's stderr to the terminal it runs in, on every fetch.
	cmd.Annotations = map[string]string{cli.AnnotationBanner: cli.BannerNone}
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return gitCredential(cmd.Context(), args[0], cmd.InOrStdin(), cmd.OutOrStdout(), os.Getenv, gceAccount)
	}
	return cmd
}

// gitCredential answers one helper request: the attributes git writes on in,
// the answer on out. Only get answers anything.
func gitCredential(ctx context.Context, action string, in io.Reader, out io.Writer, getenv func(string) string, account func() *accountSession) error {
	switch action {
	case "get":
	case "store", "erase":
		_, _ = io.Copy(io.Discard, in)
		return nil
	default:
		return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("git-credential: git asks get, store or erase, not %q", action))
	}
	asked := map[string]string{}
	bearer := false
	scanner := bufio.NewScanner(in)
	for scanner.Scan() {
		key, value, ok := strings.Cut(scanner.Text(), "=")
		if !ok {
			break
		}
		if key == "capability[]" && value == "authtype" {
			bearer = true
		}
		asked[key] = value
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	remote, err := url.Parse(strings.TrimSpace(getenv(envVaultURL)))
	if err != nil || remote.Host == "" {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("git-credential: %s names no remote", envVaultURL))
	}
	if asked["protocol"] != remote.Scheme || asked["host"] != remote.Host {
		return nil
	}
	if !bearer {
		return errors.New("git-credential: this git cannot send a bearer token, and serve takes no password; git 2.46 or later can")
	}
	token, err := newTokenSource(getenv, envVaultToken, account).token(ctx, remote.String())
	if err != nil {
		return fmt.Errorf("git-credential: %w", err)
	}
	cli.Writef(out, "capability[]=authtype\nauthtype=Bearer\ncredential=%s\n", token)
	return nil
}

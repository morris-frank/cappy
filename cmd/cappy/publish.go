package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/theme"
)

// publishResultVersion is 3 since the vault is rendered hosted: the payload
// is what syncing it did, and no longer what rendering a local copy did.
const publishResultVersion = 3

func newPublishCmd() *cobra.Command {
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "capture-render")
	cmd.Long = `Bring CAPPY_VAULT_DIR to the notes hosted renders for you: every meeting you
attended in meetings/, and every item ` + "`cappy-corpus serve`" + ` gives you — Zotero in
Zotero/ with its PDF beside it, literature in research/, feeds in news/, links
in links/, and local files no meeting cites in files/. The collections, read by
search and tools rather than browsed, land outside the vault in the data root's
corpus/, so Obsidian neither indexes nor syncs them: Slack and HubSpot each in
its own Slack/ and HubSpot/, named by day then subject or channel
("2026-11-03 Offer.md"), a time or short hash added only where two
would share a name; and every Claude Code and Codex session
` + "`cappy session push`" + ` sent that you may read in sessions/, as the JSONL the
corpus holds, redacted, named by the day it began, its title and the first 8
characters of its id ("2026-11-30 Soil nitrogen 0f9e8d7c.jsonl"), as any note
you parked of it in the vault's sessions/ is. Slack and sessions come only when
[fetch] sources names them. Serve's attendee rule alone decides
what you receive; hosted renders each note exactly as the corpus's copy
button gives it, and this asks for what changed since the last sync, from the
cursor kept in the data root, so nothing is copied here first.

The notes are your account's and nobody else's: the vault root is a sibling of
the team checkout and never a git checkout, which is refused. A note you wrote
around, outside cappy's fence, keeps your words; one edited inside the fence,
or a file cappy never wrote, is reported and left alone. A note hosted stops
rendering for you is deleted only if this desk wrote it and nobody changed it
since, and a folder that leaves empty goes with it: so the conversations/
notes an older render wrote move to their sources' folders, an edited one
staying where it is. news/ keeps the last 30 days and research/ the last 90 by each note's
date ([fetch] news_days, research_days), and [fetch] sources, kinds,
exclude_kinds and since narrow what is written; an edit to any of them syncs
afresh. A serve that cannot be reached, or one without the vault-changes
route, is exit 4 and leaves the vault as it was.`
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return publish(cmd.Context(), asJSON, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	return cmd
}

// publishResult is cappy capture render's payload: what syncing the vault did.
type publishResult struct {
	SchemaVersion int `json:"schemaVersion"`
	vaultResult
}

// publish syncs the vault root from hosted's vault-changes, recording no run,
// the run log being the worker's.
func publish(ctx context.Context, asJSON bool, stdout, stderr io.Writer) error {
	root, err := projectionRoot()
	if err != nil {
		return err
	}
	synced, err := accountVault(ctx, root, os.Getenv, 30*time.Second)
	if err != nil {
		return err
	}
	result := publishResult{SchemaVersion: publishResultVersion, vaultResult: synced}
	if asJSON {
		status := console.StatusOK
		if len(result.Failed) > 0 {
			status = console.StatusPartial
		}
		return console.Result{Operation: "capture-render", Status: status, Summary: result.summary(), Data: result}.WriteJSON(stdout)
	}
	for _, path := range result.Written {
		cli.Writef(stdout, "%s\n", filepath.Join(root, filepath.FromSlash(path)))
	}
	out, lines := theme.NewWriter(stderr), theme.CLI(ctx, "cappy", stderr)
	cli.Writef(out, "%s\n", lines.Result("cappy", result.summary(), ""))
	for _, path := range result.Edited {
		cli.Writef(out, "%s\n", lines.Caution("cappy", path+" was edited or is not cappy's, so it was left alone"))
	}
	for _, failure := range result.Failed {
		cli.Writef(out, "%s\n", lines.Caution("cappy", fmt.Sprintf("%s was not written: %s", failure.Key, failure.Reason)))
	}
	return nil
}

// projectionRoot is CAPPY_VAULT_DIR, where the desk's projections land: the
// vault root, refused where it is a git checkout, since a projection shaped by
// one identity is not the team's to push.
func projectionRoot() (string, error) {
	root := os.Getenv(envVaultDir)
	if root == "" {
		return "", cli.NewExitError(cli.ExitDependencyUnavailable,
			fmt.Errorf("%s is not set, so there is nowhere to write notes", envVaultDir))
	}
	switch _, err := os.Stat(filepath.Join(root, ".git")); {
	case err == nil:
		return "", cli.NewExitError(cli.ExitConflict,
			fmt.Errorf("%s is a git checkout; the notes belong beside the team checkout, in a vault root that is none", root))
	case !errors.Is(err, fs.ErrNotExist):
		return "", err
	}
	return root, nil
}

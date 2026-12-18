package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/index"
	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	teamvault "github.com/morris-frank/cappy/internal/teamvault/domain"
)

// newVaultCmd groups what the desk does with the team vault's checkout.
func newVaultCmd() *cobra.Command {
	group := &cobra.Command{
		Use:   "vault",
		Short: "Check the team vault's checkout, or keep a read-only one",
		Args:  cli.NoArgs(),
	}
	group.AddCommand(newVaultCheckCmd(), newVaultCloneCmd(), newVaultPullCmd())
	return group
}

// newVaultCheckCmd is the team repository's pre-commit hook: every link in a
// staged note, or the one note given, resolved against the team tree alone.
func newVaultCheckCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCappy, "cappy", "vault-check")
	cmd.Long = "Refuse a [[wikilink]], ![[embed]] or markdown link that resolves nowhere in the\n" +
		"team checkout this runs in, as Obsidian resolves it: a link into meetings/ or a\n" +
		"private store is dead for every other reader, and so is a dangling one. Bare, it\n" +
		"checks the staged notes, for the team repository's pre-commit hook; given a note,\n" +
		"that note as it is on disk. Each refused link is printed, and any is exit 1."
	cmd.RunE = func(cmd *cobra.Command, args []string) error {
		return vaultCheck(cmd.OutOrStdout(), args)
	}
	return cmd
}

// vaultCheck reads the team tree from the checkout's index, which is what
// the next commit holds, so an untracked file is no target and a staged one
// is.
func vaultCheck(stdout io.Writer, args []string) error {
	cwd, err := os.Getwd()
	if err != nil {
		return err
	}
	repo, err := git.PlainOpenWithOptions(cwd, &git.PlainOpenOptions{DetectDotGit: true})
	if err != nil {
		return cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("vault check: %s is not in a team checkout: %w", cwd, err))
	}
	wt, err := repo.Worktree()
	if err != nil {
		return fmt.Errorf("vault check: %w", err)
	}
	root := wt.Filesystem().Root()
	idx, err := repo.Storer.Index()
	if err != nil {
		return fmt.Errorf("vault check: reading the index: %w", err)
	}
	paths := make([]string, 0, len(idx.Entries))
	for _, e := range idx.Entries {
		paths = append(paths, e.Name)
	}

	notes := map[string][]byte{}
	var order []string
	if len(args) == 1 {
		name, body, err := givenNote(root, args[0])
		if err != nil {
			return err
		}
		paths = append(paths, name)
		notes[name], order = body, []string{name}
	} else {
		order, err = stagedNotes(repo, idx, notes)
		if err != nil {
			return err
		}
	}

	tree := teamvault.NewTree(filepath.Base(root), paths)
	var refused int
	for _, name := range order {
		for _, r := range tree.Refuse(name, notes[name]) {
			cli.Writef(stdout, "%s\n", r)
			refused++
		}
	}
	if refused > 0 {
		return fmt.Errorf("vault check: %d links resolve nowhere in the team tree", refused)
	}
	return nil
}

// givenNote is the note at arg, read from disk, named by its path in the
// checkout.
func givenNote(root, arg string) (string, []byte, error) {
	abs, err := filepath.Abs(arg)
	if err != nil {
		return "", nil, err
	}
	// The checkout's root may be reached through a symlink (macOS's /var).
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	if resolved, err := filepath.EvalSymlinks(root); err == nil {
		root = resolved
	}
	rel, err := filepath.Rel(root, abs)
	if err != nil || strings.HasPrefix(rel, "..") {
		return "", nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("vault check: %s is outside the team checkout %s", arg, root))
	}
	body, err := os.ReadFile(abs)
	if err != nil {
		return "", nil, fmt.Errorf("vault check: %w", err)
	}
	return filepath.ToSlash(rel), body, nil
}

// stagedNotes fills notes with every markdown file whose staged bytes differ
// from HEAD's, read from the index, and returns their names in index order.
func stagedNotes(repo *git.Repository, idx *index.Index, notes map[string][]byte) ([]string, error) {
	committed := map[string]plumbing.Hash{}
	head, err := repo.Head()
	switch {
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		// No commit yet: everything staged is new.
	case err != nil:
		return nil, fmt.Errorf("vault check: %w", err)
	default:
		commit, err := repo.CommitObject(head.Hash())
		if err != nil {
			return nil, fmt.Errorf("vault check: %w", err)
		}
		tree, err := commit.Tree()
		if err != nil {
			return nil, fmt.Errorf("vault check: %w", err)
		}
		files := tree.Files()
		defer files.Close()
		for f, err := files.Next(); err == nil; f, err = files.Next() {
			committed[f.Name] = f.Hash
		}
	}
	var order []string
	for _, e := range idx.Entries {
		if !strings.EqualFold(filepath.Ext(e.Name), ".md") || committed[e.Name] == e.Hash {
			continue
		}
		blob, err := repo.BlobObject(e.Hash)
		if err != nil {
			return nil, fmt.Errorf("vault check: %s: %w", e.Name, err)
		}
		r, err := blob.Reader()
		if err != nil {
			return nil, fmt.Errorf("vault check: %s: %w", e.Name, err)
		}
		body, err := io.ReadAll(r)
		_ = r.Close()
		if err != nil {
			return nil, fmt.Errorf("vault check: %s: %w", e.Name, err)
		}
		notes[e.Name] = body
		order = append(order, e.Name)
	}
	return order, nil
}

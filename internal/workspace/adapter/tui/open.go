package tui

import (
	"context"
	"fmt"
	"net/url"
	"os/exec"
	"runtime"
	"time"

	"github.com/morris-frank/cappy/internal/workspace/domain"
)

// openTimeout bounds the handler launch. The browser itself outlives it — the
// timeout is on the launcher returning, not on the page.
const openTimeout = 10 * time.Second

// openInBrowser hands a URL to the platform's opener.
//
// The board's one and only outward action, and it is deliberately a handoff
// rather than an HTTP call: cappy never fetches the page, so it needs no
// credential and can carry no session. Rejected alternative: opening the pull
// request through `gh pr view --web`, which would tie this to gh being present
// for something gh is not needed for.
//
// The desktop's opener is not a shell-out exception: a process that is the
// operation has nothing in-process that could stand in for it.
func openInBrowser(url string) error {
	name, args := opener()
	if name == "" {
		return fmt.Errorf("tui: no way to open a browser on %s", runtime.GOOS)
	}

	ctx, cancel := context.WithTimeout(context.Background(), openTimeout)
	defer cancel()

	cmd := exec.CommandContext(ctx, name, append(args, url)...)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("tui: open %s: %w: %s", url, err, out)
	}
	return nil
}

func opener() (string, []string) {
	switch runtime.GOOS {
	case "darwin":
		return "open", nil
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler"}
	default:
		return "xdg-open", nil
	}
}

// repoTarget is where a repository's name points: its GitHub page where cappy
// parsed a remote off the checkout, and the checkout itself otherwise.
//
// A repository with no usable origin is exactly the set the GitHub source can
// say nothing about, and a link to a page that may not exist is worse than a
// link to the directory that does.
func repoTarget(repo *domain.Repo) string {
	if remote := repo.Remote; remote != nil && remote.Owner != "" && remote.Name != "" {
		return "https://github.com/" + remote.Owner + "/" + remote.Name
	}
	return fileTarget(repo.Path)
}

// fileTarget is a local path as a URL. Built through net/url rather than
// concatenated, because a workspace root holding a space is ordinary on a
// workstation and an unescaped one is a target the terminal cuts in half.
func fileTarget(path string) string {
	if path == "" {
		return ""
	}
	return (&url.URL{Scheme: "file", Path: path}).String()
}

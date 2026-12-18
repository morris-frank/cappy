// Package envfile reads a binary's owner-only environment file, the one
// launchd hands a user agent in place of a shell: cappy's cappy.env and
// cappy-worker's worker.env and cappy-corpus's corpus.env, each under $HOME/.config/cappy/. Owner-only is the
// protection, as secretstore's doc says of its own files, and a file anyone
// else can read is refused whole.
package envfile

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"regexp"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/cli"
)

var envKey = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// Load sets each KEY=value in the file at path that the process environment
// does not already hold. An absent file is silence. A file group or others may
// read, or one with a line that is not blank, a # comment or KEY=value, is
// exit 4 and none of it is used. A value is everything after the first =,
// verbatim: no quotes stripped, no expansion, no inline comment.
func Load(path string, lookup func(string) (string, bool), set func(string, string) error) error {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("read %s: %w", path, err))
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("read %s: %w", path, err))
	}
	if info.Mode().Perm()&0o077 != 0 {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf(
			"%s is readable by others (mode %04o), so none of it is used: chmod 600 it", path, info.Mode().Perm()))
	}
	data, err := io.ReadAll(f)
	if err != nil {
		return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("read %s: %w", path, err))
	}

	var keys, values []string
	for i, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok || !envKey.MatchString(key) {
			// The line itself is not quoted: it may be a token.
			return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf(
				"%s line %d is not KEY=value, so none of it is used", path, i+1))
		}
		keys, values = append(keys, key), append(values, value)
	}
	for i, key := range keys {
		if _, held := lookup(key); held {
			continue
		}
		if err := set(key, values[i]); err != nil {
			return cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("set %s from %s: %w", key, path, err))
		}
	}
	return nil
}

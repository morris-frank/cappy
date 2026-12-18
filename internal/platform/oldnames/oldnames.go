// Package oldnames carries a desk and a host across the rename of mario to
// cappy without anybody touching them: MARIO_* is read as CAPPY_*, and a
// desk's ~/.config/mario becomes ~/.config/cappy on its first start. It reads
// both spellings for two releases, then goes, whole (TestTheFallbackIsGoneByItsRelease).
package oldnames

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
)

const oldPrefix, newPrefix = "MARIO_", "CAPPY_"

// Bridge fills each unset CAPPY_X from MARIO_X, which an environment written
// before the rename still sets: a shell profile, a launchd or systemd unit, a
// host's env file; MARIO_POLTERGUST_X is read as CAPPY_CORPUS_X. A CAPPY_X
// already set wins. One way only: nothing this
// repository starts reads MARIO_ any more.
func Bridge(environ []string, lookup func(string) (string, bool), set func(string, string) error) error {
	for _, kv := range environ {
		key, value, _ := strings.Cut(kv, "=")
		if !strings.HasPrefix(key, oldPrefix) {
			continue
		}
		other := newPrefix + strings.Replace(strings.TrimPrefix(key, oldPrefix), "POLTERGUST_", "CORPUS_", 1)
		if _, held := lookup(other); held {
			continue
		}
		if err := set(other, value); err != nil {
			return err
		}
	}
	return nil
}

// envFiles are the env files renamed with the roles; cappy.env keeps its name.
var envFiles = map[string]string{"rosalina.env": "worker.env", "poltergust.env": "corpus.env"}

// ConfigDir is home's config directory and the one it was before the rename,
// which a binary that does not move it (the worker, whose host still mounts
// the old one) reads after the new.
func ConfigDir(home string) (current, former string) {
	return filepath.Join(home, ".config", "cappy"), filepath.Join(home, ".config", "mario")
}

// EnvFiles are the paths name's env file is read from, newest first: its
// new name in the new directory, then its old name in the old one.
func EnvFiles(home, name string) []string {
	current, former := ConfigDir(home)
	old := name
	for o, n := range envFiles {
		if n == name {
			old = o
		}
	}
	return []string{filepath.Join(current, name), filepath.Join(former, old)}
}

// MoveDesk moves a desk set up before the rename onto the new layout, once:
// ~/.config/mario to ~/.config/cappy, its env files renamed with the roles and
// their MARIO_ keys written CAPPY_, and ~/.local/share/mario to
// ~/.local/share/cappy. Each move happens only where the new path is absent,
// so a second start, or a desk set up after, does nothing. The config is
// assembled beside its new path and renamed into place in one step, so a
// crash leaves either the old layout or the new one, never half of each.
func MoveDesk(home string) error {
	current, former := ConfigDir(home)
	if err := moveConfig(former, current); err != nil {
		return err
	}
	share := filepath.Join(home, ".local", "share")
	return moveDir(filepath.Join(share, "mario"), filepath.Join(share, "cappy"))
}

func moveConfig(former, current string) error {
	if !isDir(former) || exists(current) {
		return nil
	}
	staging := current + ".moving"
	if err := os.RemoveAll(staging); err != nil {
		return err
	}
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return err
	}
	entries, err := os.ReadDir(former)
	if err != nil {
		return err
	}
	for _, e := range entries {
		from, name := filepath.Join(former, e.Name()), e.Name()
		// A file already holding the new name stays as it is, and so does the
		// old one beside it: a worker host's worker.env is its container's.
		if n, ok := envFiles[name]; ok && !exists(filepath.Join(former, n)) {
			name = n
		}
		if e.IsDir() {
			// No directory lives here today; one that does is moved as it is.
			if err := os.Rename(from, filepath.Join(staging, name)); err != nil {
				return err
			}
			continue
		}
		info, err := e.Info()
		if err != nil {
			return err
		}
		body, err := os.ReadFile(from)
		if err != nil {
			return err
		}
		if strings.HasSuffix(name, ".env") {
			body = renameKeys(body)
		}
		if err := atomicfile.Replace(filepath.Join(staging, name), body, info.Mode().Perm()); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, current); err != nil {
		return err
	}
	return os.RemoveAll(former)
}

// renameKeys writes each MARIO_X= line's key as CAPPY_X, every other byte as
// it was.
func renameKeys(body []byte) []byte {
	var out strings.Builder
	sc := bufio.NewScanner(strings.NewReader(string(body)))
	sc.Buffer(make([]byte, 0, 64*1024), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if trimmed := strings.TrimLeft(line, " \t"); strings.HasPrefix(trimmed, oldPrefix) && strings.Contains(trimmed, "=") {
			line = line[:len(line)-len(trimmed)] + newPrefix + strings.TrimPrefix(trimmed, oldPrefix)
		}
		out.WriteString(line + "\n")
	}
	if !strings.HasSuffix(string(body), "\n") {
		return []byte(strings.TrimSuffix(out.String(), "\n"))
	}
	return []byte(out.String())
}

// moveDir renames from to to where to is absent and from is a directory of
// its own. A symlink is left where it is, and so is anything the rename
// refuses (a mount, another volume): datadir reads the old root while no new
// one exists.
func moveDir(from, to string) error {
	info, err := os.Lstat(from)
	if err != nil || !info.IsDir() || exists(to) {
		return nil
	}
	_ = os.Rename(from, to)
	return nil
}

func isDir(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.IsDir()
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

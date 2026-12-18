package config

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy/internal/platform/datadir"
)

// FileName is where the projects and endpoints live, beside the queue they
// submit to. Same path every binary reads, deliberately: two files would be two
// lists of the same projects, and a project missing from one of them is a
// request that resolves in chat and not in a terminal.
//
// It is here rather than at a composition root because every composition root
// reads it — cmd/cappy-worker, cmd/cappy and cmd/cappy-corpus — and "where the config
// file lives under the data root" is the same fact as "what the config file
// contains", which this package already owns. A second spelling of the string
// in a second `main` is the failure the paragraph above describes, arriving by
// copy rather than by configuration.
const FileName = "config.toml"

// LoadFromDataDir reads config.toml from cappy's data root.
//
// An absent file is not an error here: it means no project is configured,
// which the caller reports as a missing dependency naming the file to write.
// That distinction matters — "no config.toml" and "a config.toml I could not
// parse" are different things to tell an operator, and a single error would
// have said the second when it meant the first.
func LoadFromDataDir() (Config, error) {
	// The join is inline rather than an exported Path(): every caller that
	// reports an absent config file already holds the data root it resolved for
	// its own reasons and joins FileName itself, so a second way to spell one
	// path would have nothing choosing between them.
	root, err := datadir.Root()
	if err != nil {
		return Config{}, err
	}
	file := filepath.Join(root, FileName)
	if _, err := os.Stat(file); err != nil {
		if os.IsNotExist(err) {
			return Config{}, nil
		}
		return Config{}, fmt.Errorf("config: read %s: %w", file, err)
	}
	return Load(file)
}

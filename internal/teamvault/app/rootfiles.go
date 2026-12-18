package app

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/morris-frank/cappy/internal/teamvault/domain"
)

// RootFiles is the vault root as installing the team's shared files needs
// it: what the checkout carries under _root/, and the root around it. A read
// of an absent file is fs.ErrNotExist; a write replaces whatever is there.
type RootFiles interface {
	Source(name string) ([]byte, error)
	Root(name string) ([]byte, error)
	WriteRoot(name string, data []byte) error
	RemoveRoot(name string) error
}

// RootOutcome is what a pass changed in the root.
type RootOutcome struct {
	Written, Removed []string
}

// InstallRoot copies into the vault root each file the checkout's manifest
// lists, as domain.Manifest says, and removes one dropped from it only if
// the record says the desk installed it. A file that cannot be copied or
// removed is an error and stays as it was, the rest of the pass going on.
func InstallRoot(files RootFiles) (RootOutcome, error) {
	var out RootOutcome
	listed, err := readManifest(files.Source, domain.ManifestName)
	if err != nil {
		return out, err
	}
	installed, err := readManifest(files.Root, domain.RecordName)
	if err != nil {
		return out, fmt.Errorf("the desk's record of the vault root: %w", err)
	}
	var owned []string
	var errs []error
	for _, name := range listed.Paths {
		changed, err := install(files, name)
		switch {
		case err != nil:
			errs = append(errs, fmt.Errorf("install %s: %w", name, err))
			if slices.Contains(installed.Paths, name) {
				owned = append(owned, name)
			}
			continue
		case changed:
			out.Written = append(out.Written, name)
		}
		owned = append(owned, name)
	}
	for _, name := range listed.Dropped(installed) {
		if err := files.RemoveRoot(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, fmt.Errorf("remove %s: %w", name, err))
			owned = append(owned, name)
			continue
		}
		out.Removed = append(out.Removed, name)
	}
	slices.Sort(owned)
	if !slices.Equal(owned, installed.Paths) {
		record := strings.Join(owned, "\n")
		if record != "" {
			record += "\n"
		}
		if err := files.WriteRoot(domain.RecordName, []byte(record)); err != nil {
			errs = append(errs, fmt.Errorf("record what the desk installed: %w", err))
		}
	}
	return out, errors.Join(errs...)
}

// install copies one listed file into the root unless it already holds it.
func install(files RootFiles, name string) (bool, error) {
	data, err := files.Source(name)
	if err != nil {
		return false, err
	}
	have, err := files.Root(name)
	if err == nil && bytes.Equal(have, data) {
		return false, nil
	}
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, err
	}
	return true, files.WriteRoot(name, data)
}

// readManifest is an absent manifest as an empty one.
func readManifest(read func(string) ([]byte, error), name string) (domain.Manifest, error) {
	data, err := read(name)
	if errors.Is(err, fs.ErrNotExist) {
		return domain.Manifest{}, nil
	}
	if err != nil {
		return domain.Manifest{}, err
	}
	return domain.ParseManifest(data)
}

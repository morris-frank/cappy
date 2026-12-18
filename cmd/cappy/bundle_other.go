//go:build !darwin

package main

// mounts reads no mount table: only macOS translocates an app.
func mounts() ([]mount, error) { return nil, nil }

// unquarantine has nothing to remove: only macOS quarantines a download.
func unquarantine(string) error { return nil }

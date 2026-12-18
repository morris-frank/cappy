package main

import (
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/envfile"
	"github.com/morris-frank/cappy/internal/platform/oldnames"
)

// envFileName is the desk's own environment, under $HOME/.config/cappy/ as
// worker.env is the worker's. launchd hands `cappy watch` no shell and no
// .env, so without it CAPPY_WORKER_URL, CAPPY_WORKER_TOKEN, CAPPY_VAULT_*
// and CAPPY_CORPUS_* are unset at login; the plist `cappy install` writes
// stays credential-free and names nothing this file holds.
//
// Rejected: `launchctl setenv`, which hands CAPPY_CORPUS_TOKEN to every
// process in the login session; and the token in config.toml, because a
// credential is not a setting. What a file may hold is envfile's.
const envFileName = "cappy.env"

// loadEnvFile is envfile.Load over home's cappy.env, the old directory's
// after the new one's while a desk that could not be moved still has it.
func loadEnvFile(home string, lookup func(string) (string, bool), set func(string, string) error) error {
	for _, path := range oldnames.EnvFiles(home, envFileName) {
		if err := envfile.Load(path, lookup, set); err != nil {
			return err
		}
	}
	return nil
}

// hostedCorpus is the hosted `cappy-corpus serve`, where neither
// CAPPY_CORPUS_URL nor config.toml's [fetch] url names one; the token source
// adds /entra itself. Empty in source, stamped by release.yml from
// HOSTED_CORPUS_URL: an unstamped build names no corpus it was not told.
var hostedCorpus string

// deriveEnv fills, where unset, the two desk variables another already
// answers: the team vault's remote is serve's /vault.git, the serve
// CAPPY_CORPUS_URL names or else the hosted one, and the vault root is
// ~/vault. A stated value wins, and one stated empty is a choice, kept.
func deriveEnv(home string, lookup func(string) (string, bool), set func(string, string) error) error {
	if _, held := lookup(envVaultURL); !held {
		corpus, stated := lookup(envCorpusURL)
		if !stated {
			corpus = hostedCorpus
		}
		if strings.TrimSpace(corpus) != "" {
			if err := set(envVaultURL, strings.TrimRight(strings.TrimSpace(corpus), "/")+"/vault.git"); err != nil {
				return err
			}
		}
	}
	if _, held := lookup(envVaultDir); !held {
		return set(envVaultDir, filepath.Join(home, "vault"))
	}
	return nil
}

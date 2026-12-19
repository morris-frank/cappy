package main

import (
	"fmt"
	"net/http"
	"slices"
	"strings"

	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/iap"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// sharedReaderKinds are the only capture sources a shared reader — a shared
// worker's service account, [serve] shared_readers — is answered: what every
// teammate may share. An allow-list by the operator's decision of 2026-11-24:
// a service identity has no caller identity, so it reads everything shareable
// and nothing the attendee rule scopes. No meeting, and no Jamie, OneDrive,
// Teams, session, link or local file, nor a source added later until
// somebody writes its name here.
var sharedReaderKinds = []intakedomain.SourceKind{
	intakedomain.SourceKindFeed,
	intakedomain.SourceKindLiterature,
	intakedomain.SourceKindZotero,
	intakedomain.SourceKindHubSpot,
	intakedomain.SourceKindSlack,
}

// sharedReaders is [serve] shared_readers, lowercased, each a Google service
// account: a person's address would read narrower than the attendee rule
// gives them, and that is a mistake in the config, so it is exit 2.
func sharedReaders(stated config.Serve) ([]string, error) {
	var accounts []string
	for _, account := range stated.SharedReaders {
		account = strings.ToLower(strings.TrimSpace(account))
		if !strings.HasSuffix(account, ".gserviceaccount.com") {
			return nil, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s's [serve] shared_readers names %q, which is no service account", config.FileName, account))
		}
		accounts = append(accounts, account)
	}
	return accounts, nil
}

// sharedReader is whether reader is a shared worker's, read past every
// other rule: no grant of a person's widens it.
func (p teamCorpus) sharedReader(reader string) bool {
	return slices.Contains(p.shared, strings.ToLower(strings.TrimSpace(reader)))
}

// sharedReaderIdentifier is next, admitting beside it the shared readers'
// service accounts on the REST API's reads, the release mirror (serve_dist.go),
// the team vault's fetch and their own agent sessions' upload alone: no page,
// form, other upload or push. A worker's session is held as its account's,
// which sharedReaderKinds never reads back, so a corpus-admin alone reads it.
type sharedReaderIdentifier struct {
	next     corpusapp.Identifier
	verifier *iap.Verifier
	accounts []string
}

func (s sharedReaderIdentifier) Identify(r *http.Request) (string, error) {
	reader, err := s.next.Identify(r)
	if err == nil || !sharedReaderRoute(r) {
		return reader, err
	}
	return s.verifier.IdentifyAccount(r, s.accounts...)
}

func sharedReaderRoute(r *http.Request) bool {
	return r.Method == http.MethodGet && (strings.HasPrefix(r.URL.Path, corpusapp.Prefix+"/") || strings.HasPrefix(r.URL.Path, distPath)) ||
		vaultService(r, vaultPath) == "git-upload-pack" ||
		r.Method == http.MethodPost && r.URL.Path == sessionUploadPath
}

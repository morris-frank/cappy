package main

import (
	"errors"
	"os"

	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/runtime"
)

// Where cappy keeps things, and how it is told to keep them somewhere else.
//
// Setting a bucket is the whole of the hosted configuration. Nothing else in
// cappy asks which backend it got: the two stores below are the only place that
// decision is made, and every adapter takes one. The bucket variable's name is
// owned by platform/runtime, which reads the same signal to resolve the Job
// profile — one name, so the store and the profile cannot come to disagree
// about what "hosted" is spelled.
//
// dataStore is the *second* copy of this wiring — cmd/cappy-worker's is the other,
// and cmd/noteblock's was a third until the speech fold deleted that binary.
// The cost is the same at two as it was at three: the run log is one store
// shared by both, so every copy has to agree about the bucket, the prefix and
// the token source or the estate quietly grows a second run log. They agree
// because all four names are owned by internal/platform/runtime rather than
// spelled here — CAPPY_GCS_BASE_URL and CAPPY_GCS_TOKEN were the two that were
// not, until the fold that removed the third copy promoted them as well.
//
// The survey for this split recommended promoting it to
// `objectstore.FromEnvironment()`. That exact move does not compile:
// internal/platform/objectstore/gcs and .../localfs both import
// internal/platform/objectstore to implement Store, so the parent package
// cannot import them back. A *sibling* — internal/platform/objectstore/storeenv,
// importing gcs, localfs, datadir and runtime — does compile and is the shape
// a promotion would take; nothing in .golangci.yml forbids it, since the
// `platform` rule denies bounded contexts to platform and not platform to
// platform. It is not done here because it is a decision with its own argument
// rather than part of a commit that moves files, and a rename diff is the worst
// place to hide a behaviour change.
//
// **What should trigger doing it is the next edit to either copy, not a third
// one.** Two is already past the point where they can disagree silently: an
// override added to cappy-worker's switch and not to this one gives the terminal
// and the hosted sweep two credential paths into one run log, and the only
// symptom is a `runs` listing that looks clean because the other half of the
// history is in a bucket nobody is reading. Promoting the four variable names
// removes the way that has actually happened; the rest of the switch — the
// order the token sources are tried in — is still a fact about this commit
// rather than a property anything enforces.
//
// noteStore does not travel: a workstation's refresh publishes through it and
// nothing else in the estate should, so it must not become general machinery.
const (
	envBucket = runtime.EnvBucket
	envPrefix = runtime.EnvPrefix

	// The overrides a run needs when it is not on a Google runtime, bound
	// rather than spelled for the reason the bucket and the prefix are: a
	// private endpoint is a legitimate destination, and a copy of this wiring
	// pointed at a different one is invisible until the two run logs diverge.
	envGCSBaseURL = runtime.EnvGCSBaseURL
	envGCSToken   = runtime.EnvGCSToken
)

// defaultPrefix keeps one bucket usable by more than one cappy, and keeps
// cappy's keys from colliding with whatever else a shared bucket holds. Owned by
// platform/runtime, because a second composition root that took custody into the
// same bucket under a second spelling of "mario/" would create a second,
// invisible archive.
const defaultPrefix = runtime.DefaultPrefix

// dataStore is where captures, documents, run records and the watermark live:
// the data root locally, the bucket when hosted.
func dataStore() (objectstore.Store, error) {
	if bucket := os.Getenv(envBucket); bucket != "" {
		return bucketStore(bucket), nil
	}

	root, err := datadir.Root()
	if err != nil {
		return nil, err
	}
	return localfs.New(root), nil
}

// noteStore is where published Markdown lives: the operator's vault, and
// nowhere when custody is a bucket (nil). Capture and publication run in two
// places: `cappy capture render` renders what the desk copied into a vault, and
// nothing reads a note in the bucket, so the ones hosted assembly wrote there
// were strays at meetings/'s root.
// An empty vaultDir is a caller publishing none (reassembleMeetings); a
// caller that needs one refuses an unset CAPPY_VAULT_DIR itself (vaultRoot).
func noteStore(vaultDir string) (objectstore.Store, error) {
	if os.Getenv(envBucket) != "" || vaultDir == "" {
		return nil, nil
	}
	return localfs.New(vaultDir), nil
}

func bucketStore(bucket string) objectstore.Store {
	prefix := defaultPrefix
	if stated, ok := os.LookupEnv(envPrefix); ok {
		// An explicitly empty prefix is a choice — a bucket dedicated to cappy
		// — and is not the same as an unset one.
		prefix = stated
	}
	return prefixedBucketStore(bucket, prefix)
}

// prefixedBucketStore is bucketStore under a prefix its caller resolved:
// fetch's, which config.toml may state.
// hostedBucket is hosted custody as a workstation reaches it: config.toml's
// [fetch] bucket under its prefix, as the operator's own Google login.
func hostedBucket() (objectstore.Store, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, err
	}
	if cfg.Fetch.Bucket == "" {
		return nil, cli.NewExitError(cli.ExitDependencyUnavailable, errors.New(config.FileName+" has no [fetch] bucket"))
	}
	prefix := runtime.DefaultPrefix
	if cfg.Fetch.Prefix != nil {
		prefix = *cfg.Fetch.Prefix
	}
	return prefixedBucketStore(cfg.Fetch.Bucket, prefix), nil
}

func prefixedBucketStore(bucket, prefix string) objectstore.Store {
	opts := []gcs.Option{gcs.WithPrefix(prefix)}
	if base := os.Getenv(envGCSBaseURL); base != "" {
		opts = append(opts, gcs.WithBaseURL(base))
	}
	tokens := googleTokens()
	opts = append(opts, gcs.WithTokenSource(tokens))
	if runtime.Detect() != runtime.Workstation {
		// Hosted, the job signs a URL to a document a converter fetches as
		// itself, through IAM Credentials' signBlob. A workstation's user login
		// names no service account to sign as, so it offers none.
		opts = append(opts, gcs.WithSigner(gcs.NewIAMSigner(tokens)))
	}
	return gcs.New(bucket, opts...)
}

// googleTokens is the credential the bucket is read with.
//
// The metadata server is the default and stays the default: a hosted run
// carries no credential of its own, which is the reason to host it on a
// Google runtime at all.
//
// A workstation has no metadata server, and the two ways round it are not
// equivalent. A pasted token lasts an hour, which is fine for a command and
// useless for a backfill that runs longer than one; application default
// credentials refresh themselves. So an explicit token still wins where one
// is given — a person testing against a real bucket says what they mean —
// and otherwise the profile decides.
func googleTokens() gcs.TokenSource {
	switch {
	case os.Getenv(envGCSToken) != "":
		return gcs.StaticTokens(os.Getenv(envGCSToken))
	case runtime.Detect() == runtime.Workstation:
		return gcs.NewUserTokens()
	default:
		return gcs.NewMetadataTokens()
	}
}

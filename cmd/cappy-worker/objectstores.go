package main

import (
	"os"
	"path/filepath"

	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/gcs"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
)

// Where cappy keeps things, and how it is told to keep them somewhere else.
//
// Setting a bucket is the whole of the hosted configuration. Nothing else in
// cappy asks which backend it got: the two stores below are the only place that
// decision is made, and every adapter takes one. The bucket variable's name is
// owned by platform/runtime, which reads the same signal to resolve the Job
// profile — one name, so the store and the profile cannot come to disagree
// about what "hosted" is spelled.
const (
	envBucket = runtime.EnvBucket
	envPrefix = runtime.EnvPrefix

	// The overrides a run needs when it is not on a Google runtime. Owned by
	// platform/runtime for the same reason the bucket and the prefix are: two
	// composition roots build this store, and a name spelled here rather than
	// bound would be a name the other one could come to spell differently.
	envGCSBaseURL = runtime.EnvGCSBaseURL
	envGCSToken   = runtime.EnvGCSToken
)

// defaultPrefix keeps one bucket usable by more than one cappy, and keeps
// cappy's keys from colliding with whatever else a shared bucket holds. Owned by
// platform/runtime, because a second composition root that took custody into the
// same bucket under a second spelling of "mario/" would create a second,
// invisible archive.
const defaultPrefix = runtime.DefaultPrefix

// dataStore is where run records live: the data root locally, the bucket when
// hosted. Captures, meeting documents and the watermark live there too and are
// written by cmd/cappy-corpus, which carries its own copy of this wiring — see
// the note there about what the two copies have to agree on. It was three
// until `speak` and `transcribe` came back here and cmd/noteblock's copy went
// with the binary.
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

// runLogDir is the directory dataStore keeps the run log in under dataDir,
// "" where dataStore is a bucket and the run log no directory on this disk.
func runLogDir(dataDir string) string {
	if os.Getenv(envBucket) != "" {
		return ""
	}
	return filepath.Join(dataDir, runstore.Dir)
}

func bucketStore(bucket string) objectstore.Store {
	prefix := defaultPrefix
	if stated, ok := os.LookupEnv(envPrefix); ok {
		// An explicitly empty prefix is a choice — a bucket dedicated to cappy
		// — and is not the same as an unset one.
		prefix = stated
	}
	opts := []gcs.Option{gcs.WithPrefix(prefix)}
	if base := os.Getenv(envGCSBaseURL); base != "" {
		opts = append(opts, gcs.WithBaseURL(base))
	}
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
	switch {
	case os.Getenv(envGCSToken) != "":
		opts = append(opts, gcs.WithTokenSource(gcs.StaticTokens(os.Getenv(envGCSToken))))
	case runtime.Detect() == runtime.Workstation:
		opts = append(opts, gcs.WithTokenSource(gcs.NewUserTokens()))
	default:
		opts = append(opts, gcs.WithTokenSource(gcs.NewMetadataTokens()))
	}
	return gcs.New(bucket, opts...)
}

package main

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/datadir"
)

// workerChoiceFile is the one thing the switch writes: the name of the
// worker cappy sends to, beside config.toml and never in it. A choice is
// where this desk sends and nothing else — no worker is stopped, no work
// moves, and another desk's choice is its own.
const workerChoiceFile = "cappy-worker"

// workerTarget is one worker cappy can send to.
type workerTarget struct {
	name string
	base *url.URL
	// iap is a hosted worker, the one kind sent the dev's token.
	iap bool
}

// String is the worker as a message names it: by url alone where the url
// is its only name, as a pinned one's is.
func (t workerTarget) String() string {
	if t.name == t.base.Host {
		return "at " + t.base.String()
	}
	return t.name + " at " + t.base.String()
}

// local is a worker on this machine's loopback.
func (t workerTarget) local() bool {
	ip := net.ParseIP(t.base.Hostname())
	return t.base.Hostname() == "localhost" || (ip != nil && ip.IsLoopback())
}

// workerSet is every worker cappy can send to, and where its choice is kept.
// CAPPY_WORKER_URL pins one, and a pinned set has no choice to make.
type workerSet struct {
	listed []workerTarget
	pinned bool
	choice string
}

// newWorkerSet is CAPPY_WORKER_URL's worker where set, else config.toml's
// [[workers]], else the hosted worker alone. Deliberately absent: an implicit
// local worker on loopback, which existed for a Mac running its own cappy-worker
// until the operator's 2026-10-31 decision that a desk is cappy alone; a local
// worker is one config.toml lists, and listing one brings it back.
func newWorkerSet(getenv func(string) string, listed []config.Worker, choice string) (workerSet, error) {
	if raw := strings.TrimSpace(getenv(envWorkerURL)); raw != "" {
		base, err := workerURL(envWorkerURL, raw)
		if err != nil {
			return workerSet{}, err
		}
		// The pinned worker takes the token as it always has: whoever set the
		// variable named both.
		return workerSet{listed: []workerTarget{{name: base.Host, base: base, iap: true}}, pinned: true}, nil
	}
	set := workerSet{choice: choice}
	for _, w := range listed {
		base, err := workerURL("config.toml's worker "+w.Name, w.URL)
		if err != nil {
			return workerSet{}, err
		}
		if w.Name == "" {
			return workerSet{}, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("config.toml lists a worker at %s with no name", w.URL))
		}
		set.listed = append(set.listed, workerTarget{name: w.Name, base: base, iap: w.IAP})
	}
	if len(set.listed) == 0 {
		if hostedWorker == "" {
			return workerSet{}, cli.NewExitError(cli.ExitDependencyUnavailable, fmt.Errorf("no worker: %s is unset, config.toml lists none, and this build was stamped with no hosted worker", envWorkerURL))
		}
		hosted, _ := url.Parse(hostedWorker)
		set.listed = []workerTarget{{name: "hosted", base: hosted, iap: true}}
	}
	return set, nil
}

func workerURL(who, raw string) (*url.URL, error) {
	base, err := url.Parse(strings.TrimRight(strings.TrimSpace(raw), "/"))
	if err != nil || (base.Scheme != "http" && base.Scheme != "https") || base.Host == "" {
		return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("%s=%q is not a worker's http or https url", who, raw))
	}
	return base, nil
}

// active is the chosen worker, read each time so a switch made by another
// cappy reaches this one: a choice naming no listed worker, or none made, is
// the first listed.
func (s workerSet) active() workerTarget {
	if s.pinned || s.choice == "" {
		return s.listed[0]
	}
	raw, err := os.ReadFile(s.choice)
	if err != nil {
		return s.listed[0]
	}
	if t, ok := s.named(strings.TrimSpace(string(raw))); ok {
		return t
	}
	return s.listed[0]
}

func (s workerSet) named(name string) (workerTarget, bool) {
	for _, t := range s.listed {
		if t.name == name {
			return t, true
		}
	}
	return workerTarget{}, false
}

// next is the worker after the active one, wrapping.
func (s workerSet) next() workerTarget {
	at := s.active()
	for i, t := range s.listed {
		if t.name == at.name {
			return s.listed[(i+1)%len(s.listed)]
		}
	}
	return s.listed[0]
}

func (s workerSet) names() []string {
	out := make([]string, 0, len(s.listed))
	for _, t := range s.listed {
		out = append(out, t.name)
	}
	return out
}

// switchTo writes the choice and nothing else.
func (s workerSet) switchTo(name string) (workerTarget, error) {
	if s.pinned {
		return workerTarget{}, cli.NewExitError(cli.ExitConflict,
			fmt.Errorf("%s pins cappy to %s; unset it to switch between config.toml's workers", envWorkerURL, s.listed[0].base))
	}
	t, ok := s.named(name)
	if !ok {
		return workerTarget{}, cli.NewExitError(cli.ExitInvalidInvocation,
			fmt.Errorf("no worker named %q; config.toml's [[workers]] lists %s", name, strings.Join(s.names(), ", ")))
	}
	if err := os.MkdirAll(filepath.Dir(s.choice), 0o700); err != nil {
		return workerTarget{}, err
	}
	if err := atomicfile.Replace(s.choice, []byte(t.name+"\n"), 0o600); err != nil {
		return workerTarget{}, fmt.Errorf("worker: keep the choice: %w", err)
	}
	return t, nil
}

// loadWorkerSet is the set as this machine configures it.
func loadWorkerSet(getenv func(string) string) (workerSet, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil && strings.TrimSpace(getenv(envWorkerURL)) == "" {
		return workerSet{}, cli.NewExitError(cli.ExitDependencyUnavailable, err)
	}
	choice, err := datadir.Path(workerChoiceFile)
	if err != nil {
		return workerSet{}, err
	}
	return newWorkerSet(getenv, cfg.Workers, choice)
}

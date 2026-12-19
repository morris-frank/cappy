// Package app is the team vault as a desk keeps it: a checkout of `cappy-corpus
// serve`'s git remote, committed, pulled and pushed with nobody typing git.
//
// The rules are this package's and the git is the checkout adapter's: what
// a merge keeps, what a conflict copy is called, which desk wrote a commit
// and when an edit has settled. A conflict never leaves markers in a note:
// the remote's version stays at its path, the local one is kept beside it
// under a name that says so, and both are committed, so nothing anybody
// wrote is lost and nothing half-merged is ever read as a note.
package app

import (
	"context"
	"errors"
	"fmt"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Tree is a commit's files, path to content id; an absent path is no file.
// The id is opaque here and carries whatever makes two entries differ,
// a link's mode included.
type Tree map[string]string

// Merged is a three-way merge's result: every file, and the paths among them
// that are conflict copies made by this merge.
type Merged struct {
	Files  Tree
	Copies []string
}

// Merge joins local and remote from their base: each path takes the side
// that changed it, and where both did, differently, the remote's version
// (an absence included) stays at the path and the local one, if any, is
// kept beside it as a conflict copy named for at's day.
func Merge(base, local, remote Tree, at time.Time) Merged {
	m := Merged{Files: Tree{}}
	var conflicted []string
	for _, p := range union(base, local, remote) {
		b, inBase := base[p]
		l, inLocal := local[p]
		r, inRemote := remote[p]
		switch {
		case inLocal == inRemote && l == r:
			if inLocal {
				m.Files[p] = l
			}
		case inLocal == inBase && l == b:
			if inRemote {
				m.Files[p] = r
			}
		case inRemote == inBase && r == b:
			if inLocal {
				m.Files[p] = l
			}
		default:
			if inRemote {
				m.Files[p] = r
			}
			if inLocal {
				conflicted = append(conflicted, p)
			}
		}
	}
	for _, p := range conflicted {
		copyPath := conflictName(p, at, 1)
		for n := 2; m.Files[copyPath] != ""; n++ {
			copyPath = conflictName(p, at, n)
		}
		m.Files[copyPath] = local[p]
		m.Copies = append(m.Copies, copyPath)
	}
	return m
}

func union(trees ...Tree) []string {
	var paths []string
	for _, t := range trees {
		for p := range t {
			paths = append(paths, p)
		}
	}
	slices.Sort(paths)
	return slices.Compact(paths)
}

// conflictName is '<name> (conflict <date>)<ext>' beside p, numbered from
// the second of a day.
func conflictName(p string, at time.Time, n int) string {
	dir, file := path.Split(p)
	ext := path.Ext(file)
	label := at.Format("2006-01-02")
	if n > 1 {
		label = fmt.Sprintf("%s %d", label, n)
	}
	return dir + strings.TrimSuffix(file, ext) + " (conflict " + label + ")" + ext
}

var conflictCopy = regexp.MustCompile(` \(conflict \d{4}-\d{2}-\d{2}( \d+)?\)(\.[^/ ]*)?$`)

// ConflictCopies are the paths among paths a merge kept beside a conflict,
// still there until somebody deletes them.
func ConflictCopies(paths []string) []string {
	var copies []string
	for _, p := range paths {
		if conflictCopy.MatchString(p) {
			copies = append(copies, p)
		}
	}
	return copies
}

// A desk's commits are not described — what changed is the diff — and their
// message names only the machine, which is how a second desk keeping the
// same person's checkout is noticed.
const deskPrefix = "cappy: "

// Message is the commit message of desk's sync.
func Message(desk string) string { return deskPrefix + desk }

// DeskOf is the desk a sync's message names, and false for any other message.
func DeskOf(message string) (string, bool) {
	line, _, _ := strings.Cut(message, "\n")
	desk, ok := strings.CutPrefix(strings.TrimSpace(line), deskPrefix)
	return desk, ok && desk != ""
}

// Identity is who commits — the address `cappy-corpus serve` verifies, since
// it takes a push only of the caller's own commits — and from which desk.
type Identity struct {
	Email string
	Desk  string
	// Name is the person's full name as their sign-in gives it, stamped as
	// the owner of each note they add (domain.StampAuthor); empty, as for a
	// service account, stamps nothing.
	Name string
}

// Arrival is a commit a pull brought in.
type Arrival struct {
	Author  string
	Message string
}

// Pulled is what a pull did: the commits it brought and the conflict copies
// it made.
type Pulled struct {
	Arrived []Arrival
	Copies  []string
}

// ErrBehind is a push the remote refused because it moved since the pull.
var ErrBehind = errors.New("the team vault moved since the last pull")

// Checkout is the local clone, declared beside its consumer.
type Checkout interface {
	// Commit records every change in the working tree, false when there
	// was none.
	Commit(ctx context.Context, message string, at time.Time) (bool, error)
	// Pull fetches main and joins it, by fast-forward or by Merge.
	Pull(ctx context.Context, at time.Time) (Pulled, error)
	// Push sends main, false when the remote already had it, ErrBehind
	// when the remote moved first.
	Push(ctx context.Context) (bool, error)
}

// Outcome is one sync.
type Outcome struct {
	Committed, Pushed bool
	Copies            []string
	// OtherDesks are desks of the same person whose commits arrived.
	OtherDesks []string
}

// Sync commits what changed, pulls, and pushes, pulling once more if the
// remote moved in between.
func Sync(ctx context.Context, c Checkout, me Identity, at time.Time) (Outcome, error) {
	var out Outcome
	committed, err := c.Commit(ctx, Message(me.Desk), at)
	if err != nil {
		return out, fmt.Errorf("teamvault: commit: %w", err)
	}
	out.Committed = committed
	for attempt := 0; ; attempt++ {
		pulled, err := c.Pull(ctx, at)
		if err != nil {
			return out, fmt.Errorf("teamvault: pull: %w", err)
		}
		out.Copies = append(out.Copies, pulled.Copies...)
		for _, a := range pulled.Arrived {
			desk, ok := DeskOf(a.Message)
			if ok && desk != me.Desk && strings.EqualFold(a.Author, me.Email) && !slices.Contains(out.OtherDesks, desk) {
				out.OtherDesks = append(out.OtherDesks, desk)
			}
		}
		pushed, err := c.Push(ctx)
		if errors.Is(err, ErrBehind) && attempt == 0 {
			continue
		}
		if err != nil {
			return out, fmt.Errorf("teamvault: push: %w", err)
		}
		out.Pushed = pushed
		return out, nil
	}
}

// Settle says when a working tree that changed has held still for Quiet: it
// is handed the tree's fingerprint on every look, and is due once per
// change. The first look is the baseline, not a change.
type Settle struct {
	Quiet time.Duration

	seen    bool
	last    string
	changed time.Time
	pending bool
}

// Seen takes fingerprint as the tree's state without counting it as a change: the
// tree a sync itself wrote.
func (s *Settle) Seen(fingerprint string) {
	s.seen, s.last, s.pending = true, fingerprint, false
}

// Pending reports a change seen and not yet quiet for Quiet: an edit still
// being made, which a pull on its interval does not commit half-way.
func (s *Settle) Pending() bool { return s.pending }

// Due reports whether the tree, fingerprinted at now, is settled
// after a change not yet reported.
func (s *Settle) Due(fingerprint string, now time.Time) bool {
	if !s.seen {
		s.seen, s.last = true, fingerprint
		return false
	}
	if fingerprint != s.last {
		s.last, s.changed, s.pending = fingerprint, now, true
		return false
	}
	if s.pending && now.Sub(s.changed) >= s.Quiet {
		s.pending = false
		return true
	}
	return false
}

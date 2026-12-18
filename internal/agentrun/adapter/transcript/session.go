package transcript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/claudeproj"
	"github.com/morris-frank/cappy/internal/platform/kernel/agentlog"
)

// Locate answers with the transcript of the session a recorded launch ran.
//
// A run that recorded its session is joined by it exactly: the vendor names a
// session's file after its id, so the answer is that file under any root's
// projects, or nothing. A recorded session whose file is gone, or that is not
// a Claude Code session at all, has none, and the window below is never asked
// for a stand-in — what it found would be another session's.
//
// A run without one — every record written before runs carried it, and a
// launch whose id could not be minted — is the one thing in this package that
// is an INFERENCE rather than a reading, made from what both sides do carry:
// the working directory, which is the run's first git ref, and the window
// between the run's own two timestamps.
//
// That join is not unique and is not claimed to be. Two agents in one
// directory inside one window are two candidates, and the newest is answered
// with; a launch whose directory has since been removed, or whose transcript
// the vendor has pruned, has no candidate at all and is reported as having
// none rather than as having failed. A caller must present what comes back as
// the transcript cappy believes belongs to the launch, never as the launch's
// own record.
func (r *Reader) Locate(session agentlog.Identity, workDir string, from, to time.Time) (string, bool) {
	if session.SessionID != "" {
		return r.recorded(session)
	}
	if workDir == "" || from.IsZero() {
		return "", false
	}
	// A transcript is appended to while the session runs, so the file's last
	// write lands at or after the launch ended. The slack either side absorbs
	// a clock that is not the filesystem's and a final flush after the process
	// was reaped.
	if to.Before(from) {
		to = from
	}
	earliest, latest := from.Add(-locateSlack), to.Add(locateSlack)

	best, bestAt := "", time.Time{}
	encoded := claudeproj.Dir(workDir)
	for _, root := range r.roots {
		if root == "" {
			continue
		}
		dirs, err := os.ReadDir(filepath.Join(root, "projects"))
		if err != nil {
			continue
		}
		for _, dir := range dirs {
			if !dir.IsDir() || !claudeproj.UnderEncoded(dir.Name(), encoded) {
				continue
			}
			files, err := os.ReadDir(filepath.Join(root, "projects", dir.Name()))
			if err != nil {
				continue
			}
			for _, file := range files {
				if !strings.HasSuffix(file.Name(), ".jsonl") {
					continue
				}
				info, err := file.Info()
				if err != nil {
					continue
				}
				at := info.ModTime()
				if at.Before(earliest) || at.After(latest) || !at.After(bestAt) {
					continue
				}
				best, bestAt = filepath.Join(root, "projects", dir.Name(), file.Name()), at
			}
		}
	}
	return best, best != ""
}

// recorded is a recorded session's own file, in whichever directory it ran.
func (r *Reader) recorded(session agentlog.Identity) (string, bool) {
	id := session.SessionID
	if session.Harness != agentlog.HarnessClaudeCode || id != filepath.Base(id) || strings.HasPrefix(id, ".") || strings.ContainsAny(id, `*?[\`) {
		return "", false
	}
	for _, root := range r.roots {
		if root == "" {
			continue
		}
		paths, err := filepath.Glob(filepath.Join(root, "projects", "*", id+".jsonl"))
		if err != nil {
			continue
		}
		for _, path := range paths {
			if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
				return path, true
			}
		}
	}
	return "", false
}

// Named answers with the transcript of the session cappy chose the id of and
// ran in workDir. Unlike Locate this is no inference: the vendor names a
// session's file after its id, under the directory it ran in, so the answer is
// that file or nothing. An id that is not one path segment names nothing.
func (r *Reader) Named(workDir, session string) (string, bool) {
	if workDir == "" || session == "" || session != filepath.Base(session) || strings.HasPrefix(session, ".") {
		return "", false
	}
	for _, root := range r.roots {
		if root == "" {
			continue
		}
		path := filepath.Join(root, "projects", claudeproj.Dir(workDir), session+".jsonl")
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			return path, true
		}
	}
	return "", false
}

// locateSlack is how far outside a run's own window a transcript's last write
// may sit and still be that run's. It is generous on purpose: the cost of
// being wide is a candidate that loses to a nearer one, and the cost of being
// narrow is a launch that silently has no transcript.
const locateSlack = 2 * time.Minute

// Tail reads the last limit turns of a transcript's own conversation that
// have something to show — agentlog.Turn's Brief — without its sidechains.
//
// The tail rather than the head, because a launch that is over is read for how
// it ended — a finished report, or the words an agent gave up with.
//
// This is the one place in this package that reads what was SAID rather than
// what was spent, and the distinction is deliberate rather than incidental:
// Usage keeps no field a conversation could land in, because its answers
// travel into a pacing reading and a board that is redrawn every second.
// These are read on demand, for one screen, for one selected launch, and go
// nowhere else — they are never recorded, never logged, and never reach a
// run. A caller that wanted to keep them would be taking custody of an
// agent's working session, which is a decision nothing here makes.
func Tail(path string, limit int) ([]agentlog.Turn, error) {
	if limit <= 0 {
		return nil, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("transcript: open %s: %w", path, err)
	}
	defer func() { _ = file.Close() }()

	read, err := agentlog.ParseClaude(path, file)
	if err != nil {
		return nil, fmt.Errorf("transcript: %w", err)
	}
	var shown []agentlog.Turn
	for _, turn := range read.Main() {
		if turn.Brief() != "" {
			shown = append(shown, turn)
		}
	}
	return shown[max(0, len(shown)-limit):], nil
}

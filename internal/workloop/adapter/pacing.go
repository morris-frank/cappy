package adapter

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/morris-frank/cappy/internal/platform/atomicfile"
	"github.com/morris-frank/cappy/internal/workloop/domain"
)

// The nine files the loop's pacing lives in, under the loop's log directory.
// The names and the formats are the shell's and are kept exactly: one line
// each, a count or epoch seconds, `waves` a date and a count, and
// `hold-reason` the words a hold was written with, `hold-by` `operator`
// when the operator wrote it. Nothing here
// may make them harder to read with cat: an operator reads them by hand.
const (
	wavesFile      = "waves"
	emptyWavesFile = "empty-waves"
	holdUntilFile  = "hold-until"
	holdReasonFile = "hold-reason"
	holdByFile     = "hold-by"
	boostUntilFile = "boost-until"
	boostCapFile   = "boost-cap"
	planOwedFile   = "plan-owed"
	askedLowFile   = "asked-low"
)

// operatorHold is hold-by's one word.
const operatorHold = "operator"

// PacingFiles is the loop's pacing state on disk.
type PacingFiles struct{ Dir string }

// Read reads the state. A file that is absent or holds something that is not
// a number reads as zero, which is what the shell did: an empty file is what
// a reset wrote before it wrote a zero, and a hold nobody can read is no hold.
// Only a file that could not be read at all is an error.
func (f PacingFiles) Read(ctx context.Context) (domain.Pacing, error) {
	if err := ctx.Err(); err != nil {
		return domain.Pacing{}, err
	}
	var p domain.Pacing
	waves, err := f.line(wavesFile)
	if err != nil {
		return p, err
	}
	if day, count, ok := strings.Cut(waves, " "); ok {
		if n, ok := count0(count); ok {
			p.Day, p.Waves = day, n
		}
	}
	for _, field := range []struct {
		name string
		into *int
	}{{emptyWavesFile, &p.EmptyWaves}, {boostCapFile, &p.BoostCap}} {
		text, err := f.line(field.name)
		if err != nil {
			return p, err
		}
		*field.into, _ = count0(text)
	}
	if p.HoldReason, err = f.line(holdReasonFile); err != nil {
		return p, err
	}
	by, err := f.line(holdByFile)
	if err != nil {
		return p, err
	}
	p.HeldByOperator = by == operatorHold
	for _, field := range []struct {
		name string
		into *time.Time
	}{{holdUntilFile, &p.HoldUntil}, {boostUntilFile, &p.BoostUntil}, {planOwedFile, &p.PlanOwed}, {askedLowFile, &p.AskedLow}} {
		text, err := f.line(field.name)
		if err != nil {
			return p, err
		}
		if secs, ok := count0(text); ok && secs > 0 {
			*field.into = time.Unix(int64(secs), 0)
		}
	}
	return p, nil
}

// Update reads the state, applies change, and writes back only the files the
// change touched — so a hold written between this read and this write by
// another pass survives a change that was only ever about the wave count.
// Each file is replaced atomically; a cleared expiry or cap is a removed file,
// which is what the shell's `rm -f` meant.
func (f PacingFiles) Update(ctx context.Context, change func(domain.Pacing) domain.Pacing) (domain.Pacing, error) {
	before, err := f.Read(ctx)
	if err != nil {
		return before, err
	}
	after := change(before)
	writes := []struct {
		name      string
		changed   bool
		text      string
		isCleared bool
	}{
		{
			wavesFile, before.Day != after.Day || before.Waves != after.Waves,
			after.Day + " " + strconv.Itoa(after.Waves), after.Day == "",
		},
		{emptyWavesFile, before.EmptyWaves != after.EmptyWaves, strconv.Itoa(after.EmptyWaves), false},
		{holdUntilFile, !before.HoldUntil.Equal(after.HoldUntil), epoch(after.HoldUntil), after.HoldUntil.IsZero()},
		{holdReasonFile, before.HoldReason != after.HoldReason, after.HoldReason, after.HoldReason == ""},
		{holdByFile, before.HeldByOperator != after.HeldByOperator, operatorHold, !after.HeldByOperator},
		{boostUntilFile, !before.BoostUntil.Equal(after.BoostUntil), epoch(after.BoostUntil), after.BoostUntil.IsZero()},
		{boostCapFile, before.BoostCap != after.BoostCap, strconv.Itoa(after.BoostCap), after.BoostCap == 0},
		{planOwedFile, !before.PlanOwed.Equal(after.PlanOwed), epoch(after.PlanOwed), after.PlanOwed.IsZero()},
		{askedLowFile, !before.AskedLow.Equal(after.AskedLow), epoch(after.AskedLow), after.AskedLow.IsZero()},
	}
	for _, w := range writes {
		if !w.changed {
			continue
		}
		path := filepath.Join(f.Dir, w.name)
		if w.isCleared {
			if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return before, fmt.Errorf("workloop: pacing state: %w", err)
			}
			continue
		}
		if err := os.MkdirAll(f.Dir, 0o755); err != nil {
			return before, fmt.Errorf("workloop: pacing state: %w", err)
		}
		if err := atomicfile.Replace(path, []byte(w.text+"\n"), 0o644); err != nil {
			return before, fmt.Errorf("workloop: pacing state: %w", err)
		}
	}
	return after, nil
}

func (f PacingFiles) line(name string) (string, error) {
	data, err := os.ReadFile(filepath.Join(f.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("workloop: pacing state: %w", err)
	}
	return strings.TrimSpace(string(data)), nil
}

// count0 reads a non-negative decimal, the only number any of the files hold.
func count0(text string) (int, bool) {
	n, err := strconv.Atoi(text)
	if err != nil || n < 0 {
		return 0, false
	}
	return n, true
}

func epoch(t time.Time) string { return strconv.FormatInt(t.Unix(), 10) }

// ChainStateFiles is the chain's phase on disk: domain.ChainStateFile under the
// loop's log directory, one line of `phase pid at [until]` with the times in
// epoch seconds, replaced whole at each transition.
type ChainStateFiles struct{ Dir string }

func (f ChainStateFiles) path() string { return filepath.Join(f.Dir, domain.ChainStateFile) }

// Record writes state as this process's.
func (f ChainStateFiles) Record(ctx context.Context, state domain.ChainState) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	line := fmt.Sprintf("%s %d %s", state.Phase, os.Getpid(), epoch(state.At))
	if !state.Until.IsZero() {
		line += " " + epoch(state.Until)
	}
	if err := os.MkdirAll(f.Dir, 0o755); err != nil {
		return fmt.Errorf("workloop: chain state: %w", err)
	}
	if err := atomicfile.Replace(f.path(), []byte(line+"\n"), 0o644); err != nil {
		return fmt.Errorf("workloop: chain state: %w", err)
	}
	return nil
}

// Read reads the recorded state. An absent file is the zero state, which is
// unknown; a line that does not parse is unknown too, never a guess at part
// of it.
func (f ChainStateFiles) Read(ctx context.Context) (domain.ChainState, error) {
	if err := ctx.Err(); err != nil {
		return domain.ChainState{}, err
	}
	data, err := os.ReadFile(f.path())
	if errors.Is(err, fs.ErrNotExist) {
		return domain.ChainState{}, nil
	}
	if err != nil {
		return domain.ChainState{}, fmt.Errorf("workloop: chain state: %w", err)
	}
	fields := strings.Fields(string(data))
	if len(fields) < 3 || len(fields) > 4 {
		return domain.ChainState{}, nil
	}
	pid, okPID := count0(fields[1])
	at, okAt := count0(fields[2])
	if !okPID || !okAt {
		return domain.ChainState{}, nil
	}
	phase := domain.Phase(fields[0])
	if phase == "wave" {
		// What a supervisor started before the rename wrote; it is one.
		phase = domain.PhaseSupervising
	}
	state := domain.ChainState{Phase: phase, PID: pid, At: time.Unix(int64(at), 0)}
	if len(fields) == 4 {
		until, ok := count0(fields[3])
		if !ok {
			return domain.ChainState{}, nil
		}
		state.Until = time.Unix(int64(until), 0)
	}
	return state, nil
}

// Running asks the kernel whether pid exists.
func (ChainStateFiles) Running(pid int) bool { return alive(pid) }

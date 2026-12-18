// Package runtime names the deployment shape a cappy process is running in, so
// the composition root asks a typed question instead of scattering ad-hoc
// environment reads, and so a hosted run selects structured logging without
// every call site relearning how "hosted" is spelled.
//
// It carries no access model: a profile is *where* cappy runs, never *who*
// reads what it holds. Who reads is derived from the attendee list and
// decided at the one surface that knows a reader — meeting/domain's MayRead,
// asked by `cappy-corpus serve` behind IAP (AGENTS.md, "Access is derived from
// the attendee list").
package runtime

import (
	"io"
	"log/slog"
	"os"

	"github.com/morris-frank/cappy/internal/platform/theme"
)

// Profile is the deployment shape a cappy process is running in. It replaces
// the one-off hosted() boolean the composition root used to read inline: hosted
// was only ever the two-valued shadow of this, and a Cloud Run job wants
// structured logging that a laptop does not.
type Profile int

const (
	// Workstation is the interactive default: a human at a terminal, the local
	// filesystem for storage, and output meant to be read by that human. Logs
	// are for machines, so this profile keeps them off the human's stderr.
	Workstation Profile = iota
	// Daemon is a long-running service — the worker's `cappy-worker watch` — reading
	// its data from a mounted volume and logging structured lines for a host
	// log pipeline to ingest. It has no filesystem or bucket signal of its own,
	// so EnvProfile is the only way to reach it.
	Daemon
	// Job is a one-shot hosted run — a GCP Cloud Run job doing a meetings
	// refresh — reading and writing a bucket and logging structured lines for
	// Cloud Logging. A named bucket is the whole of the hosted configuration
	// (see cmd/cappy-worker/objectstores.go), so an unqualified run that sees one is a
	// Job. This is exactly what hosted() used to report, named as the profile
	// it always was.
	Job
)

// EnvProfile names the profile explicitly. It is the single override, and the
// only producer of Daemon.
const EnvProfile = "CAPPY_PROFILE"

// EnvBucket is the hosted-storage signal, and its canonical home: naming a
// bucket is the whole of the hosted configuration, which is a deployment-shape
// fact this package owns. cmd/cappy-worker/objectstores.go builds the store from the
// bucket's value and reads that value through this same constant, so the name
// lives in one place and a rename cannot leave the profile and the store
// disagreeing about which variable means "hosted".
const EnvBucket = "CAPPY_GCS_BUCKET"

// EnvPrefix and DefaultPrefix are where cappy's keys sit inside that bucket.
//
// Here for the same reason EnvBucket is, and the reason is not symmetry: a
// second composition root that spelled the default prefix itself would take
// custody of the same bytes under a different key, so one cappy would hold an
// archive the other cannot see. Every composition root that reaches a bucket
// reads these, and a rename cannot leave two of them disagreeing.
//
// An explicitly empty prefix is a choice — a bucket dedicated to cappy — and is
// not the same as an unset one, which is why callers use os.LookupEnv rather
// than os.Getenv.
const (
	EnvPrefix     = "CAPPY_GCS_PREFIX"
	DefaultPrefix = "mario/"
)

// EnvGCSBaseURL and EnvGCSToken are the two things a run needs when it is not
// on a Google runtime: somewhere else to talk to, and a token that did not come
// from a metadata server. Same shape and same reason as the Graph endpoint
// overrides — a private endpoint or a fixture is a legitimate destination, and
// a laptop is a legitimate place to run from.
//
// Here rather than beside each switch that reads them, for the reason EnvBucket
// and EnvPrefix are: more than one composition root builds the same store, and
// two of them spelling a variable name themselves is how one ends up pointed at
// a fixture the other cannot see. They were spelled three times — in
// cmd/cappy-worker, cmd/noteblock and cmd/cappy-corpus — until the speech fold
// deleted one of the three and promoted the names rather than leaving two.
const (
	EnvGCSBaseURL = "CAPPY_GCS_BASE_URL"
	EnvGCSToken   = "CAPPY_GCS_TOKEN"
)

// String is the lower-case token EnvProfile accepts, so Detect and String are
// inverses over the three named values.
func (p Profile) String() string {
	switch p {
	case Daemon:
		return "daemon"
	case Job:
		return "job"
	default:
		return "workstation"
	}
}

// Detect resolves the profile from the environment. An explicit EnvProfile wins
// over everything, so a volume-backed daemon that also happens to see a bucket
// is still a daemon; an unrecognised value is treated as unset rather than
// failing a process over a typo. Absent an explicit profile, a named bucket is
// a Job and everything else is a Workstation — preserving, to the byte, the
// meaning of the hosted() boolean this replaced.
func Detect() Profile {
	if profile, named := Parse(os.Getenv(EnvProfile)); named {
		return profile
	}
	if os.Getenv(EnvBucket) != "" {
		return Job
	}
	return Workstation
}

// Parse maps a profile's token back to the Profile it names, reporting whether
// it named one at all. It is String's inverse, and it is exported because a
// second reader of that token exists: cmd/cappy-worker lets a long-lived command
// declare the profile it runs under when the environment names none, and the
// daemon is the one profile no filesystem or bucket signal can reach. Two
// copies of this table would let the declared spelling and the accepted
// spelling drift apart, which reads as a daemon silently logging for a human.
//
// An unrecognised token reports false with Workstation rather than an error:
// Detect's rule is that a typo is treated as unset, and a shared table has to
// keep saying so.
func Parse(name string) (Profile, bool) {
	switch name {
	case "workstation":
		return Workstation, true
	case "daemon":
		return Daemon, true
	case "job":
		return Job, true
	}
	return Workstation, false
}

// NewLogger builds the slog logger for a profile, writing to w.
//
// A Workstation logs for a human who is already getting themed output on the
// same stream, so its threshold is Warn: routine Info and Debug lines stay off
// the terminal, which is also what keeps a plain CLI invocation's stderr empty.
// A Daemon or a Job logs for a machine — a host pipeline or Cloud Logging —
// which wants one structured record per line at Info. Structured JSON is the
// only code prerequisite for running on a Google runtime; everything else the
// hosted path needs is a composition choice, not a dependency.
//
// How a record is drawn is asked of w and not of the profile: a terminal gets
// theme's render at the profile's own threshold, so `cappy-worker watch` started by
// hand reads like the rest of cappy while the same daemon under a supervisor
// still hands its shipper JSON. A profile-only rule could do one or the other.
func NewLogger(w io.Writer, p Profile) *slog.Logger {
	return newLogger(w, p, theme.IsTerminal(w))
}

func newLogger(w io.Writer, p Profile, terminal bool) *slog.Logger {
	level := slog.LevelInfo
	if p == Workstation {
		level = slog.LevelWarn
	}
	switch {
	case terminal:
		return slog.New(theme.NewLogHandler(w, level))
	case p == Workstation:
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: level}))
	default:
		return slog.New(slog.NewJSONHandler(w, &slog.HandlerOptions{Level: level, ReplaceAttr: severity}))
	}
}

// severity renames slog's top-level level to Cloud Logging's "severity" in
// the words it reads, so a hosted ERROR is an error there and not a DEFAULT
// line an alert cannot select. A level between two of slog's falls to the one
// below it, as slog's own names do.
func severity(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 || a.Key != slog.LevelKey {
		return a
	}
	level, _ := a.Value.Any().(slog.Level)
	name := "DEBUG"
	switch {
	case level >= slog.LevelError:
		name = "ERROR"
	case level >= slog.LevelWarn:
		name = "WARNING"
	case level >= slog.LevelInfo:
		name = "INFO"
	}
	return slog.String("severity", name)
}

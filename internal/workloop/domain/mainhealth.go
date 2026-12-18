package domain

// MainHealth is what a GitHub Actions run on main says about main itself:
// whether its red is the code's, the platform's, or nothing anyone can tell.
// A fix-forward loop needs the difference — repairing main because the
// account's spending limit refused a runner is work spent on nothing.
//
// The zero value is unknown, so a run nobody read is never taken for green.
type MainHealth int

const (
	MainUnknown MainHealth = iota
	// MainGreen is a completed run that concluded success with jobs created.
	MainGreen
	// MainReal is a check step that ran and concluded failure: the code is red.
	MainReal
	// MainInfra is a run whose checks never got to say: no job created, a
	// startup_failure or action_required run, or a job that failed or was
	// cancelled before any check step ran (a billing or runner refusal).
	MainInfra
)

func (h MainHealth) String() string {
	switch h {
	case MainGreen:
		return "green"
	case MainReal:
		return "real"
	case MainInfra:
		return "infra"
	}
	return "unknown"
}

// MainRun is one workflow run on main as the Actions API reports it, filled by
// an adapter from a run and its /jobs. Read is false until the jobs were read,
// and an unread run is unknown whatever its conclusion says.
type MainRun struct {
	// Path is the run's workflow file, as the API's `path`.
	Path string
	// URL is the run's page, as the API's `html_url`.
	URL        string
	Status     string
	Conclusion string
	Read       bool
	Jobs       []RunJob
}

// RunJob is one job of a MainRun, its steps in the API's order.
type RunJob struct {
	Name       string
	Status     string
	Conclusion string
	Steps      []RunStep
}

// RunStep is one step of a RunJob, named as its workflow names it.
type RunStep struct {
	Name       string
	Status     string
	Conclusion string
}

// checkedWorkflows are the workflows whose failure can be main's; any other
// run on main — Release, a dependency graph update — is unknown here.
var checkedWorkflows = map[string]bool{
	".github/workflows/ci.yml":     true,
	".github/workflows/darwin.yml": true,
}

// ChecksMain reports whether a run of the workflow at path can say anything
// about main: a head no such workflow ran on was not checked at all.
func ChecksMain(path string) bool { return checkedWorkflows[path] }

// checkSteps are the steps that check the code, by name, as ci.yml and
// darwin.yml name them. Names and not workflows, because ci.yml carried the
// darwin job before darwin.yml did, under the same step names. A renamed
// check step is a run whose failure reads as infra until this list follows.
var checkSteps = map[string]bool{
	"Run the repository definition of done":        true,
	"Compile the darwin-only adapters":             true,
	"Test the packages that have a darwin adapter": true,
}

// ClassifyMainRun reads a run from its jobs' and steps' conclusions alone.
func ClassifyMainRun(r MainRun) MainHealth {
	if !r.Read || r.Status != "completed" || !ChecksMain(r.Path) {
		return MainUnknown
	}
	switch r.Conclusion {
	case "startup_failure", "action_required":
		return MainInfra
	}
	if len(r.Jobs) == 0 {
		return MainInfra
	}
	if r.Conclusion == "success" {
		return MainGreen
	}
	if _, ok := failedCheck(r); ok {
		return MainReal
	}
	for _, j := range r.Jobs {
		if (j.Conclusion == "failure" || j.Conclusion == "cancelled") && !checksRan(j) {
			return MainInfra
		}
	}
	return MainUnknown
}

// checksRan reports whether any check step of j got to a conclusion.
func checksRan(j RunJob) bool {
	for _, s := range j.Steps {
		if checkSteps[s.Name] && s.Conclusion != "" && s.Conclusion != "skipped" {
			return true
		}
	}
	return false
}

// failedCheck is r's first check step that concluded failure, the one fact
// that makes a run real.
func failedCheck(r MainRun) (RealFailure, bool) {
	for _, j := range r.Jobs {
		for _, s := range j.Steps {
			if checkSteps[s.Name] && s.Conclusion == "failure" {
				return RealFailure{URL: r.URL, Job: j.Name, Step: s.Name}, true
			}
		}
	}
	return RealFailure{}, false
}

// RealFailure is where a real failure happened: the run's page, the job and
// the check step that concluded failure.
type RealFailure struct {
	URL, Job, Step string
}

// RealFailureOf is the first failed check step among runs' real ones, and
// false where none is real.
func RealFailureOf(runs []MainRun) (RealFailure, bool) {
	for _, r := range runs {
		if ClassifyMainRun(r) == MainReal {
			return failedCheck(r)
		}
	}
	return RealFailure{}, false
}

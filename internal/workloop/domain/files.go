package domain

import "path"

// The loop's own files, which its agents write for the machine and for each
// other: the auditor's DRIFT, the orchestrator's PLAN and LAUNCH, the
// integrator's WAVE and NOTIFY. They live at the workspace root and not in the
// checkout the loop works on, because they are the operator's view of the
// work and not a part of any repository — and read there alone: a second
// location read as a fallback would be two places one plan could be, and the
// orchestrator writes one of them. The loop's log directory and its pacing
// files are the machine's and stay where they are.
const (
	DriftFile  = "DRIFT.md"
	PlanFile   = "PLAN.md"
	LaunchFile = "LAUNCH.md"
	WaveFile   = "WAVE.md"
	NotifyFile = "NOTIFY.md"
)

// LoopFiles is the five, in the order the loop writes them.
func LoopFiles() []string {
	return []string{DriftFile, PlanFile, LaunchFile, WaveFile, NotifyFile}
}

// LoopFile is one of them under the given workspace root.
func LoopFile(root, name string) string { return path.Join(root, name) }

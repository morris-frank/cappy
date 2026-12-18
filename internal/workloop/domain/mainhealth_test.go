package domain

import (
	"embed"
	"encoding/json"
	"testing"
)

//go:embed testdata/mainhealth/*.json
var mainRunFixtures embed.FS

// mainRunFixture is a run and its /jobs as `gh api` returned them, trimmed to
// the fields kept; the decoding is the adapter's stand-in.
type mainRunFixture struct {
	Run struct {
		Path       string `json:"path"`
		Status     string `json:"status"`
		Conclusion string `json:"conclusion"`
	} `json:"run"`
	Jobs struct {
		Jobs []struct {
			Name       string `json:"name"`
			Status     string `json:"status"`
			Conclusion string `json:"conclusion"`
			Steps      []struct {
				Name       string `json:"name"`
				Status     string `json:"status"`
				Conclusion string `json:"conclusion"`
			} `json:"steps"`
		} `json:"jobs"`
	} `json:"jobs"`
}

func loadMainRun(t *testing.T, name string) MainRun {
	t.Helper()
	raw, err := mainRunFixtures.ReadFile("testdata/mainhealth/" + name + ".json")
	if err != nil {
		t.Fatal(err)
	}
	var f mainRunFixture
	if err := json.Unmarshal(raw, &f); err != nil {
		t.Fatal(err)
	}
	r := MainRun{Path: f.Run.Path, Status: f.Run.Status, Conclusion: f.Run.Conclusion, Read: true}
	for _, j := range f.Jobs.Jobs {
		job := RunJob{Name: j.Name, Status: j.Status, Conclusion: j.Conclusion}
		for _, s := range j.Steps {
			job.Steps = append(job.Steps, RunStep{Name: s.Name, Status: s.Status, Conclusion: s.Conclusion})
		}
		r.Jobs = append(r.Jobs, job)
	}
	return r
}

func TestClassifyMainRunReadsRealRuns(t *testing.T) {
	for _, tc := range []struct {
		fixture string
		want    MainHealth
	}{
		{"ci-check-failed", MainReal},
		// Every job failed with no step at all; the annotation said "recent
		// account payments have failed or your spending limit needs to be
		// increased".
		{"ci-billing-blocked", MainInfra},
		{"ci-cancelled-before-start", MainInfra},
		{"ci-green", MainGreen},
		{"darwin-green", MainGreen},
		{"release-failed", MainUnknown},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			if got := ClassifyMainRun(loadMainRun(t, tc.fixture)); got != tc.want {
				t.Fatalf("ClassifyMainRun = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestClassifyMainRunNeverGuessesGreen(t *testing.T) {
	ci := ".github/workflows/ci.yml"
	check := RunStep{Name: "Run the repository definition of done", Status: "completed", Conclusion: "success"}
	for _, tc := range []struct {
		name string
		run  MainRun
		want MainHealth
	}{
		{"unread", MainRun{Path: ci, Status: "completed", Conclusion: "success"}, MainUnknown},
		{"in progress", MainRun{Path: ci, Status: "in_progress", Read: true}, MainUnknown},
		{"no job created", MainRun{Path: ci, Status: "completed", Conclusion: "failure", Read: true}, MainInfra},
		{"success with no job", MainRun{Path: ci, Status: "completed", Conclusion: "success", Read: true}, MainInfra},
		{"startup failure", MainRun{
			Path: ci, Status: "completed", Conclusion: "startup_failure", Read: true,
			Jobs: []RunJob{{Name: "check", Conclusion: "failure"}},
		}, MainInfra},
		{"action required", MainRun{Path: ci, Status: "completed", Conclusion: "action_required", Read: true}, MainInfra},
		{"failed after the check passed", MainRun{
			Path: ci, Status: "completed", Conclusion: "failure", Read: true,
			Jobs: []RunJob{{Name: "check", Conclusion: "failure", Steps: []RunStep{
				check,
				{Name: "Post Check out repository", Status: "completed", Conclusion: "failure"},
			}}},
		}, MainUnknown},
		{"failed at checkout", MainRun{
			Path: ci, Status: "completed", Conclusion: "failure", Read: true,
			Jobs: []RunJob{{Name: "check", Conclusion: "failure", Steps: []RunStep{
				{Name: "Check out repository", Status: "completed", Conclusion: "failure"},
				{Name: check.Name, Status: "completed", Conclusion: "skipped"},
			}}},
		}, MainInfra},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ClassifyMainRun(tc.run); got != tc.want {
				t.Fatalf("ClassifyMainRun = %s, want %s", got, tc.want)
			}
		})
	}
}

package app

import (
	"context"
	"fmt"
	"path/filepath"
)

// ProjectConfig is the narrow, config-shape-agnostic view of one configured
// project that ResolveProjectAndHarness needs: name, folders (root folder
// first), primary branch, and which harnesses are enabled. Composition roots
// map platform/config.Project into this at the call site — agentrun/app never
// imports platform/config directly, mirroring Project's own
// narrow-shape convention ("agentrun's project configuration is mapped into
// it at the call site rather than shared as a type").
type ProjectConfig struct {
	Name             string
	Folders          []string // Folders[0] is the root folder
	PrimaryBranch    string
	EnabledHarnesses []string
}

// ResolveOutcome is what ResolveProjectAndHarness decided: a configured
// project and the harness to launch it with, GlobalWorkspace and that same
// harness when the request belongs to no configured project, or Ambiguous
// with candidates on a real tie (see Resolution's own doc for which is
// which). The harness is decided in all three cases — it never depended on
// the project having a name.
//
// GlobalWorkspace leaves Project zero-valued, deliberately: there is no
// configured project to report, and the caller runs the work at the
// workspace root. A caller that reads Project.Folders without checking this
// flag gets an empty folder list rather than a plausible wrong directory.
type ResolveOutcome struct {
	Project         ProjectConfig
	Harness         string
	GlobalWorkspace bool
	Ambiguous       bool
	Candidates      []string
}

// ResolveProjectAndHarness turns free-form request text (plus an optional
// explicit project name and @endpoint pin) into a configured project and the
// harness to launch it with. It is the ONE place "config projects ->
// Project -> ProjectDecision -> chosen project + harness" lives:
// the confidence line is confidenceThreshold's, the harness default is
// chooseHarness's below, and a surface that binds a launch gets both by
// calling this. A surface that instead assembled the chain itself would hold
// a threshold of its own, and nothing here would compare the two.
func ResolveProjectAndHarness(
	ctx context.Context,
	inference ProjectInference,
	explicitProject, endpointPin, request string,
	projects []ProjectConfig,
	asker Asker,
) (ResolveOutcome, error) {
	routingProjects := make([]Project, len(projects))
	for i, p := range projects {
		routingProjects[i] = Project{Name: p.Name, Folders: p.Folders}
	}

	resolution, err := ResolveProject(ctx, inference, explicitProject, request, routingProjects, asker)
	if err != nil {
		return ResolveOutcome{}, err
	}
	if resolution.Ambiguous {
		return ResolveOutcome{Ambiguous: true, Candidates: resolution.Candidates}, nil
	}
	if resolution.GlobalWorkspace {
		// No configured project, so no configured harness list either: the
		// @endpoint pin or the default. This is the branch the loop below
		// could not express — an empty project name fell through it into
		// "no configured project matched", which turned every unclear
		// request from a caller with nobody to ask into a failure.
		return ResolveOutcome{GlobalWorkspace: true, Harness: chooseHarness(endpointPin, nil)}, nil
	}

	for _, p := range projects {
		if p.Name == resolution.Project {
			return ResolveOutcome{Project: p, Harness: chooseHarness(endpointPin, p.EnabledHarnesses)}, nil
		}
	}
	return ResolveOutcome{}, fmt.Errorf("agentrun: no configured project matched %q", resolution.Project)
}

// chooseHarness is the one place "which harness" defaults: an explicit
// @endpoint pin wins outright, otherwise the project's first enabled
// harness, otherwise "claude" — the same fallback every caller relied on
// before this was consolidated here.
func chooseHarness(endpointPin string, enabledHarnesses []string) string {
	if endpointPin != "" {
		return endpointPin
	}
	if len(enabledHarnesses) > 0 {
		return enabledHarnesses[0]
	}
	return "claude"
}

// ScopeMember is one repository a request may be scoped to: the name the
// workspace walk gives it and the directory it sits in.
type ScopeMember struct {
	Name string
	Path string
}

// ScopeProjects is the set a dispatch is scoped over: every launchable
// member of the workspace, which is the set the work loop plans over, with
// a configured project at most overriding one. An override matches a member
// by its root folder or by its name, and supplies the folders, branch and
// harnesses; the member keeps the name the walk gives it, so a request names
// a repository the same way on every surface. An override matching no member
// adds nothing, because a repository the walk did not find, or LOOP-DENY
// denies, is not one a request may land in.
func ScopeProjects(members []ScopeMember, overrides []ProjectConfig) []ProjectConfig {
	scope := make([]ProjectConfig, 0, len(members))
	for _, m := range members {
		project := ProjectConfig{Name: m.Name, Folders: []string{m.Path}}
		for _, o := range overrides {
			if o.Name == m.Name || (len(o.Folders) > 0 && filepath.Clean(o.Folders[0]) == filepath.Clean(m.Path)) {
				project = o
				project.Name = m.Name
				if len(project.Folders) == 0 {
					project.Folders = []string{m.Path}
				}
				break
			}
		}
		scope = append(scope, project)
	}
	return scope
}

package cappy_test

import (
	"os"
	"regexp"
	"strings"
	"testing"

	git "github.com/go-git/go-git/v6"
)

// fictionalHomes are the account names a fixture or comment may put under
// /Users or /home: placeholders, none of them anybody's account. A real home
// directory is derived at runtime (os.UserHomeDir, the workspace root,
// t.TempDir) and never written down.
var fictionalHomes = map[string]bool{
	"me": true, "op": true, "operator": true, "somebody": true,
	"someone": true, "user": true, "x": true,
}

var (
	homePath  = regexp.MustCompile(`/(?:Users|home)/([A-Za-z0-9_-][A-Za-z0-9._-]*)`)
	codeTilde = regexp.MustCompile(`~/code/[A-Za-z0-9_-]+`)
	// The operator's own checkout layout, split so this file does not name it.
	codeOwner = regexp.MustCompile(`/code/` + operatorHandle)
)

// The operator's handle and names, each split so that no file, this one
// included, spells them whole: a fixture says Mara Fraser, milo, fraser or
// acme-example instead. The handle stays legal outside a path, where tests
// mirror production naming it (launchd labels, the knowledge repository).
var (
	operatorHandle = "mor" + "ris-frank"
	operatorEmail  = regexp.MustCompile(`(?i)\b` + "maur" + `ice@`)
	operatorName   = regexp.MustCompile(`(?i)\b` + "maur" + `ice\s+frank\b`)
	// A profile name: lowercase, so a published "Maur"+"ice, C. F." in a
	// literature fixture is a stranger, and not the handle's prefix.
	operatorProfile = regexp.MustCompile(`\b(` + "maur" + `ice|` + "mor" + `ris)\b(-frank)?`)
)

// indexed hands each file in git's index to judge, rather than walking the
// tree, so an ignored file (a local config, an agent worktree) is not judged.
func indexed(t *testing.T, judge func(name string, body []byte)) {
	t.Helper()
	repo, err := git.PlainOpen(".")
	if err != nil {
		t.Fatal(err)
	}
	index, err := repo.Storer.Index()
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range index.Entries {
		body, err := os.ReadFile(entry.Name)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		judge(entry.Name, body)
	}
}

func TestNoFileNamesAWorkstationPath(t *testing.T) {
	indexed(t, func(name string, body []byte) {
		for _, m := range homePath.FindAllSubmatch(body, -1) {
			if !fictionalHomes[string(m[1])] {
				t.Errorf("%s names the workstation path %s; derive it at runtime or use a fictional home", name, m[0])
			}
		}
		for _, re := range []*regexp.Regexp{codeTilde, codeOwner} {
			for _, m := range re.FindAll(body, -1) {
				t.Errorf("%s names the workstation path %s; use <workspace root>/owner/repo", name, m)
			}
		}
	})
}

// TestNoFixtureNamesTheOperator keeps #771's anonymisation from eroding: a
// fixture copied from a real record brings the operator's identity with it.
func TestNoFixtureNamesTheOperator(t *testing.T) {
	indexed(t, func(name string, body []byte) {
		if !strings.HasPrefix(name, "testdata/") && !strings.HasSuffix(name, "_test.go") {
			return
		}
		for _, re := range []*regexp.Regexp{operatorEmail, operatorName} {
			for _, m := range re.FindAll(body, -1) {
				t.Errorf("%s names the operator as %q; use a fictional identity", name, m)
			}
		}
		for _, m := range operatorProfile.FindAllSubmatch(body, -1) {
			if len(m[2]) == 0 {
				t.Errorf("%s names the operator's profile %q; use mara or milo", name, m[1])
			}
		}
	})
}

package domain_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/workloop/domain"
)

const denyText = `# Repositories the loop may read but never launch in.

acme/terraform
ada-example/vault   # a trailing comment
  garrytan/gstack
`

func TestTheDenylistIsOnePathALineWithCommentsAndBlanksIgnored(t *testing.T) {
	d, err := domain.ParseDenylist(denyText)
	if err != nil {
		t.Fatalf("ParseDenylist() error = %v", err)
	}
	for _, repo := range []string{"acme/terraform", "ada-example/vault", "garrytan/gstack"} {
		if err := d.Refusal(repo); !errors.Is(err, domain.ErrDenied) {
			t.Errorf("Refusal(%q) = %v, want ErrDenied", repo, err)
		}
	}
	if err := d.Refusal("morris-frank/cappy"); err != nil {
		t.Errorf("Refusal(morris-frank/cappy) = %v, want launchable", err)
	}
}

func TestADenylistLineThatIsNotARelativePathIsRefusedRatherThanSkipped(t *testing.T) {
	for _, line := range []string{"/Users/me/code/acme/terraform", "../elsewhere", ".", "acme/*"} {
		if _, err := domain.ParseDenylist(line + "\n"); err == nil {
			t.Errorf("ParseDenylist(%q) = nil error, want a refusal", line)
		}
	}
}

func TestADeniedRepositoryIsRefusedWithTheLineThatDeniesIt(t *testing.T) {
	d, _ := domain.ParseDenylist("acme/terraform\n")
	for _, repo := range []string{"acme/terraform", "acme/terraform/.claude/worktrees/feat/x", "acme/terraform/"} {
		err := d.Refusal(repo)
		if !errors.Is(err, domain.ErrDenied) || !strings.Contains(err.Error(), "acme/terraform") {
			t.Errorf("Refusal(%q) = %v, want ErrDenied naming the line", repo, err)
		}
	}
	// A prefix of a name is not the repository.
	if err := d.Refusal("acme/terraform-modules"); err != nil {
		t.Errorf("Refusal(acme/terraform-modules) = %v, want launchable", err)
	}
	if _, err := d.Expand("acme/terraform", nil); !errors.Is(err, domain.ErrDenied) {
		t.Errorf("Expand(named denied) = %v, want ErrDenied", err)
	}
}

func TestStarExpandsToTheLaunchableSetOnly(t *testing.T) {
	d, _ := domain.ParseDenylist("acme/terraform\nada-example/vault\n")
	found := []string{"morris-frank/cappy", "acme/terraform", "ada-example/vault", "ada-example/dotfiles"}
	got, err := d.Expand(domain.AllRepositories, found)
	if err != nil {
		t.Fatalf("Expand(*) error = %v", err)
	}
	if want := []string{"morris-frank/cappy", "ada-example/dotfiles"}; !slices.Equal(got, want) {
		t.Errorf("Expand(*) = %q, want %q", got, want)
	}
	got, err = d.Expand("morris-frank/cappy", found)
	if err != nil || !slices.Equal(got, []string{"morris-frank/cappy"}) {
		t.Errorf("Expand(morris-frank/cappy) = %q, %v, want itself", got, err)
	}
}

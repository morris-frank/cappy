package slackid_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
)

func TestADirectoryAnswersAnIdentityARowNames(t *testing.T) {
	directory, err := slackid.New([]slackid.Row{
		{Address: "Robin@Acme.example", UserID: "U0ROBIN", Handle: "robin"},
		{Address: "sam@acme.example", Handle: "@sam"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		identity, want string
		ok             bool
	}{
		{"U0ROBIN", "robin@acme.example", true},
		{"u0robin", "robin@acme.example", true},
		{"@robin", "robin@acme.example", true},
		{" robin ", "robin@acme.example", true},
		{"sam", "sam@acme.example", true},
		{"@sam", "sam@acme.example", true},
		// Nobody's row names it, so it is nobody.
		{"U0ALEX", "", false},
		{"alex", "", false},
		{"", "", false},
		{"@", "", false},
		// An address is never a Slack identity, so no row remaps one.
		{"robin@acme.example", "", false},
	} {
		got, ok := directory.Address(tc.identity)
		if got != tc.want || ok != tc.ok {
			t.Errorf("Address(%q) = %q, %v; want %q, %v", tc.identity, got, ok, tc.want, tc.ok)
		}
	}
}

func TestTheZeroDirectoryNamesNobody(t *testing.T) {
	if address, ok := (slackid.Directory{}).Address("U0ROBIN"); ok || address != "" {
		t.Fatalf("Address = %q, %v; want nothing", address, ok)
	}
}

func TestADirectoryRefusesWhatWouldGrantTheWrongPerson(t *testing.T) {
	for _, tc := range []struct {
		name string
		rows []slackid.Row
		want string
	}{
		{"one identity, two addresses", []slackid.Row{
			{Address: "robin@acme.example", Handle: "robin"},
			{Address: "rob@acme.example", Handle: "@Robin"},
		}, "robin"},
		{"an id that is another's handle", []slackid.Row{
			{Address: "robin@acme.example", UserID: "U0ROBIN"},
			{Address: "sam@acme.example", Handle: "u0robin"},
		}, "u0robin"},
		{"an identity with no address", []slackid.Row{{UserID: "U0ROBIN"}}, "no address"},
		{"an address as a handle", []slackid.Row{{Address: "robin@acme.example", Handle: "robin@acme.example"}}, "an address"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := slackid.New(tc.rows)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("New = %v, want an error naming %q", err, tc.want)
			}
		})
	}
}

func TestOneRowMayNameItsIdentityTwiceAndARowWithoutOneIsSkipped(t *testing.T) {
	directory, err := slackid.New([]slackid.Row{
		{Address: "robin@acme.example", UserID: "robin", Handle: "@robin"},
		{Address: "mara@acme.example"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := directory.Address("robin"); got != "robin@acme.example" {
		t.Fatalf("Address = %q", got)
	}
}

func TestIdentitiesAreEveryIdentityARowNamesForAnAddress(t *testing.T) {
	d, err := slackid.New([]slackid.Row{
		{Address: "Ada@Example.com", UserID: "U1", Handle: "@ada"},
		{Address: "bob@example.com", UserID: "U2"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := d.Identities(" ada@example.com "); !slices.Equal(got, []string{"ada", "u1"}) {
		t.Errorf("Identities = %v, want [ada u1]", got)
	}
	if got := d.Identities(""); got != nil {
		t.Errorf("Identities(\"\") = %v, want none", got)
	}
}

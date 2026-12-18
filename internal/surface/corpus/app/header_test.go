package app

import (
	"strings"
	"testing"
)

// The header's mascot and wordmark are one link to the corpus's front page,
// relative as the rail's are so a mount prefix keeps it, named for a screen
// reader since the mascot is hidden from one; it keeps the brand's look — no
// underline, no hover colour — and the phone's menu still follows it.
func TestTheHeaderBrandIsOneLinkHome(t *testing.T) {
	page := dashboardPage(nil)
	for _, target := range []string{"/", "/meetings", "/library"} {
		body := getAs(t, page, "ada@acme.example", target).Body.String()
		_, header, ok := strings.Cut(body, `<header class="shell-header">`)
		if !ok {
			t.Fatalf("%s draws no shell header:\n%s", target, body)
		}
		identity, rest, _ := strings.Cut(header, `</b>`)
		want := `<b class="shell-identity"><a class="shell-home" href="./" aria-label="Mario corpus home"><span class="cappy-animated">`
		if !strings.HasPrefix(identity, want) || !strings.HasSuffix(identity, `<span class="wordmark">Cappy</span></a>`) {
			t.Errorf("%s: the brand is not one link home:\n%s", target, identity)
		}
		if strings.Count(identity, "<a ") != 1 {
			t.Errorf("%s: the brand holds %d links, want one", target, strings.Count(identity, "<a "))
		}
		if !strings.Contains(rest, `<details class="shell-menu"><summary>Menu</summary>`) {
			t.Errorf("%s: the phone's menu is gone from the header:\n%s", target, rest)
		}
	}
	body := getAs(t, page, "ada@acme.example", "/").Body.String()
	for _, want := range []string{
		".shell-identity .shell-home,.shell-identity .shell-home:hover{display:flex;align-items:center;gap:8px;color:inherit;text-decoration:none}",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the page style lacks %q", want)
		}
	}
}

//go:build lintfixture

// These imports must be reported by two depguard rules: `no-tenant-connectors`,
// and `cmd-styles`, which holds every root alike: a colour constructed under
// cmd/ is a colour theme does not own.
//
// The first is the last negated rule — one package tree, every binary but
// one — and this is the binary it is about. The eight packages it denies each
// spend a credential — msgraph resolves the operator's Graph sign-in, teams and
// onedrive read the tenant over msgraph's, hubspot CAPPY_HUBSPOT_TOKEN, slack
// CAPPY_SLACK_TOKEN, zotero CAPPY_ZOTERO_API_KEY, jamie CAPPY_JAMIE_API_KEY
// and literature CAPPY_NCBI_API_KEY — all eight proved rather than one, because each is a
// claim and this binary regaining the ability to read a tenant's drive is not
// made less likely by its being unable to read the calendar.
//
// What the binary may link as a whole is not proved here: depguard sees only
// this package's direct imports, and TestBinaryLinks asks `go list -deps`.
package boundaryfixture

import (
	lipgloss "charm.land/lipgloss/v2"

	"github.com/morris-frank/cappy/internal/intake/adapter/hubspot"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/adapter/slack"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	"github.com/morris-frank/cappy/internal/intake/adapter/zotero"
)

var (
	_ = lipgloss.Color

	_ = msgraph.New
	_ = teams.New
	_ = onedrive.New
	_ = hubspot.NewClient
	_ = slack.NewClient
	_ = zotero.NewClient
	_ = jamie.NewClient
	_ = literature.NewClient
)

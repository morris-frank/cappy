package main

import (
	"context"
	"fmt"
	"time"

	automationgraph "github.com/morris-frank/cappy/internal/automation/adapter/msgraph"
	automationapp "github.com/morris-frank/cappy/internal/automation/app"
	automationdomain "github.com/morris-frank/cappy/internal/automation/domain"
	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/progress"
)

// meetingsRegisteredWatermarkKey is the per-user pass's position, apart from
// the operator's: the two read different calendars, and one advancing must
// not move the other past meetings it never asked for.
const meetingsRegisteredWatermarkKey = "watermarks/meetings-registered.watermark"

// registeredGraph is `capture pull teams --registered`'s Graph: the consent
// register `serve`'s /teams keeps, and per registered user a client over their
// own delegated token for HostedScopes alone. It reads each user as
// themselves, and only meetings they organise that AutoRecorder's gate admits
// (collect, AdmitCapture); a dead token is one ERROR and nothing captured, and
// where `capture record` is a no-op, this is one too, saying so
// (registeredFromConfig).
type registeredGraph struct {
	tenant   string
	domains  []string
	register automationapp.Register
	client   func(userID string, opts ...msgraph.Option) *msgraph.Client
}

// registeredFromConfig is the per-user pass as this deployment configured it,
// or why it is disabled: the opt-in and the register are capture record's.
func registeredFromConfig(ctx context.Context) (*registeredGraph, string, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, "", err
	}
	signIn := newTeamsSignIn(cfg.TeamsSignIn)
	domains := recordingDomains()
	switch {
	case len(domains) == 0:
		return nil, envRecordingDomains + " is unset, so no registered user's meetings are read", nil
	case !signIn.enabled():
		return nil, config.FileName + "'s [teams_signin] is not configured, so no registered user's meetings are read", nil
	}
	client, err := signIn.userClients(ctx)
	if err != nil {
		return nil, "", err
	}
	return &registeredGraph{tenant: cfg.TeamsSignIn.TenantID, domains: domains, register: consentRegister{signIn.tokens}, client: client}, "", nil
}

// collect asks the auto-record gate which meetings each registered user
// organises that may be captured, and then reads only those, as that user.
// A user the gate skipped — a dead or refused token, a refused calendar — is a
// failed account with nothing captured.
func (g *registeredGraph) collect(ctx context.Context, cutoffs teams.Cutoffs, now time.Time, reporter progress.Sweep, opts []msgraph.Option) ([]sourceAccount, error) {
	// One client per user for both reads, so a refresh token Entra rotates
	// under the first is the one the second spends.
	clients := map[string]*msgraph.Client{}
	clientFor := func(userID string) *msgraph.Client {
		client, ok := clients[userID]
		if !ok {
			client = g.client(userID, opts...)
			clients[userID] = client
		}
		return client
	}

	window, err := automationdomain.NewWindow(cutoffs.CalendarFrom(), now)
	if err != nil {
		return nil, err
	}
	mailboxes := automationgraph.NewMailboxes(func(userID string) automationgraph.Transport { return clientFor(userID) })
	admissions, err := automationapp.AdmitCapture(ctx, g.register, mailboxes, g.domains, window)
	if err != nil {
		return nil, err
	}

	var rows []sourceAccount
	for _, admission := range admissions {
		if admission.Skipped != nil {
			rows = append(rows, failedTeamsAccount(admission.UPN, admission.Skipped.Error()))
			continue
		}
		admitted := map[string]bool{}
		for _, joinURL := range admission.JoinURLs {
			admitted[joinURL] = true
		}
		connector := teams.New(clientFor(admission.ID), teams.WithProgress(reporter), teams.WithMeetings(func(joinURL string) bool { return admitted[joinURL] }))
		accounts, err := connector.Collect(ctx, cutoffs)
		if err != nil {
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			rows = append(rows, failedTeamsAccount(admission.UPN, fmt.Sprintf("read %s's meetings: %v", admission.UPN, err)))
			continue
		}
		rows = append(rows, fromTeams(connector, accounts)...)
	}
	return rows, nil
}

// failedTeamsAccount is a registered user's row with nothing captured, and why.
func failedTeamsAccount(upn, reason string) sourceAccount {
	return sourceAccount{source: string(intakedomain.SourceKindTeams), upn: upn, status: accountFailed, reason: reason}
}

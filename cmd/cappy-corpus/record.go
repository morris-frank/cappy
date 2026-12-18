package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	automationgraph "github.com/morris-frank/cappy/internal/automation/adapter/msgraph"
	automationapp "github.com/morris-frank/cappy/internal/automation/app"
	automationdomain "github.com/morris-frank/cappy/internal/automation/domain"
	"github.com/morris-frank/cappy/internal/intake/adapter/msgraph"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envRecordingDomains is the auto-record pass's opt-in, naming the tenant's
// internal domains. Unset, or with config.toml's [teams_signin] incomplete,
// the pass is disabled and says so, exit 0: the register and the tokens it
// spends are [teams_signin]'s, kept by `serve`'s /teams.
const envRecordingDomains = "CAPPY_RECORDING_INTERNAL_DOMAINS"

// recordResultVersion versions this payload inside the console envelope.
const recordResultVersion = 1

// defaultRecordDays is how far ahead one run reads each calendar, and
// recordLookback how far behind: a meeting that started minutes ago still
// records whoever joins late.
const (
	defaultRecordDays = 7
	recordLookback    = 15 * time.Minute
)

func newRecordCmd() *cobra.Command {
	var dryRun bool
	var days int

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-record")
	cmd.Long = `For every user on the Graph consent register, as that user and with their
own delegated token, turn automatic recording on for each Teams meeting they
organise whose every invitee is on ` + envRecordingDomains + ` and registered
too, and off for every other meeting they organise. A distribution list is
never a registered user, so a meeting invited to one does not record.

Re-decided on every run. A user whose token is dead is skipped and nothing of
theirs is written. Disabled, and a no-op that says so, while
` + envRecordingDomains + ` is unset or config.toml's [teams_signin] is incomplete.`
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return autoRecord(cmd.Context(), !dryRun, days, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&dryRun, "dry-run", false, "Decide every meeting and write none")
	cmd.Flags().IntVar(&days, "days", defaultRecordDays, "How many days ahead to read each calendar")
	return cmd
}

type recordResult struct {
	SchemaVersion int  `json:"schemaVersion"`
	Enabled       bool `json:"enabled"`
	// Disabled is why the pass did nothing, absent when it ran.
	Disabled string        `json:"disabled,omitempty"`
	Applied  bool          `json:"applied"`
	Window   *recordWindow `json:"window,omitempty"`
	Domains  []string      `json:"internalDomains,omitempty"`
	Users    []recordUser  `json:"users"`
}

type recordWindow struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type recordUser struct {
	UPN     string      `json:"upn"`
	ID      string      `json:"id"`
	Skipped string      `json:"skipped,omitempty"`
	Seen    int         `json:"seen"`
	Rows    []recordRow `json:"decisions"`
}

type recordRow struct {
	Subject   string `json:"subject,omitempty"`
	Start     string `json:"start,omitempty"`
	StartRaw  string `json:"startRaw,omitempty"`
	MeetingID string `json:"meetingId,omitempty"`
	Decision  string `json:"decision"`
	Reason    string `json:"reason,omitempty"`
	Error     string `json:"error,omitempty"`
}

func autoRecord(ctx context.Context, apply bool, days int, stdout, stderr io.Writer) error {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return err
	}
	signIn := newTeamsSignIn(cfg.TeamsSignIn)
	domains := recordingDomains()
	if disabled := autoRecordDisabled(signIn, domains); disabled != "" {
		return writeRecord(ctx, recordResult{
			SchemaVersion: recordResultVersion, Users: []recordUser{},
			Disabled: disabled + ", so no meeting's recording is touched",
		}, console.StatusOK, stdout, stderr)
	}
	window, err := autoRecordWindow(days)
	if err != nil {
		return err
	}
	pass, err := runAutoRecord(ctx, signIn, domains, window, apply)
	if err != nil {
		return err
	}
	return reportAutoRecord(ctx, pass, stdout, stderr)
}

// autoRecordDisabled is why the pass is off, empty when it may run.
func autoRecordDisabled(signIn *teamsSignIn, domains []string) string {
	switch {
	case len(domains) == 0:
		return envRecordingDomains + " is unset"
	case !signIn.enabled():
		return config.FileName + "'s [teams_signin] is not configured"
	}
	return ""
}

// autoRecordWindow is the calendar span one run reads, recordLookback behind
// now and days ahead; days below 1 is an invalid invocation.
func autoRecordWindow(days int) (automationdomain.Window, error) {
	if days <= 0 {
		return automationdomain.Window{}, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("--days must be at least 1, not %d", days))
	}
	now := time.Now()
	window, err := automationdomain.NewWindow(now.Add(-recordLookback), now.AddDate(0, 0, days))
	if err != nil {
		return automationdomain.Window{}, cli.NewExitError(exitInvalidInvocation, err)
	}
	return window, nil
}

// runAutoRecord runs the pass and records it as one run, the pass's own
// failure outranking the run record's.
func runAutoRecord(ctx context.Context, signIn *teamsSignIn, domains []string, window automationdomain.Window, apply bool) (automationapp.Pass, error) {
	client, err := signIn.userClients(ctx)
	if err != nil {
		return automationapp.Pass{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return automationapp.Pass{}, err
	}

	startedAt := time.Now().UTC()
	pass, err := automationapp.NewAutoRecorder(consentRegister{signIn.tokens}, automationgraph.NewMailboxes(func(userID string) automationgraph.Transport { return client(userID) }), domains, window, time.UTC, apply).Run(ctx)

	summary := "cappy-corpus capture record"
	if !apply {
		summary += " --dry-run"
	}
	rec := runlogapp.Record{Tool: "mario capture-record", InvocationSummary: summary, StartedAt: startedAt, FinishedAt: time.Now().UTC()}
	var recordErr error
	if err != nil {
		_, recordErr = recorder.RecordFailed(ctx, rec, runlogdomain.RunError{Code: "capture_record_failed", Message: err.Error()})
	} else {
		_, recordErr = recorder.RecordCompleted(ctx, rec)
	}
	switch {
	case errors.Is(err, automationapp.ErrNoRegister):
		return pass, cli.NewExitError(exitDependencyUnavailable, err)
	case err != nil:
		return pass, err
	case errors.Is(recordErr, runstore.ErrExists):
		return pass, cli.NewExitError(exitConflict, recordErr)
	case recordErr != nil:
		return pass, recordErr
	}
	return pass, nil
}

// reportAutoRecord writes the pass, partial while any user was skipped or
// meeting failed, logs each of those, and fails the run for them off a
// workstation.
func reportAutoRecord(ctx context.Context, pass automationapp.Pass, stdout, stderr io.Writer) error {
	status := console.StatusOK
	users, meetings := pass.Incomplete()
	if users+meetings > 0 {
		status = console.StatusPartial
	}
	if err := writeRecord(ctx, renderRecord(pass), status, stdout, stderr); err != nil {
		return err
	}
	for _, user := range pass.Users {
		if user.Skipped != nil {
			slog.ErrorContext(ctx, "cappy-corpus capture record skipped a user", "upn", user.UPN, "reason", user.Skipped.Error())
		}
		for _, d := range user.Decisions {
			if d.Decision == automationapp.DecisionFailed {
				slog.ErrorContext(ctx, "cappy-corpus capture record meeting failed", "upn", user.UPN, "meetingId", d.MeetingID, "error", errorText(d.Err))
			}
		}
	}
	if users+meetings == 0 || runtime.Detect() == runtime.Workstation {
		return nil
	}
	return fmt.Errorf("%d users skipped and %d meetings failed", users, meetings)
}

// recordingDomains is envRecordingDomains' list, none where it is unset.
func recordingDomains() []string {
	return strings.FieldsFunc(os.Getenv(envRecordingDomains), func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
}

// userClients builds, per registered user, the [teams_signin] confidential
// client redeeming that user's kept refresh token for HostedScopes alone, opts
// added after the endpoints'. The client credential is read once per run.
func (t *teamsSignIn) userClients(ctx context.Context) (func(userID string, opts ...msgraph.Option) *msgraph.Client, error) {
	secret, err := t.secrets.Access(ctx, t.cfg.ClientSecret)
	if err != nil {
		return nil, cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("read [teams_signin]'s client credential: %w", err))
	}
	base := append([]msgraph.Option(nil), t.graph...)
	if url := os.Getenv(envGraphBaseURL); url != "" {
		base = append(base, msgraph.WithBaseURL(url))
	}
	if login := os.Getenv(envGraphLoginURL); login != "" {
		base = append(base, msgraph.WithLoginURL(login))
	}
	return func(userID string, opts ...msgraph.Option) *msgraph.Client {
		creds := msgraph.Credentials{
			TenantID: t.cfg.TenantID, ClientID: t.cfg.ClientID, ClientSecret: secret,
			Scopes: msgraph.HostedScopes, Tokens: t.tokens.For(userID),
		}
		return msgraph.New(creds, append(append([]msgraph.Option(nil), base...), opts...)...)
	}, nil
}

// consentRegister is the consent register as the pass reads it.
type consentRegister struct{ tokens *msgraph.UserTokens }

func (r consentRegister) Registered(ctx context.Context) ([]automationapp.Registrant, error) {
	consents, err := r.tokens.Registered(ctx)
	if err != nil {
		return nil, err
	}
	registrants := make([]automationapp.Registrant, 0, len(consents))
	for _, c := range consents {
		registrants = append(registrants, automationapp.Registrant{ID: c.UserObjectID, UPN: c.UPN})
	}
	return registrants, nil
}

func renderRecord(pass automationapp.Pass) recordResult {
	result := recordResult{
		SchemaVersion: recordResultVersion,
		Enabled:       true,
		Applied:       pass.Applied,
		Window:        &recordWindow{Start: pass.Window.Start().Format(time.RFC3339), End: pass.Window.End().Format(time.RFC3339)},
		Domains:       pass.Domains,
		Users:         make([]recordUser, 0, len(pass.Users)),
	}
	for _, user := range pass.Users {
		reported := recordUser{UPN: user.UPN, ID: user.ID, Skipped: errorText(user.Skipped), Seen: user.Seen, Rows: make([]recordRow, 0, len(user.Decisions))}
		for _, d := range user.Decisions {
			reported.Rows = append(reported.Rows, recordRow{
				Subject: d.Subject, Start: d.Start, StartRaw: d.StartRaw, MeetingID: d.MeetingID,
				Decision: string(d.Decision), Reason: d.Reason, Error: errorText(d.Err),
			})
		}
		result.Users = append(result.Users, reported)
	}
	return result
}

func (r recordResult) summary() string {
	if !r.Enabled {
		return "auto-record is disabled: " + r.Disabled
	}
	counts := map[string]int{}
	skipped := 0
	for _, user := range r.Users {
		if user.Skipped != "" {
			skipped++
		}
		for _, row := range user.Rows {
			counts[row.Decision]++
		}
	}
	changes, dryRun := fmt.Sprintf("%d enabled, %d disabled", counts[string(automationapp.DecisionEnabled)], counts[string(automationapp.DecisionDisabled)]), ""
	if !r.Applied {
		changes = fmt.Sprintf("would enable %d, would disable %d", counts[string(automationapp.DecisionWouldEnable)], counts[string(automationapp.DecisionWouldDisable)])
		dryRun = " (dry run: nothing was written)"
	}
	refused := ""
	if failed := counts[string(automationapp.DecisionFailed)]; failed > 0 {
		refused = fmt.Sprintf(", %d meetings refused", failed)
	}
	return fmt.Sprintf("%s across %d registered users, %d skipped%s%s", changes, len(r.Users), skipped, refused, dryRun)
}

// errorText is err's words, empty for nil.
func errorText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// writeRecord writes the envelope to stdout and one line to stderr.
func writeRecord(ctx context.Context, result recordResult, status console.Status, stdout, stderr io.Writer) error {
	summary := result.summary()
	cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", summary, ""))
	return console.Result{Operation: "capture-record", Status: status, Summary: summary, Data: result}.WriteJSON(stdout)
}

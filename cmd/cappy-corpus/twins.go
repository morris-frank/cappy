package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/onedrive"
	"github.com/morris-frank/cappy/internal/intake/adapter/teams"
	intakeapp "github.com/morris-frank/cappy/internal/intake/app"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// twinsResultVersion versions this payload inside the console envelope.
const twinsResultVersion = 1

func newTwinsCmd() *cobra.Command {
	var remove, asJSON bool

	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-duplicates")
	cmd.Long = `Report every OneDrive capture whose bytes are identical to a held Teams
capture's — the same content hash — and, with --delete, delete the OneDrive
copy. The Teams capture is never removed: it is the one that says who met and
when. Without --delete nothing in custody changes.

A twin whose Teams capture states no QuickXorHash is not backfilled: once its
drive copy is gone, the next sweep that lists the drive item downloads it once
more. Such a twin is marked "refetch".

Teams captures sharing one content hash under different locators are reported
too, and --delete deletes every one but the capture kept: the one a meeting
cites as its canonical part, else the earliest held. Captures whose bytes
differ are never listed. --delete refuses while a meeting document is
unreadable, since what it cites is unknown.`
	cli.Reads(cmd, string(intakedomain.SourceKindTeams), teams.KindRecording)
	cli.Reads(cmd, string(intakedomain.SourceKindOneDrive), onedrive.KindRecording)

	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return driveTwins(cmd.Context(), remove, asJSON, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&remove, "delete", false,
		"Delete each OneDrive twin's bytes and sidecar; without it nothing in custody is removed")
	cmd.Flags().BoolVar(&asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	return cmd
}

type twinsResult struct {
	SchemaVersion int `json:"schemaVersion"`
	// Removed says whether this run was allowed to remove anything, which is
	// what the list below means.
	Removed         bool                `json:"removed"`
	Twins           []twinsRow          `json:"twins"`
	TeamsDuplicates []teamsDuplicateRow `json:"teamsDuplicates"`
}

type teamsDuplicateRow struct {
	Duplicate   string `json:"duplicate"`
	Kept        string `json:"kept"`
	ContentHash string `json:"contentHash"`
}

type twinsRow struct {
	Drive       string `json:"drive"`
	Teams       string `json:"teams"`
	ContentHash string `json:"contentHash"`
	Refetch     bool   `json:"refetch,omitempty"`
}

// driveTwins takes no tenant lease, because it needs no tenant: a sweep that
// re-captures a twin while this removes it leaves one capture of the bytes
// behind, which the next run reports again.
func driveTwins(ctx context.Context, remove, asJSON bool, stdout, stderr io.Writer) error {
	data, err := operatorCustody()
	if err != nil {
		return err
	}
	recorder, err := newRecorder()
	if err != nil {
		return err
	}

	startedAt := time.Now().UTC()
	store := artifactstore.New(data, blocklistPepper())
	twins, err := intakeapp.DriveTwins(ctx, store)
	var duplicates []intakeapp.TeamsDuplicate
	if err == nil {
		duplicates, err = teamsDuplicates(ctx, data, store, remove)
	}
	for i := 0; err == nil && remove && i < len(twins); i++ {
		err = store.RemoveDriveTwin(ctx, twins[i].Drive)
	}
	for i := 0; err == nil && remove && i < len(duplicates); i++ {
		err = store.RemoveTeamsDuplicate(ctx, duplicates[i].Duplicate, duplicates[i].Kept)
	}

	// One run for a dry run and a removal alike, told apart by the invocation.
	summary := "cappy-corpus corpus duplicates"
	if remove {
		summary += " --delete"
	}
	rec := runlogapp.Record{
		Tool:              "mario drive-twins",
		InvocationSummary: summary,
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
	}
	var recordErr error
	if err != nil {
		_, recordErr = recorder.RecordFailed(ctx, rec, runlogdomain.RunError{Code: "drive_twins_failed", Message: err.Error()})
	} else {
		_, recordErr = recorder.RecordCompleted(ctx, rec)
	}
	switch {
	case err != nil:
		return err
	case errors.Is(recordErr, runstore.ErrExists):
		return cli.NewExitError(exitConflict, recordErr)
	case recordErr != nil:
		return recordErr
	}

	result := twinsResult{SchemaVersion: twinsResultVersion, Removed: remove, Twins: []twinsRow{}, TeamsDuplicates: []teamsDuplicateRow{}}
	for _, twin := range twins {
		result.Twins = append(result.Twins, twinsRow{
			Drive: data.Location(twin.Drive), Teams: data.Location(twin.Teams),
			ContentHash: twin.ContentHash, Refetch: twin.Refetch,
		})
	}
	for _, duplicate := range duplicates {
		result.TeamsDuplicates = append(result.TeamsDuplicates, teamsDuplicateRow{
			Duplicate: data.Location(duplicate.Duplicate), Kept: data.Location(duplicate.Kept),
			ContentHash: duplicate.ContentHash,
		})
	}
	return renderTwins(ctx, result, asJSON, stdout, stderr)
}

// teamsDuplicates keeps, of each set of identical Teams bytes, the capture a
// meeting cites as its canonical part. A removal refuses an unreadable meeting
// document, whose citations nobody can see. Every held assembly counts, an
// excluded one too: an exclusion can be withdrawn, and the capture its meeting
// cites must still be there when it is.
func teamsDuplicates(ctx context.Context, data objectstore.Store, store artifactstore.Store, remove bool) ([]intakeapp.TeamsDuplicate, error) {
	projection, err := meetingapp.NewProjector(documentReader{docstore.New(data)}, everyAssembly{}).Project(ctx)
	if err != nil {
		return nil, err
	}
	if remove && len(projection.Unreadable) > 0 {
		return nil, fmt.Errorf("%d meeting documents are unreadable, so which Teams capture a meeting cites is unknown; nothing removed", len(projection.Unreadable))
	}
	cited := map[intakedomain.IntakeID]bool{}
	for _, row := range projection.Rows {
		for _, part := range row.Meeting.Parts {
			if part.Canonical {
				cited[intakedomain.IntakeID(part.IntakeID)] = true
			}
		}
	}
	return intakeapp.TeamsDuplicates(ctx, store, func(id intakedomain.IntakeID) bool { return cited[id] })
}

// everyAssembly is an override store holding nothing, so the projection keeps
// what an exclusion would drop.
type everyAssembly struct{}

func (everyAssembly) List(context.Context) ([]meetingdomain.Override, error) { return nil, nil }

func (r twinsResult) summary() string {
	verb := "would be removed"
	if r.Removed {
		verb = "removed"
	}
	return fmt.Sprintf("%d OneDrive captures hold a Teams capture's bytes and %d Teams captures another's, %s",
		len(r.Twins), len(r.TeamsDuplicates), verb)
}

func renderTwins(ctx context.Context, result twinsResult, asJSON bool, stdout, stderr io.Writer) error {
	if asJSON {
		return console.Result{
			Operation: "corpus-duplicates",
			Status:    console.StatusOK,
			Summary:   result.summary(),
			Data:      result,
		}.WriteJSON(stdout)
	}
	// The removable copies' own locations, one per line, on stdout: the result.
	for _, twin := range result.Twins {
		cli.Writef(stdout, "%s\n", twin.Drive)
	}
	for _, duplicate := range result.TeamsDuplicates {
		cli.Writef(stdout, "%s\n", duplicate.Duplicate)
	}
	out := theme.NewWriter(stderr)
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.summary(), ""))
	if !result.Removed && len(result.Twins)+len(result.TeamsDuplicates) > 0 {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus", "a dry run; --delete deletes these copies"))
	}
	return nil
}

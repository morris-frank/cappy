package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/extract/adapter/jats"
	extractapp "github.com/morris-frank/cappy/internal/extract/app"
	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	intakeidgen "github.com/morris-frank/cappy/internal/intake/adapter/idgen"
	"github.com/morris-frank/cappy/internal/intake/adapter/literature"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/kernel/artifact"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/theme"
	runlogapp "github.com/morris-frank/cappy/internal/runlog/app"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
)

// envLiteratureBaseURL sends every literature service to one host, for a
// fixture server alone, which has no rate limit to pace for.
const envLiteratureBaseURL = "CAPPY_LITERATURE_BASE_URL"

// literatureLookback is how far back a query's first pass reads, having no
// watermark: a month, rather than a source's whole history.
const literatureLookback = 30 * 24 * time.Hour

const literatureResultVersion = 1

// newLiteratureCmd builds `cappy-corpus capture pull literature`: the papers config.toml's
// [[literature]] saved queries find in PubMed and bioRxiv.
//
// Custody per paper is the source's own record with its abstract, under
// literature/doi/<doi> (literature/pmid/<pmid> without one), and its full
// text beside it where the query sets fulltext and the paper is open under a
// licence literature.FullText accepts, its JATS projected under its content
// hash as a link's page is, by the same note. A paper is held once, however many
// queries find it and on however many passes, and not at all where the Zotero
// mirror already holds its DOI. Each query keeps its own watermark, a day,
// read again inclusively so a paper indexed late that day is not missed. A
// bare `capture pull` runs it too: see sweepLiterature.
func newLiteratureCmd() *cobra.Command {
	var asJSON bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "capture-pull-literature")
	cli.Reads(cmd, string(intakedomain.SourceKindLiterature), literature.KindPubMed, literature.KindBioRxiv, literature.KindFullText)
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		queries, err := literatureQueries()
		if err != nil {
			return err
		}
		if len(queries) == 0 {
			return cli.NewExitError(cli.ExitDependencyUnavailable,
				fmt.Errorf("%s has no [[literature]] saved query, so there is nothing to ask", config.FileName))
		}
		result, err := captureLiterature(cmd.Context(), queries, time.Now())
		if err != nil {
			return err
		}
		return renderLiterature(cmd.Context(), result, asJSON, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	cmd.Flags().BoolVar(&asJSON, "json", false,
		"Write one versioned result object to stdout instead of a human summary")
	return cmd
}

// literatureQueries reads config.toml's saved queries, refusing the whole
// list over one invalid entry or two sharing a name, which would share a
// watermark.
func literatureQueries() ([]literature.Query, error) {
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return nil, err
	}
	queries := make([]literature.Query, 0, len(cfg.Literature))
	names := map[string]bool{}
	for _, entry := range cfg.Literature {
		q := literature.Query{
			Name:     entry.Name,
			Source:   literature.Source(entry.Source),
			Term:     entry.Query,
			Category: entry.Category,
			Keywords: entry.Keywords,
			FullText: entry.FullText,
		}
		if err := q.Validate(); err != nil {
			return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("%s: %w", config.FileName, err))
		}
		if names[q.Name] {
			return nil, cli.NewExitError(cli.ExitInvalidInvocation, fmt.Errorf("%s: two [[literature]] queries are named %q", config.FileName, q.Name))
		}
		names[q.Name] = true
		queries = append(queries, q)
	}
	return queries, nil
}

// literatureResult is the --json payload and the human summary's source.
type literatureResult struct {
	SchemaVersion int `json:"schemaVersion"`
	Queries       int `json:"queries"`
	// Found counts a paper once per query that found it.
	Found int `json:"found"`
	// Captured is records newly held, Held records already held, Repeated
	// papers an earlier query of this pass found, and InZotero papers the
	// Zotero mirror holds.
	Captured int `json:"captured"`
	Held     int `json:"held"`
	Repeated int `json:"repeated"`
	InZotero int `json:"inZotero"`
	// FullText is full texts newly held, NotOpen papers whose full text was
	// asked for and is not open, and FullTextFailed those a service would not
	// hand over this time.
	FullText       int `json:"fulltext"`
	NotOpen        int `json:"notOpen"`
	FullTextFailed int `json:"fulltextFailed"`
}

func (r literatureResult) summary() string {
	return fmt.Sprintf("%d papers found by %d queries, %d newly held, %d already held, %d in Zotero; %d full texts newly held",
		r.Found, r.Queries, r.Captured, r.Held, r.InZotero, r.FullText)
}

// captureLiterature asks each query, takes custody, and moves each query's
// watermark only once its papers are held.
func captureLiterature(ctx context.Context, queries []literature.Query, now time.Time) (literatureResult, error) {
	key, err := literature.ResolveAPIKey()
	if err != nil {
		return literatureResult{}, err
	}
	var opts []literature.Option
	if base := os.Getenv(envLiteratureBaseURL); base != "" {
		opts = append(opts, literature.WithBaseURL(base), literature.WithPace(0))
	}
	data, err := dataStore()
	if err != nil {
		return literatureResult{}, err
	}
	recorder, err := newRecorder()
	if err != nil {
		return literatureResult{}, err
	}
	runID, err := recorder.NewRunID()
	if err != nil {
		return literatureResult{}, err
	}
	startedAt := now.UTC()

	pass := literaturePass{
		client: literature.NewClient(key, opts...),
		data:   data,
		store:  artifactstore.New(data, blocklistPepper()),
		ids:    intakeidgen.New(),
		runID:  intakedomain.RunRef(runID),
		at:     startedAt,
	}
	result, err := pass.run(ctx, queries)
	recordLiteratureRun(ctx, recorder, runlogdomain.RunID(runID), startedAt, pass.outputs, err)
	return result, err
}

type literaturePass struct {
	client  *literature.Client
	data    objectstore.Store
	store   artifactstore.Store
	ids     intakeidgen.Generator
	runID   intakedomain.RunRef
	at      time.Time
	outputs []runlogapp.Artifact
}

func (p *literaturePass) run(ctx context.Context, queries []literature.Query) (literatureResult, error) {
	zotero, err := zoteroDOIs(ctx, p.store)
	if err != nil {
		return literatureResult{}, err
	}
	today := p.at.Truncate(24 * time.Hour)
	result := literatureResult{Queries: len(queries)}
	recorded, fulltexts := map[string]bool{}, map[string]bool{}
	for _, q := range queries {
		watermarkKey := "watermarks/literature/" + q.Name + ".watermark"
		from, err := readLiteratureWatermark(ctx, p.data, watermarkKey, today.Add(-literatureLookback))
		if err != nil {
			return result, err
		}
		papers, err := p.client.Collect(ctx, q, from, today)
		if err != nil {
			return result, fmt.Errorf("query %s: %w", q.Name, err)
		}
		result.Found += len(papers)
		for _, paper := range papers {
			switch {
			case paper.DOI != "" && zotero[paper.DOI]:
				result.InZotero++
				continue
			case recorded[paper.Key()]:
				result.Repeated++
			default:
				recorded[paper.Key()] = true
				created, err := p.hold(ctx, paper)
				if err != nil {
					return result, err
				}
				if created {
					result.Captured++
				} else {
					result.Held++
				}
			}
			if q.FullText && !fulltexts[paper.Key()] {
				fulltexts[paper.Key()] = true
				if err := p.holdFullText(ctx, paper, &result); err != nil {
					return result, err
				}
			}
		}
		if err := writePosition(ctx, p.data, watermarkKey, []byte(today.Format(time.DateOnly)+"\n")); err != nil {
			return result, err
		}
	}
	return result, nil
}

// hold takes custody of a paper's record, unless one is held: a later
// version of a preprint, or a record PubMed revised, is not captured again.
func (p *literaturePass) hold(ctx context.Context, paper literature.Paper) (bool, error) {
	req, err := p.request(paper.Locator(), paper)
	if err != nil {
		return false, err
	}
	if _, held, err := p.store.Held(ctx, req); err != nil || held {
		return false, err
	}
	req.ArtifactKind, req.MediaType, req.Body = paper.Kind, paper.MediaType, bytes.NewReader(paper.Record)
	_, created, err := p.put(ctx, req)
	return created, err
}

// holdFullText takes custody of a paper's open full text, unless held, and
// projects what is held. A paper not open is counted; a service refusing one
// paper this time is logged and counted rather than failing every query
// behind it.
func (p *literaturePass) holdFullText(ctx context.Context, paper literature.Paper, result *literatureResult) error {
	req, err := p.request(paper.FullTextLocator(), paper)
	if err != nil {
		return err
	}
	if stored, held, err := p.store.Held(ctx, req); err != nil || held {
		if held {
			p.project(ctx, stored)
		}
		return err
	}
	text, err := p.client.FullText(ctx, paper)
	switch {
	case errors.Is(err, literature.ErrNotOpen):
		result.NotOpen++
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	case err != nil:
		slog.WarnContext(ctx, "literature: a full text was not fetched", "paper", paper.Key(), "err", err)
		result.FullTextFailed++
		return nil
	}
	defer func() { _ = text.Body.Close() }()
	req.ArtifactKind, req.MediaType, req.Body = literature.KindFullText, "application/xml", text.Body
	stored, created, err := p.put(ctx, req)
	if created {
		result.FullText++
		p.project(ctx, stored)
	}
	return err
}

// project writes a held full text's note under its content hash, unless a
// current one is there — a projection in a shape from before notes is
// rewritten — read back from custody so it is of the bytes held. A JATS
// article that will not convert, or a write that fails, is logged and leaves
// the paper held: the projection is regenerable, and the next pass asks again.
func (p *literaturePass) project(ctx context.Context, stored artifactstore.Result) {
	if err := p.projectFullText(ctx, stored); err != nil {
		slog.WarnContext(ctx, "literature: a full text was not projected", "capture", stored.Key, "err", err)
	}
}

func (p *literaturePass) projectFullText(ctx context.Context, stored artifactstore.Result) error {
	key, err := artifact.ProjectionKey(stored.Intake.Artifact.ContentHash)
	if err != nil {
		return err
	}
	held, err := p.data.Get(ctx, key)
	switch {
	case err == nil && extractapp.Current(string(held.Data)):
		return nil
	case err != nil && !errors.Is(err, objectstore.ErrNotFound):
		return err
	}
	written, err := projectFullText(ctx, p.data, p.store, stored)
	if err != nil {
		return err
	}
	p.outputs = append(p.outputs, runlogapp.Artifact{Ref: artifact.Ref{Kind: "markdown", Location: written.Location, ContentHash: written.MarkdownHash, MediaType: "text/markdown"}})
	return nil
}

// projectFullText writes a held JATS full text's note, converted in-process
// from the bytes custody holds.
func projectFullText(ctx context.Context, data objectstore.Store, store artifactstore.Store, stored artifactstore.Result) (extractapp.Written, error) {
	intake := stored.Intake
	return extractapp.NewFullTextExtractor(jats.New(), projectionStore{data}).Extract(ctx, extractapp.Source{
		Name:        intake.Source.Locator,
		MediaType:   intake.Artifact.MediaType,
		ContentHash: intake.Artifact.ContentHash,
		Facts:       captureFacts(intake),
		Open: func() (io.ReadCloser, error) {
			raw, err := store.Read(ctx, stored.Key)
			if err != nil {
				return nil, err
			}
			return io.NopCloser(bytes.NewReader(raw)), nil
		},
	})
}

func (p *literaturePass) request(locator string, paper literature.Paper) (artifactstore.Request, error) {
	id, err := p.ids.NewIntakeID()
	if err != nil {
		return artifactstore.Request{}, err
	}
	return artifactstore.Request{
		IntakeID:    id,
		RunID:       p.runID,
		Source:      intakedomain.Source{Kind: intakedomain.SourceKindLiterature, Locator: locator},
		CapturedAt:  p.at,
		Association: paper.Association(),
		OnChanged:   artifactstore.OnChangedSkip,
	}, nil
}

func (p *literaturePass) put(ctx context.Context, req artifactstore.Request) (artifactstore.Result, bool, error) {
	stored, err := p.store.Put(ctx, req)
	if err != nil || stored.Outcome != artifactstore.OutcomeCreated {
		return stored, false, err
	}
	noteStored(ctx, stored)
	p.outputs = append(p.outputs, runlogapp.Artifact{Ref: stored.Intake.Artifact.Ref})
	return stored, true, nil
}

// zoteroDOIs is every DOI the Zotero mirror holds, by its items' CSL-JSON.
func zoteroDOIs(ctx context.Context, store artifactstore.Store) (map[string]bool, error) {
	keys, err := store.List(ctx, intakedomain.SourceKindZotero)
	if err != nil {
		return nil, err
	}
	dois := map[string]bool{}
	for _, key := range keys {
		intake, err := store.Capture(ctx, key)
		if err != nil {
			return nil, err
		}
		var citation struct {
			DOI string `json:"DOI"`
		}
		// An item whose CSL-JSON does not decode names no DOI to compare.
		if json.Unmarshal(intake.Association.Citation, &citation) == nil && citation.DOI != "" {
			dois[literature.NormalizeDOI(citation.DOI)] = true
		}
	}
	return dois, nil
}

// readLiteratureWatermark is a query's position, a day, or since where it has none.
func readLiteratureWatermark(ctx context.Context, store objectstore.Store, key string, since time.Time) (time.Time, error) {
	object, err := store.Get(ctx, key)
	if errors.Is(err, objectstore.ErrNotFound) {
		return since, nil
	}
	if err != nil {
		return time.Time{}, fmt.Errorf("read watermark: %w", err)
	}
	day, err := time.Parse(time.DateOnly, strings.TrimSpace(string(object.Data)))
	if err != nil {
		return time.Time{}, fmt.Errorf("parse watermark: %w", err)
	}
	return day, nil
}

func renderLiterature(ctx context.Context, result literatureResult, asJSON bool, stdout, stderr io.Writer) error {
	result.SchemaVersion = literatureResultVersion
	if asJSON {
		return console.Result{
			Operation: "capture-pull-literature",
			Status:    console.StatusOK,
			Summary:   result.summary(),
			Data:      result,
		}.WriteJSON(stdout)
	}
	out := theme.NewWriter(stderr)
	cli.Writef(out, "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", result.summary(), ""))
	if result.NotOpen+result.FullTextFailed > 0 {
		cli.Writef(out, "%s\n", cliLines(ctx, stderr).Note("cappy-corpus",
			fmt.Sprintf("%d full texts not open, %d not fetched this time", result.NotOpen, result.FullTextFailed)))
	}
	return nil
}

func recordLiteratureRun(ctx context.Context, recorder *runlogapp.Recorder, runID runlogdomain.RunID, startedAt time.Time, outputs []runlogapp.Artifact, runErr error) {
	record := runlogapp.Record{
		ID:                runID,
		Tool:              "mario literature",
		InvocationSummary: "cappy-corpus capture pull literature",
		StartedAt:         startedAt,
		FinishedAt:        time.Now().UTC(),
		Outputs:           outputs,
	}
	// A run that cannot be recorded does not undo the captures it stored.
	if runErr != nil {
		_, _ = recorder.RecordFailed(ctx, record, runlogdomain.RunError{Code: "capture_failed", Message: runErr.Error()})
		return
	}
	_, _ = recorder.RecordCompleted(ctx, record)
}

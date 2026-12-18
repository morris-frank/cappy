package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/artifactstore"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/pgprojection"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/objectstore/localfs"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/secrets"
	"github.com/morris-frank/cappy/internal/runlog/adapter/runstore"
	runlogdomain "github.com/morris-frank/cappy/internal/runlog/domain"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
)

// envBlocklistPepper keys every blocklist entry, and is kept apart from the
// list: intakedomain.Blocklist's doc says why.
const envBlocklistPepper = "CAPPY_BLOCKLIST_PEPPER"

// blocklistPepper is the pepper, nil where none resolves: a store holding
// entries then refuses every Put rather than store what it cannot rule out.
func blocklistPepper() []byte {
	pepper, err := secrets.Resolve(envBlocklistPepper)
	if err != nil {
		return nil
	}
	return []byte(pepper)
}

// newPurgeCmd builds `cappy-corpus corpus purge`: the one path that destroys a
// meeting cappy holds, on purpose (artifactstore's fourth exception).
func newPurgeCmd() *cobra.Command {
	var remove bool
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-purge")
	cmd.Long = `Remove a meeting and everything derived from it, and block every source it
came from, so no key, person or pass captures it again. stdin's first line
names it, so no shell history does: a rendered meeting note's path, a
meeting's sha256:… hash as the corpus page copies it, or a bare Jamie meeting
id (blocked even when nothing is held).

  echo "$HOME/vault/meetings/2026-10-01 Thursday Meeting.md" | cappy-corpus corpus purge
  echo "sha256:69e4…6e32" | cappy-corpus corpus purge
  ... | cappy-corpus corpus purge --delete

Every assembly of the meeting goes, and every capture any of them cites,
whatever its source: a meeting merged from Jamie and Teams goes whole. With
them go their proposals, the overrides anchored on them alone, the run
records naming them, their extractions and their vault notes. On a
workstation hosted custody is purged, through config.toml's [fetch] bucket;
elsewhere this data root, and the bucket too where CAPPY_GCS_BUCKET names one.
Without --delete it only lists what it would remove.

Out of reach: teammates' copies, what was sent to a model, and logs. Where
CAPPY_CORPUS_DATABASE_URL is set, the listing drops it at once and owes the
search index its deletion.
Where CAPPY_CORPUS_INDEX=meilisearch, the Meilisearch corpus index is purged
at once; internal/search/adapter/meilisearch/README.md says what it keeps.`
	cmd.Flags().BoolVar(&remove, "delete", false, "Block and remove what is listed, instead of listing it")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		line, _ := bufio.NewReader(cmd.InOrStdin()).ReadString('\n')
		target, err := readPurgeTarget(strings.TrimSpace(line))
		if err != nil {
			return cli.InvalidInvocation(cmd, "%s", err)
		}
		pepper := blocklistPepper()
		if remove && len(pepper) == 0 {
			return cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("%s is unset: a purge it cannot block would be captured again", envBlocklistPepper))
		}
		var index *corpusPurge
		if remove {
			if index, err = newCorpusPurge(); err != nil {
				return err
			}
		}
		return purge(cmd.Context(), target, pepper, remove, index, cmd.OutOrStdout(), cmd.ErrOrStderr())
	}
	return cmd
}

// purgeTarget is what a purge starts from: a note's hashes or a Jamie
// meeting, widened by what each store finds until no store adds to it, since
// two stores hold one meeting's captures under different bytes.
type purgeTarget struct {
	seeds   []string
	sources []intakedomain.Source
}

var (
	jamieID     = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)
	contentHash = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// readPurgeTarget reads a note's frontmatter, marioRender and marioInputs,
// takes a content hash as a seed, or takes the line as a Jamie id.
func readPurgeTarget(line string) (purgeTarget, error) {
	if line == "" {
		return purgeTarget{}, errors.New("stdin names no note and no Jamie id")
	}
	if contentHash.MatchString(line) {
		return purgeTarget{seeds: []string{line}}, nil
	}
	if !strings.HasSuffix(line, ".md") {
		// A Jamie id is one token; anything else, a usage text piped in by
		// mistake, would be blocked as an id that names nothing.
		if !jamieID.MatchString(line) {
			return purgeTarget{}, fmt.Errorf("%q is neither a note's path ending .md nor a Jamie id", line)
		}
		return purgeTarget{sources: []intakedomain.Source{{Kind: intakedomain.SourceKindJamie, Locator: jamie.Locator(line)}}}, nil
	}
	body, err := os.ReadFile(line)
	if err != nil {
		return purgeTarget{}, err
	}
	render, inputs := noteLineage(string(body))
	if render == "" {
		return purgeTarget{}, fmt.Errorf("%s names no marioRender: not a meeting note cappy wrote", line)
	}
	return purgeTarget{seeds: append(inputs, render)}, nil
}

// noteLineage is a note's marioRender and marioInputs, from its frontmatter.
func noteLineage(body string) (render string, inputs []string) {
	front, ok := strings.CutPrefix(body, "---\n")
	if !ok {
		return "", nil
	}
	front, _, _ = strings.Cut(front, "\n---")
	inInputs := false
	for _, line := range strings.Split(front, "\n") {
		value := func(s string) string { return strings.Trim(strings.TrimSpace(s), `"`) }
		switch {
		case strings.HasPrefix(line, "marioRender:"):
			render, inInputs = value(strings.TrimPrefix(line, "marioRender:")), false
		case strings.HasPrefix(line, "marioInputs:"):
			inInputs = true
		case inInputs && strings.HasPrefix(strings.TrimSpace(line), "- "):
			inputs = append(inputs, value(strings.TrimPrefix(strings.TrimSpace(line), "- ")))
		default:
			inInputs = false
		}
	}
	return render, inputs
}

// purgeStore is one custody root a purge reaches.
type purgeStore struct {
	where string
	data  objectstore.Store
	// projected is the custody serve's projection describes, whose lineage
	// sql selects rather than reads whole.
	projected bool
	plan      purgePlan
	stored    []meetingdomain.StoredMeeting          // scannedLineage's, every one
	read      map[string]meetingdomain.StoredMeeting // purgeLineage's, by hash
	scanned   map[intakedomain.SourceKind][]purgeCapture
}

// corpusPurger is the Meilisearch corpus index as a purge reaches it.
type corpusPurger interface {
	Purge(ctx context.Context, locators []string) error
}

// corpusPurge removes a purge's documents from the Meilisearch corpus index,
// each locator once though several stores' plans name it. A nil corpusPurge
// is the switch off, and removes nothing.
type corpusPurge struct {
	index corpusPurger
	done  map[string]bool
}

// newCorpusPurge is the index cappy-corpus's switch names (meili.go), nil
// where it is off. On but unconfigured is a refusal before anything is
// blocked: a purge that cannot reach the index would leave it holding the
// meeting.
func newCorpusPurge() (*corpusPurge, error) {
	on, client := meiliSwitch()
	if !on {
		return nil, nil
	}
	if client == nil {
		return nil, cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("$%s names meilisearch, but $%s and $%s are not both set", envCorpusIndex, envMeiliURL, envMeiliKey))
	}
	return &corpusPurge{index: client, done: map[string]bool{}}, nil
}

// remove purges locators not yet purged from the index.
func (c *corpusPurge) remove(ctx context.Context, locators []string) error {
	if c == nil {
		return nil
	}
	var todo []string
	for _, l := range locators {
		if !c.done[l] && !slices.Contains(todo, l) {
			todo = append(todo, l)
		}
	}
	if err := c.index.Purge(ctx, todo); err != nil {
		return fmt.Errorf("the meilisearch corpus index: %w", err)
	}
	for _, l := range todo {
		c.done[l] = true
	}
	return nil
}

// purge plans every store, lists the plan, and with remove carries it out,
// in index too where the switch is on.
func purge(ctx context.Context, target purgeTarget, pepper []byte, remove bool, index *corpusPurge, stdout, stderr io.Writer) error {
	stores, err := openPurgeStores()
	if err != nil {
		return err
	}
	documents, hashes, err := closePurgePlans(ctx, stores, target)
	if err != nil {
		return err
	}
	if err := findCitingRemovals(ctx, stores); err != nil {
		return err
	}
	notes, err := purgeNotes(documents, hashes)
	if err != nil {
		return err
	}

	out := cliLines(ctx, stderr)
	reportPurge(stdout, stores, notes)
	if !remove {
		cli.Writef(stderr, "%s\n", out.Note("cappy-corpus", "a dry run; --delete blocks and removes these"))
		return nil
	}

	if err := executePurge(ctx, stores, notes, pepper, index); err != nil {
		return err
	}
	cli.Writef(stderr, "%s\n", out.Result("cappy-corpus", "purged and blocked", ""))
	if index != nil {
		cli.Writef(stderr, "%s\n", out.Note("cappy-corpus", "the meilisearch corpus index no longer holds it; internal/search/adapter/meilisearch/README.md says what its disk keeps"))
	}
	return nil
}

// openPurgeStores is every custody root a purge reaches: on a workstation
// hosted custody alone, as corpus search reads it; elsewhere the bucket where
// CAPPY_GCS_BUCKET names one, then the data root.
func openPurgeStores() ([]*purgeStore, error) {
	if runtime.Detect() == runtime.Workstation {
		hosted, err := hostedBucket()
		if err != nil {
			return nil, err
		}
		return []*purgeStore{{where: "hosted custody", data: hosted, projected: true}}, nil
	}
	var stores []*purgeStore
	if os.Getenv(envBucket) != "" {
		bucket, err := dataStore()
		if err != nil {
			return nil, err
		}
		stores = append(stores, &purgeStore{where: "the bucket " + os.Getenv(envBucket), data: bucket, projected: true})
	}
	root, err := datadir.Root()
	if err != nil {
		return nil, err
	}
	// The data root is the projected custody only where no bucket is (dataStore).
	return append(stores, &purgeStore{where: root, data: localfs.New(root), projected: len(stores) == 0}), nil
}

// closePurgePlans plans every store until no store adds a hash or a source
// to target, feeding each store what the others found, and returns every
// document and hash the plans name.
func closePurgePlans(ctx context.Context, stores []*purgeStore, target purgeTarget) (documents, hashes map[string]bool, err error) {
	documents, hashes = map[string]bool{}, map[string]bool{}
	for grew := true; grew; {
		grew = false
		for _, s := range stores {
			if s.plan, err = planPurge(ctx, s, target); err != nil {
				return nil, nil, err
			}
			for _, d := range s.plan.documents {
				documents[d] = true
			}
			for h := range s.plan.hashes {
				if !hashes[h] {
					hashes[h], grew = true, true
					target.seeds = append(target.seeds, h)
				}
			}
			for _, b := range s.plan.blocks {
				if !slices.Contains(target.sources, b) {
					target.sources, grew = append(target.sources, b), true
				}
			}
		}
	}
	return documents, hashes, nil
}

// findCitingRemovals fills each store's plan with the keys citing what it
// purges, where it purges anything.
func findCitingRemovals(ctx context.Context, stores []*purgeStore) error {
	for _, s := range stores {
		if len(s.plan.documents) > 0 || len(s.plan.captures) > 0 {
			var err error
			if s.plan.removals, err = citing(ctx, s.data, s.plan.hashes, s.plan.docs, s.plan.intakes); err != nil {
				return err
			}
		}
	}
	return nil
}

// reportPurge lists each store's plan, then the vault notes, on stdout.
func reportPurge(stdout io.Writer, stores []*purgeStore, notes []string) {
	for _, s := range stores {
		s.plan.render(stdout, s.where)
	}
	for _, n := range notes {
		cli.Writef(stdout, "note %s\n", n)
	}
}

// executePurge carries out each store's plan, store by store, then removes
// the vault notes.
func executePurge(ctx context.Context, stores []*purgeStore, notes []string, pepper []byte, index *corpusPurge) error {
	for _, s := range stores {
		if err := s.plan.execute(ctx, s.data, pepper, index); err != nil {
			return err
		}
	}
	for _, n := range notes {
		if err := os.Remove(n); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}

// purgePlan is what one store holds of the meeting, by key.
type purgePlan struct {
	documents []string // document hashes
	labels    []string
	captures  []intakedomain.Intake
	keys      []string // capture keys, one per capture
	hashes    map[string]bool
	blocks    []intakedomain.Source
	removals  []string // overrides, run records, proposals, extractions, caches
	docs      map[string]bool
	intakes   map[string]bool
}

// planPurge finds the meeting's lineage in data: its documents and their
// captures, repeated until the versions a capture's locator holds add no
// document, then what cites them.
func planPurge(ctx context.Context, ps *purgeStore, target purgeTarget) (purgePlan, error) {
	data := ps.data
	if ps.scanned == nil {
		ps.scanned = map[intakedomain.SourceKind][]purgeCapture{}
	}
	lineage, err := purgeLineage(ctx, ps)
	if err != nil {
		return purgePlan{}, err
	}
	store := artifactstore.New(data, nil)
	scan := func(kind intakedomain.SourceKind) ([]purgeCapture, error) {
		if held, ok := ps.scanned[kind]; ok {
			return held, nil
		}
		held, err := readHeld(ctx, store, kind)
		if err == nil {
			ps.scanned[kind] = held
		}
		return held, err
	}

	seeds := slices.Clone(target.seeds)
	plan := purgePlan{blocks: slices.Clone(target.sources)}
	for _, source := range target.sources {
		held, err := scan(source.Kind)
		if err != nil {
			return purgePlan{}, err
		}
		for _, h := range held {
			if h.intake.Source == source && !slices.Contains(seeds, h.intake.Artifact.ContentHash) {
				seeds = append(seeds, h.intake.Artifact.ContentHash)
			}
		}
	}

	seeds, documents, matched, err := growLineage(lineage, seeds, target.sources, scan)
	if err != nil {
		return purgePlan{}, err
	}
	return assemblePurge(plan, seeds, documents, matched), nil
}

// lineageOf is meetingdomain.Lineage of seeds over one custody's documents.
type lineageOf func(seeds []string) ([]meetingdomain.StoredMeeting, map[string]meetingdomain.Part, error)

// purgeLineage is ps's lineageOf. Under sql, for the custody the projection
// describes, it reads by hash only the documents the projection's Lineage
// names, a closed set, so meetingdomain.Lineage over them is its answer
// over every one; otherwise scannedLineage's.
func purgeLineage(ctx context.Context, ps *purgeStore) (lineageOf, error) {
	var listing *pgprojection.Store
	if ps.projected {
		var err error
		if listing, err = servedListing(ctx); err != nil {
			return nil, err
		}
	}
	if listing == nil {
		return scannedLineage(ctx, ps)
	}
	if ps.read == nil {
		ps.read = map[string]meetingdomain.StoredMeeting{}
	}
	docs := docstore.NewReader(ps.data)
	return func(seeds []string) ([]meetingdomain.StoredMeeting, map[string]meetingdomain.Part, error) {
		hashes, err := listing.Lineage(ctx, seeds)
		if err != nil {
			return nil, nil, fmt.Errorf("%w: %w", corpusapp.ErrDependencyUnavailable, err)
		}
		stored := make([]meetingdomain.StoredMeeting, 0, len(hashes))
		for _, hash := range hashes {
			document, ok := ps.read[hash]
			if !ok {
				body, err := docs.Read(ctx, hash)
				if err != nil {
					return nil, nil, err
				}
				if document, err = meetingcontract.Decode(hash, body); err != nil {
					return nil, nil, err
				}
				ps.read[hash] = document
			}
			stored = append(stored, document)
		}
		documents, parts := meetingdomain.Lineage(stored, seeds)
		return documents, parts, nil
	}, nil
}

// scannedLineage is purgeLineage's fallback under off and shadow, and for a
// data root beside the bucket, which no projection describes: every stored
// document, read once.
func scannedLineage(ctx context.Context, ps *purgeStore) (lineageOf, error) {
	if ps.stored == nil {
		stored, err := readStoredMeetings(ctx, ps.data)
		if err != nil {
			return nil, err
		}
		ps.stored = stored
	}
	return func(seeds []string) ([]meetingdomain.StoredMeeting, map[string]meetingdomain.Part, error) {
		documents, parts := meetingdomain.Lineage(ps.stored, seeds)
		return documents, parts, nil
	}, nil
}

// growLineage widens seeds to a fixpoint: each pass reads the lineage of the
// seeds, gathers every capture held under the kinds it or target's sources
// name, and adds the hash of each capture it cites or that shares a cited
// capture's locator, stopping once a pass adds none. It returns the grown
// seeds, the lineage's documents and the captures the last pass matched.
func growLineage(lineage lineageOf, seeds []string, sources []intakedomain.Source, scan func(intakedomain.SourceKind) ([]purgeCapture, error)) ([]string, []meetingdomain.StoredMeeting, []purgeCapture, error) {
	var documents []meetingdomain.StoredMeeting
	var matched []purgeCapture
	for {
		var parts map[string]meetingdomain.Part
		var err error
		if documents, parts, err = lineage(seeds); err != nil {
			return nil, nil, nil, err
		}
		kinds := map[intakedomain.SourceKind]bool{}
		for _, source := range sources {
			kinds[source.Kind] = true
		}
		for _, d := range documents {
			for _, s := range d.Meeting.Sources {
				kinds[intakedomain.SourceKind(s)] = true
			}
		}
		ids, locators := map[string]bool{}, map[intakedomain.Source]bool{}
		for _, p := range parts {
			ids[p.IntakeID] = true
		}
		var all []purgeCapture
		for kind := range kinds {
			held, err := scan(kind)
			if err != nil {
				return nil, nil, nil, err
			}
			all = append(all, held...)
		}
		cited := func(h purgeCapture) bool {
			_, part := parts[h.intake.Artifact.ContentHash]
			return part || ids[string(h.intake.ID)] || slices.Contains(seeds, h.intake.Artifact.ContentHash)
		}
		for _, h := range all {
			if cited(h) {
				locators[h.intake.Source] = true
			}
		}
		matched = matched[:0]
		grew := false
		for _, h := range all {
			if cited(h) || locators[h.intake.Source] {
				matched = append(matched, h)
				if !slices.Contains(seeds, h.intake.Artifact.ContentHash) {
					seeds, grew = append(seeds, h.intake.Artifact.ContentHash), true
				}
			}
		}
		if !grew {
			break
		}
	}
	return seeds, documents, matched, nil
}

// assemblePurge fills plan from the fixpoint's result: every seed and document
// hash, each document's hash and label, and each matched capture, its key, and
// its locator as a block where plan does not already block it.
func assemblePurge(plan purgePlan, seeds []string, documents []meetingdomain.StoredMeeting, matched []purgeCapture) purgePlan {
	plan.hashes = map[string]bool{}
	for _, s := range seeds {
		plan.hashes[s] = true
	}
	docs := map[string]bool{}
	for _, d := range documents {
		plan.documents = append(plan.documents, d.Hash)
		plan.labels = append(plan.labels, d.Meeting.Label())
		plan.hashes[d.Hash], docs[d.Hash] = true, true
	}
	intakes := map[string]bool{}
	for _, h := range matched {
		plan.captures = append(plan.captures, h.intake)
		plan.keys = append(plan.keys, h.key)
		intakes[string(h.intake.ID)] = true
		if !slices.Contains(plan.blocks, h.intake.Source) {
			plan.blocks = append(plan.blocks, h.intake.Source)
		}
	}
	plan.docs, plan.intakes = docs, intakes
	return plan
}

// citing names every other key that cites the purged hashes: overrides
// anchored on them alone and the withdrawals of those, run records naming a
// capture or document, transcript proposals keyed to a document, extractions
// of the bytes, and the hosted read cache, which holds them whole.
func citing(ctx context.Context, data objectstore.Store, hashes, docs, intakes map[string]bool) ([]string, error) {
	var keys []string
	overrides, err := overridestore.New(data).List(ctx)
	if err != nil {
		return nil, err
	}
	gone := map[string]bool{}
	for grew := true; grew; {
		grew = false
		for _, o := range overrides {
			anchored := len(o.Anchors) > 0
			for _, a := range o.Anchors {
				anchored = anchored && hashes[a]
			}
			if !gone[o.Hash] && (anchored || (len(o.Anchors) == 0 && gone[o.Revokes])) {
				gone[o.Hash], grew = true, true
				keys = append(keys, path.Join("meetings/overrides", strings.TrimPrefix(o.Hash, "sha256:")+".override.json"))
			}
		}
	}

	runs, err := runstore.New(data).ListRuns(ctx)
	if err != nil {
		return nil, err
	}
	for _, run := range runs {
		if runCites(run, hashes, intakes) {
			keys = append(keys, path.Join(runstore.Dir, string(run.ID)+".run.json"))
		}
	}

	proposals, err := data.List(ctx, proposalStagingPrefix)
	if err != nil {
		return nil, err
	}
	for _, key := range proposals {
		object, err := data.Get(ctx, key)
		if err != nil {
			return nil, err
		}
		var proposal meetingapp.TranscriptProposal
		if json.Unmarshal(object.Data, &proposal) == nil && docs[proposal.Key] {
			keys = append(keys, key)
		}
	}

	for hash := range hashes {
		base := "extractions/sha256-" + strings.TrimPrefix(hash, "sha256:")
		for _, key := range []string{base + ".md", base + ".raw.md"} {
			if _, err := data.Get(ctx, key); err == nil {
				keys = append(keys, key)
			}
		}
	}
	if _, err := data.Get(ctx, "index/reads.json.gz"); err == nil {
		keys = append(keys, "index/reads.json.gz")
	}
	slices.Sort(keys)
	return keys, nil
}

func runCites(run runlogdomain.Run, hashes, intakes map[string]bool) bool {
	if run.Intake != nil && intakes[string(*run.Intake)] {
		return true
	}
	for _, ref := range slices.Concat(run.Inputs, run.Outputs) {
		if hashes[ref.ContentHash] {
			return true
		}
	}
	return false
}

// render lists the plan under where it is.
func (p purgePlan) render(w io.Writer, where string) {
	cli.Writef(w, "in %s:\n", where)
	for i, d := range p.documents {
		cli.Writef(w, "  document %s %s\n", strings.TrimPrefix(d, "sha256:")[:12], p.labels[i])
	}
	for _, c := range p.captures {
		cli.Writef(w, "  capture %s %s %q\n", c.Source.Kind, c.Association.OccurredAt.Format("2006-01-02"), c.Association.Title)
	}
	for _, s := range p.blocks {
		cli.Writef(w, "  block %s\n", s.Kind)
	}
	for _, k := range p.removals {
		cli.Writef(w, "  remove %s\n", k)
	}
}

// execute blocks first, so no pass stores again what it then removes, then
// removes the meeting from index, before custody, so a failure there leaves
// the plan whole for a rerun to complete.
func (p purgePlan) execute(ctx context.Context, data objectstore.Store, pepper []byte, index *corpusPurge) error {
	store := artifactstore.New(data, pepper)
	for _, s := range p.blocks {
		if err := store.Block(ctx, s); err != nil {
			return err
		}
	}
	if err := index.remove(ctx, p.locators()); err != nil {
		return err
	}
	if err := purgeListing(ctx, data, p.keys, p.captures); err != nil {
		return fmt.Errorf("corpus listing: %w", err)
	}
	// The meeting projection drops the documents before custody does, as the
	// index: their grants end first, and a failure leaves the plan to rerun.
	if err := projectWrite(ctx, data, nil, p.documents, 0); err != nil {
		return err
	}
	remover, ok := data.(objectstore.Remover)
	if !ok {
		return fmt.Errorf("%T cannot remove", data)
	}
	removals := slices.Clone(p.removals)
	for _, d := range p.documents {
		removals = append(removals, docstore.Key(d))
	}
	for _, key := range removals {
		if err := remover.Remove(ctx, key); err != nil && !errors.Is(err, objectstore.ErrNotFound) {
			return fmt.Errorf("remove %s: %w", data.Location(key), err)
		}
	}
	for _, key := range p.keys {
		if err := store.Purge(ctx, key); err != nil {
			return err
		}
	}
	return nil
}

// locators is every locator the corpus index may hold the meeting under:
// each document's hash, a meeting's locator, and each capture's source
// locator, a conversation's.
func (p purgePlan) locators() []string {
	locators := slices.Clone(p.documents)
	for _, c := range p.captures {
		locators = append(locators, c.Source.Locator)
	}
	return locators
}

// purgeCapture is one sidecar read back, with the key its bytes are at.
type purgeCapture struct {
	key    string
	intake intakedomain.Intake
}

// readHeld reads every capture of kind, sixteen at a time: a bucket answers
// each read on its own round trip.
func readHeld(ctx context.Context, store artifactstore.Store, kind intakedomain.SourceKind) ([]purgeCapture, error) {
	keys, err := store.List(ctx, kind)
	if err != nil {
		return nil, err
	}
	held := make([]purgeCapture, len(keys))
	errs := make([]error, len(keys))
	parallel(len(keys), func(i int) {
		held[i].key = keys[i]
		held[i].intake, errs[i] = store.Capture(ctx, keys[i])
	})
	return held, errors.Join(errs...)
}

// readStoredMeetings reads every stored meeting document, sixteen at a time.
func readStoredMeetings(ctx context.Context, data objectstore.Store) ([]meetingdomain.StoredMeeting, error) {
	docs := docstore.NewReader(data)
	hashes, err := docs.List(ctx)
	if err != nil {
		return nil, err
	}
	stored := make([]meetingdomain.StoredMeeting, len(hashes))
	errs := make([]error, len(hashes))
	parallel(len(hashes), func(i int) {
		body, err := docs.Read(ctx, hashes[i])
		if err == nil {
			stored[i], err = meetingcontract.Decode(hashes[i], body)
		}
		errs[i] = err
	})
	return stored, errors.Join(errs...)
}

func parallel(n int, do func(int)) {
	var wg sync.WaitGroup
	slots := make(chan struct{}, 16)
	for i := range n {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			do(i)
		}()
	}
	wg.Wait()
}

// purgeNotes is every vault note naming a purged document or capture.
func purgeNotes(documents, hashes map[string]bool) ([]string, error) {
	vault := os.Getenv(envVaultDir)
	if vault == "" {
		return nil, nil
	}
	var notes []string
	err := filepath.WalkDir(filepath.Join(vault, "meetings"), func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return fs.SkipAll
		}
		if err != nil || d.IsDir() || !strings.HasSuffix(p, ".md") {
			return err
		}
		body, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		render, inputs := noteLineage(string(body))
		if documents[render] || slices.ContainsFunc(inputs, func(h string) bool { return hashes[h] }) {
			notes = append(notes, p)
		}
		return nil
	})
	return notes, err
}

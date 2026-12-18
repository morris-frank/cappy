package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/morris-frank/cappy/internal/intake/adapter/favicon"
	"github.com/morris-frank/cappy/internal/intake/adapter/feedtopic"
	"github.com/morris-frank/cappy/internal/intake/adapter/jamie"
	intakedomain "github.com/morris-frank/cappy/internal/intake/domain"
	llmapp "github.com/morris-frank/cappy/internal/llm/app"
	"github.com/morris-frank/cappy/internal/meeting/adapter/docstore"
	"github.com/morris-frank/cappy/internal/meeting/adapter/note"
	"github.com/morris-frank/cappy/internal/meeting/adapter/overridestore"
	meetingapp "github.com/morris-frank/cappy/internal/meeting/app"
	meetingcontract "github.com/morris-frank/cappy/internal/meeting/contract"
	meetingdomain "github.com/morris-frank/cappy/internal/meeting/domain"
	"github.com/morris-frank/cappy/internal/platform/cli"
	"github.com/morris-frank/cappy/internal/platform/config"
	"github.com/morris-frank/cappy/internal/platform/console"
	"github.com/morris-frank/cappy/internal/platform/datadir"
	"github.com/morris-frank/cappy/internal/platform/entra"
	"github.com/morris-frank/cappy/internal/platform/iap"
	"github.com/morris-frank/cappy/internal/platform/kernel/slackid"
	"github.com/morris-frank/cappy/internal/platform/objectstore"
	"github.com/morris-frank/cappy/internal/platform/runtime"
	"github.com/morris-frank/cappy/internal/platform/steptrace"
	"github.com/morris-frank/cappy/internal/platform/theme"
	searchdomain "github.com/morris-frank/cappy/internal/search/domain"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/hidestore"
	"github.com/morris-frank/cappy/internal/surface/corpus/adapter/sharestore"
	corpusapp "github.com/morris-frank/cappy/internal/surface/corpus/app"
	"github.com/morris-frank/cappy/internal/teamvault/adapter/gitremote"
)

// envPort is where Cloud Run says to listen.
const envPort = "PORT"

// The bounds on an inbound request, which are the inverse of what
// internal/platform/httpx bounds. There is deliberately no WriteTimeout: a
// write deadline is one a streaming answer would be cut by without anything
// saying why.
const (
	readHeaderTimeout = 10 * time.Second
	readTimeout       = 30 * time.Second
	idleTimeout       = 120 * time.Second
	shutdownGrace     = 10 * time.Second
)

// The environment `serve` reads. One is a credential, the team vault's
// deploy key (serve_git.go); the corpus routes hold none, and the public
// sources are config.toml's.
//
// The port defaults apart from the worker's API (cmd/cappy-worker's
// serve_api.go) because the two collide nowhere hosted — a container runs one
// of them and sets $PORT — and a workstation may run both.
const (
	envCorpusHTTPAddr = "CAPPY_CORPUS_HTTP_ADDR"
	// defaultCorpusHTTPAddr is loopback where nobody is known: without
	// envIAPWorkforcePool this listener authenticates nobody, so its interface
	// is the whole of who can read the public corpus, and serveCorpus refuses
	// any other.
	defaultCorpusHTTPAddr = "127.0.0.1"
	defaultServePort      = "8081"
	// envIAPAudience is the backend IAP signs its assertions for.
	envIAPAudience = "CAPPY_IAP_AUDIENCE"
	// envIAPWorkforcePool is the pool a reader must be a subject of, as
	// locations/global/workforcePools/<id>, and stating it is what puts the
	// listener behind IAP: every request is verified before any route runs,
	// the default bind widens to every interface, and a verified reader is
	// answered every meeting, conversation and document whose roster carries
	// their address as well as the public sources. Unset, nobody is known and only
	// loopback may be bound. An audience without it is refused: an assertion
	// from Google sign-in is validly signed and names nobody we employ.
	envIAPWorkforcePool = "CAPPY_IAP_WORKFORCE_POOL"
	// envEntraTenant and envEntraAudience put an Entra bearer token beside
	// the IAP assertion, for a caller reaching the listener around IAP on the
	// gateway's /entra/ path (entra's doc). Only beside the pool: in the
	// public scope, that path would hand the corpus to the whole internet.
	envEntraTenant   = "CAPPY_ENTRA_TENANT"
	envEntraAudience = "CAPPY_ENTRA_AUDIENCE"
	// envAPIOperator is cappy-worker's: who sits at this workstation, and under
	// --operator every loopback request's reader.
	envAPIOperator = "CAPPY_API_OPERATOR"
)

// newServeCmd builds `cappy-corpus serve`.
func newServeCmd() *cobra.Command {
	cmd := cli.OperationCmd(console.SurfaceCorpus, "cappy-corpus", "corpus-serve")
	cmd.Annotations = map[string]string{cli.ProfileAnnotation: runtime.Daemon.String()}
	var opts corpusServeOptions
	cmd.Flags().BoolVar(&opts.operator, "operator", false,
		"answer every loopback request as "+envAPIOperator+": this workstation's own corpus, its transcript form included")
	cmd.Flags().BoolVar(&opts.excluded, "excluded", false,
		"with --operator, also list the meetings an exclude hides (one deleted in Jamie, say), each tagged as such")
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		return serveCorpus(cmd.Context(), cmd.ErrOrStderr(), opts)
	}
	return cmd
}

// serveCorpus answers the corpus over REST until the host signals.
//
// One of the estate's two inbound listeners, and its argument is **reach for
// agents and other machines**: the public corpus was answerable to somebody
// with `cappy-corpus` on their PATH and to nothing else, and an agent or a
// teammate's machine can use neither a Cobra tree nor this machine's data root.
// It is not the worker's API, and it is a listener of its own rather than
// routes on that one: the worker's API writes and holds no custody, and this
// answers only custody.
//
// The desk's account scope is routes here (capture-list, capture-read and
// vault-changes), not a third listener, because its argument is this one's:
// another machine reaching custody it may read. Same reader, same rule, same
// gate. A third listener would be a second place deciding what a reader may
// read, and the two could drift apart. Its bytes are what a copy wants and
// its documents what an agent wants, and both are custody.
//
// Three shapes, decided by CAPPY_IAP_WORKFORCE_POOL and --operator. Neither, it
// is the public scope on loopback: a config naming nothing public, or a bind
// beyond loopback, is exit 2 before anything binds, because a listener that
// knows nobody is protected by its interface alone. --operator is this
// workstation's corpus on the same loopback, every request CAPPY_API_OPERATOR's
// and its transcript form and agent sessions open, the TUI browser's reach
// on a page. The pool
// set, it is the team's corpus behind IAP: every
// request carries a verified reader or is 401, and a reader is answered the
// public sources and whatever the attendee rule gives them (teamCorpus).
// [search] public is read once either way, and a never-public source there
// is exit 2; a changed config takes a restart. A request answers from the
// corpus listing under CAPPY_CORPUS_PROJECTION=sql (corpusIndex), a hosted
// serve in no other mode, else on a data root directory from the live
// projection held until the root changes (projectedCorpus), and a read
// writes nothing: no
// artifact, no run record, for search's reason.
//
// The page at / is the same answers server-rendered for a browser, and is
// neither a row nor a third listener: it reads only what REST would.
// REST and the page are GET only, the mux's rule. The three writes
// are behind IAP alone: uploadPath (serve_custody.go), sessionUploadPath
// (serve_session_upload.go), and the page's
// transcript form, which files a transcript against its meeting (serve_transcript.go);
// teamsPath's opt-in sign-in is behind IAP alone too (serve_teams.go). A
// known reader's page also hides an item from them alone (serve_hide.go) and
// records an override over captures they may read (serve_override.go), and
// fetches a Jamie meeting they may correct again (serve_jamie_refetch.go).
// mergeReviewPath's link and separate are --operator's and, for a pair of
// meetings MayRead grants them both of, a verified reader's
// (serve_merge_review.go). The request log is method and status and nothing else, for both.
//
// jamieWebhookPath is the one route no identifier answers, in every shape, and
// its argument is its own: **a meeting arrives without waiting for the hourly
// sweep.** Jamie pushes meeting.completed and can carry neither an IAP
// assertion nor an Entra bearer, so, as with the worker's GitHubWebhookPath,
// a delivery is believed only on its signature, under its own secret. A
// verified one starts `capture pull jamie`'s pass in this process, which is
// why serve's runtime holds CAPPY_JAMIE_API_KEY and custody's write; rejected,
// starting the hosted sweep's Cloud Run job, which needs run.jobs.run and a
// client of its own (serve_jamie_webhook.go).
// This package's tests hold all of it, with each surface's conformance walk.
//
// corpusServeOptions are --operator's and what only the tests set: ready, when non-nil, is sent the
// listening address, iapKeysURL replaces Google's key set, and completer
// answers the page's transcript proposals in OpenRouter's place, and vault
// stands in for GitHub behind the team vault's git remote.
type corpusServeOptions struct {
	operator   bool
	excluded   bool
	ready      chan<- string
	iapKeysURL string
	completer  llmapp.Completer
	vault      gitremote.Upstream
	// batchBudget, where set, stands in for sessionBatchBudget.
	batchBudget time.Duration
	// jamie, where set, stands in for Jamie behind CAPPY_JAMIE_API_KEY, the
	// webhook's passes and the page's fetch again alike.
	jamie jamie.API
}

// serveScope is which of the three shapes serveCorpus answers in, read from
// the environment and --operator before anything binds.
type serveScope struct {
	audience, pool string
	// identified is the pool's presence: the listener is behind IAP.
	identified bool
	bearer     *entra.Verifier
	// operator is --operator's reader, empty in the other two shapes.
	operator string
}

// known answers whether serveCorpus knows its reader, behind IAP or as
// --operator's: every shape but the public one.
func (s serveScope) known() bool { return s.identified || s.operator != "" }

func resolveServeScope(ctx context.Context, operatorFlag bool) (serveScope, error) {
	scope := serveScope{
		audience: strings.TrimSpace(os.Getenv(envIAPAudience)),
		pool:     strings.TrimSpace(os.Getenv(envIAPWorkforcePool)),
	}
	if scope.audience != "" && scope.pool == "" {
		return scope, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s is set and %s is not: no reader could verify", envIAPAudience, envIAPWorkforcePool))
	}
	// The pool is what puts the listener behind IAP. The audience can only
	// be known once the gateway's backend exists, which needs this service
	// first; until it is stated every request is refused, never believed.
	scope.identified = scope.pool != ""
	bearer, err := entra.Configured(os.Getenv(envEntraTenant), os.Getenv(envEntraAudience))
	if err != nil {
		return scope, cli.NewExitError(exitInvalidInvocation, err)
	}
	if bearer != nil && !scope.identified {
		return scope, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s is set and %s is not: a bearer token is never believed in the public scope", envEntraTenant, envIAPWorkforcePool))
	}
	scope.bearer = bearer
	// --operator is the third shape: loopback still, and still no
	// credential, but a known reader, as the worker's API is on a
	// workstation. A flag rather than the variable's presence, because the
	// public scope is what an agent on this machine is pointed at.
	if operatorFlag {
		scope.operator = strings.TrimSpace(os.Getenv(envAPIOperator))
		switch {
		case scope.identified:
			return scope, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("--operator and %s: behind IAP every reader is verified, never assumed", envIAPWorkforcePool))
		case scope.operator == "":
			return scope, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("--operator needs %s to name who sits here", envAPIOperator))
		}
	}
	if scope.identified && scope.audience == "" {
		slog.WarnContext(ctx, "corpus surface: no IAP audience is stated, so every request is refused", "variable", envIAPAudience)
	}
	return scope, nil
}

func serveCorpus(ctx context.Context, stderr io.Writer, opts corpusServeOptions) error {
	ctx = withServedArrivals(ctx)
	scope, err := resolveServeScope(ctx, opts.operator)
	if err != nil {
		return err
	}
	served, err := buildCorpus(stderr, scope, opts.excluded, cmp.Or(opts.batchBudget, sessionBatchBudget))
	if err != nil {
		return err
	}
	if served.corpus.index != nil {
		served.corpus.index.projection = ctx
		served.corpus.index.warm()
	}
	openServedProjection(ctx)
	go runProjectionUpkeep(ctx, served.data)
	// One Jamie key and one runner, the webhook's and the page's fetch again.
	client := serveJamieClient(opts.jamie)
	webhook := newJamieWebhook(ctx, slog.Default(), client)
	mux, vault, err := mountCorpusRoutes(served, scope, opts, jamieRefetcher{passes: webhook.passes, client: client})
	if err != nil {
		return err
	}
	handler := withJamieWebhook(identifyCorpus(mux, served, scope, opts.iapKeysURL, vault), webhook)
	return listenAndServeCorpus(ctx, stderr, handler, served.data, scope, opts.ready)
}

// servedCorpus is what serveCorpus's routes read: the teamCorpus, its
// answers, the data root it reads and config.toml as it stood at start.
type servedCorpus struct {
	corpus  teamCorpus
	answers *corpusapp.Answers
	data    objectstore.Store
	cfg     config.Config
}

// buildCorpus is the teamCorpus scope serves and its answers: [search]
// public's sources, refused where nothing is public and nobody is known.
//
// excluded is --excluded's: the operator's own live projection alone, hidden
// meetings in it, so neither the hosted index nor Meilisearch is read, both
// having filed those meetings out.
func buildCorpus(stderr io.Writer, scope serveScope, excluded bool, batchBudget time.Duration) (servedCorpus, error) {
	if excluded && (scope.operator == "" || os.Getenv(envBucket) != "") {
		return servedCorpus{}, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("--excluded is --operator's, over this workstation's data root and not %s", envBucket))
	}
	sources, err := publicSources()
	switch {
	case err == nil:
	case errors.Is(err, errNothingPublic) && !scope.known():
		return servedCorpus{}, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%w: %s has no [search] public sources; --operator serves this workstation's whole corpus", errNothingPublic, config.FileName))
	case !errors.Is(err, errNothingPublic):
		return servedCorpus{}, err
	}
	data, err := dataStore()
	if err != nil {
		return servedCorpus{}, err
	}
	cfg, err := config.LoadFromDataDir()
	if err != nil {
		return servedCorpus{}, cli.NewExitError(exitInvalidInvocation, err)
	}
	slack, err := rosterSlack(cfg)
	if err != nil {
		return servedCorpus{}, err
	}
	shared, err := sharedReaders(cfg.Serve)
	if err != nil {
		return servedCorpus{}, err
	}
	corpus := teamCorpus{sources: sources, operator: scope.operator != "", admins: newCorpusAdmin(cfg, data).admins, shared: shared, stderr: stderr, index: &corpusIndex{data: data}, meili: corpusIndexReads(), slack: slack, cache: newPageCache(), batchBudget: batchBudget}
	if scope.known() {
		hides, shares := hidestore.New(data), sharestore.New(data)
		corpus.hides, corpus.shares = &hides, &shares
		for _, member := range cfg.Roster {
			corpus.team = append(corpus.team, readerKey(member.Email))
		}
	}
	if os.Getenv(envBucket) == "" {
		root, err := datadir.Root()
		if err != nil {
			return servedCorpus{}, err
		}
		corpus.projected = newProjectedCorpus(root)
		corpus.projected.excluded = excluded
	}
	if excluded {
		corpus.index, corpus.meili = nil, nil
	}
	answers := corpusapp.NewAnswers(corpus, corpus).WithSemantic(corpus).WithStatus(sweepStatus{data: data, corpus: corpus}).WithVault(corpus).WithVaultRenderEvery(corpusapp.VaultRenderEvery)
	return servedCorpus{corpus: corpus, answers: answers, data: data, cfg: cfg}, nil
}

// mountCorpusRoutes is every route each shape answers: REST, discovery,
// the page, merge review and, where configured, the vault's git remote,
// which it also returns.
func mountCorpusRoutes(served servedCorpus, scope serveScope, opts corpusServeOptions, refetch jamieRefetcher) (*http.ServeMux, http.Handler, error) {
	rest, err := corpusapp.New(console.Default(), served.answers, slog.Default())
	if err != nil {
		return nil, nil, err
	}
	mux := http.NewServeMux()
	mux.Handle(corpusapp.Prefix+"/", rest.Handler())
	mountDiscovery(mux, served.answers)
	page, err := corpusPage(served, scope, opts.completer, refetch)
	if err != nil {
		return nil, nil, err
	}
	mux.Handle("/", page.Handler())
	newMergeReview(served.data, served.corpus, scope).mount(mux)
	newCorpusAdmin(served.cfg, served.data).mount(mux)
	vault, err := vaultRemote(scope.identified, opts.vault, served.cfg.Serve.VaultReader, served.data)
	if err != nil {
		return nil, nil, err
	}
	if vault != nil {
		mux.Handle(vaultPath+"/", vault)
	}
	return mux, vault, nil
}

// identifyCorpus wraps mux in the identity rule: behind IAP, after mounting
// the routes only it answers (upload, session upload, slice, Teams, dist); as --operator, the
// loopback operator; in the public scope, nobody.
func identifyCorpus(mux *http.ServeMux, served servedCorpus, scope serveScope, iapKeysURL string, vault http.Handler) http.Handler {
	admins := corpusAdmin{admins: served.corpus.admins}
	switch {
	case scope.identified:
		mux.HandleFunc("POST "+uploadPath, served.corpus.upload)
		mux.HandleFunc("POST "+sessionUploadPath, served.corpus.uploadSession)
		slice := strings.ToLower(strings.TrimSpace(served.cfg.Serve.SliceReader))
		mux.HandleFunc("GET "+slicePath, served.corpus.slice(slice))
		newTeamsSignIn(served.cfg.TeamsSignIn).mount(mux)
		mountDist(mux)
		return corpusapp.Identified(admins.mark(mux), iapIdentifier(scope, iapKeysURL, vault != nil, served.cfg.Serve.VaultReader, slice, served.corpus.shared), slog.Default())
	case scope.operator != "":
		return corpusapp.Identified(admins.mark(mux), loopbackOperator(scope.operator), slog.Default())
	}
	return mux
}

// listenAndServeCorpus builds the h2c server over handler, binds
// corpusAddr's address and serves until ctx ends.
func listenAndServeCorpus(ctx context.Context, stderr io.Writer, handler http.Handler, data objectstore.Store, scope serveScope, ready chan<- string) error {
	// h2c beside HTTP/1: Cloud Run caps an HTTP/1 request, and a response
	// that is not chunked, at 32 MiB, and a recording is served with its
	// length. Over h2c, which the service's port named h2c sends, neither cap
	// applies.
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	requests := steptrace.New(steptrace.Options{Surface: "corpus", Logger: slog.Default(), Budget: corpusBudget, Keep: keepTrace(data)})
	defer requests.Close()
	server := &http.Server{
		Protocols:         &protocols,
		Handler:           requests.Handler(corpusapp.Logged(handler, slog.Default())),
		ReadHeaderTimeout: readHeaderTimeout,
		ReadTimeout:       readTimeout,
		IdleTimeout:       idleTimeout,
		ErrorLog:          slog.NewLogLogger(slog.Default().Handler(), slog.LevelWarn),
		// A request carries serve's meeting projection and nothing else of
		// its context, so the transcript check reads it and a write projects.
		BaseContext: func(net.Listener) context.Context { return projectionFrom(context.Background(), ctx) },
	}

	addr, err := corpusAddr(scope.identified)
	if err != nil {
		return err
	}
	var listenConfig net.ListenConfig
	listener, err := listenConfig.Listen(ctx, "tcp", addr)
	if err != nil {
		return cli.NewExitError(exitDependencyUnavailable, fmt.Errorf("listen on %s: %w", addr, err))
	}
	bound := listener.Addr().String()
	slog.InfoContext(ctx, "corpus listening", "addr", bound)
	// A workstation's logger drops Info, and a reader needs the link.
	if !scope.identified {
		cli.Writef(theme.NewWriter(stderr), "%s\n", cliLines(ctx, stderr).Result("cappy-corpus", "serving http://"+bound+"/", ""))
	}
	if ready != nil {
		ready <- bound
	}
	return serveUntilDone(ctx, server, listener)
}

// corpusBudget is steptrace's budget for a page read; a file sent whole, a
// recording, a capture, the vault's git, takes as long as its bytes do and
// is never over it.
func corpusBudget(r *http.Request) time.Duration {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		return 0
	}
	switch {
	case r.URL.Path == "/media", r.URL.Path == "/download", r.URL.Path == "/view", strings.HasPrefix(r.URL.Path, vaultPath+"/"), strings.HasPrefix(r.URL.Path, distPath):
		return 0
	}
	return steptrace.DefaultBudget
}

// keepTrace writes a slow read's flight-recorder window under traces/ in the
// data root, the bucket where serve is hosted: Cloud Run's disk outlives no
// instance.
func keepTrace(data objectstore.Store) func(context.Context, string, io.Reader) error {
	return func(ctx context.Context, name string, snapshot io.Reader) error {
		return data.Create(ctx, path.Join("traces", name), snapshot)
	}
}

// serveUntilDone serves on listener until the server fails or ctx ends, then
// drains what is in flight for shutdownGrace.
func serveUntilDone(ctx context.Context, server *http.Server, listener net.Listener) error {
	served := make(chan error, 1)
	go func() { served <- server.Serve(listener) }()

	var serveErr error
	select {
	case serveErr = <-served:
		if errors.Is(serveErr, http.ErrServerClosed) {
			serveErr = nil
		}
	case <-ctx.Done():
	}
	// A signalled shutdown is a successful end, as the worker's API's is.
	drain, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownGrace)
	defer cancel()
	if err := server.Shutdown(drain); err != nil && serveErr == nil {
		serveErr = err
	}
	return serveErr
}

// corpusPage is the page at /, its forms each opened only in the shape whose
// reader may use them.
func corpusPage(served servedCorpus, scope serveScope, completer llmapp.Completer, refetch jamieRefetcher) (*corpusapp.Page, error) {
	corpus, data := served.corpus, served.data
	page := corpusapp.NewPage(served.answers, slog.Default()).WithSummaries(corpus).WithIcons(pageIcons{store: favicon.NewStore(data), corpus: corpus}).WithTopics(pageTopics{store: feedtopic.NewStore(data), corpus: corpus}, feedTopicList())
	if scope.known() {
		zone, err := operatorZone()
		if err != nil {
			return nil, err
		}
		page.WithProposals(pageProposals{data: data, slack: corpus.slack, zone: zone, held: newHeldProposals()}, served.cfg.Serve.LinearTeam)
		page.WithHides(corpus).WithShares(corpus)
		// Behind IAP alone: --operator's data root holds no meetings corpus,
		// and the operator is a reader there too.
		if scope.identified {
			overrides := pageOverrides{port: overrideWriter{data: data, via: "cappy-corpus serve override", hosted: true, held: corpus.heldOverrides()}, corpus: corpus}
			page.WithOverrides(overrides)
			// The same rule as an override: it reshapes the meeting for
			// all its readers (serve_jamie_refetch.go).
			page.WithJamieRefetches(pageJamieRefetch{overrides: overrides, data: data, run: refetch})
		}
		intake := newTranscriptIntake(data)
		if completer != nil {
			intake = transcriptIntake{data: data, proposer: llmapp.NewTranscriptProposer(completer)}
		}
		page.WithTranscripts(pageTranscripts{intake: intake, slack: corpus.slack, projections: &projectionFlight{}})
	}
	return page, nil
}

// iapIdentifier is who a request behind IAP is: the verified assertion, the
// vault's and the slice's service accounts each beside it where config.toml
// names one, the shared readers' where it names any, and an Entra bearer
// beside all of them where one is configured.
func iapIdentifier(scope serveScope, keysURL string, vault bool, vaultReader, slice string, shared []string) corpusapp.Identifier {
	var keys []iap.Option
	if keysURL != "" {
		keys = append(keys, iap.WithKeysURL(keysURL))
	}
	verifier := iap.New(scope.audience, scope.pool, keys...)
	var identifier corpusapp.Identifier = verifier
	if account := strings.TrimSpace(vaultReader); vault && account != "" {
		identifier = vaultReaderIdentifier{verifier: verifier, account: account}
	}
	if slice != "" {
		identifier = sliceReaderIdentifier{next: identifier, verifier: verifier, account: slice}
	}
	if len(shared) > 0 {
		identifier = sharedReaderIdentifier{next: identifier, verifier: verifier, accounts: shared}
	}
	if scope.bearer != nil {
		identifier = entra.Either{IAP: identifier, Entra: scope.bearer}
	}
	return identifier
}

// corpusAddr is the address serve binds: every interface behind IAP unless
// one is stated, loopback otherwise, and nothing wider without IAP.
func corpusAddr(identified bool) (string, error) {
	port := strings.TrimSpace(os.Getenv(envPort))
	if port == "" {
		port = defaultServePort
	}
	host, stated := os.LookupEnv(envCorpusHTTPAddr)
	host = strings.TrimSpace(host)
	switch {
	case identified && !stated:
		host = "" // every interface: each request is verified
	case host == "":
		host = defaultCorpusHTTPAddr
	}
	if !identified && !loopback(host) {
		return "", cli.NewExitError(exitInvalidInvocation, fmt.Errorf(
			"%s=%s is beyond loopback, and without %s this listener knows nobody", envCorpusHTTPAddr, host, envIAPWorkforcePool))
	}
	return net.JoinHostPort(host, port), nil
}

// loopback answers whether host names only this machine.
func loopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// loopbackOperator is --operator's reader: whoever reached the loopback bind
// is the operator, and a request naming any other host is a page that
// rebound a name of its own to this address, so is nobody. The one exception
// is `tailscale serve`, which proxies under the machine's ts.net name and
// states the tailnet login, stripping any a client sent: the operator's own
// login is the operator from their phone. A rebinding page cannot name a
// ts.net host, so it cannot forge that header under one.
type loopbackOperator string

func (o loopbackOperator) Identify(r *http.Request) (string, error) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if strings.HasSuffix(host, ".ts.net") && r.Header.Get("Tailscale-User-Login") == string(o) {
		return string(o), nil
	}
	if !loopback(host) {
		return "", fmt.Errorf("a request naming host %q, not this machine", r.Host)
	}
	return string(o), nil
}

// teamCorpus is the surface's port over the three projections: the
// conversations and the library's documents (libraryRows) narrowed to the
// validated public sources for anybody, and for a verified reader every
// meeting, conversation and document the attendee rule gives them —
// meeting/domain's and intake/domain's MayRead. It is the
// only thing that implements the port, and the reader it reads is the
// context's, which only a verified credential put there.
type teamCorpus struct {
	sources []intakedomain.SourceKind
	// operator is --operator's: the reader is the person whose workstation
	// this data root is, already the ceiling of what they copied, so no
	// attendee rule narrows it. An agent session's bytes stay unread, being
	// redaction's and not access's.
	operator bool
	// admins hold entitlementCorpusAdmin: verified readers whom, like
	// --operator's, no attendee rule narrows (serve_admin.go).
	admins []string
	// shared are [serve] shared_readers: verified service accounts answered
	// sharedReaderKinds alone, before any other rule (serve_shared_reader.go).
	shared []string
	stderr io.Writer
	// batchBudget is sessionBatchBudget, or a test's.
	batchBudget time.Duration
	// index, where set, is the corpus listing (corpusIndex), answered from
	// in place of the live projection wherever it answers.
	index *corpusIndex
	// projected, where set, holds the live projection between requests
	// (serve_documents.go); unset, every request projects afresh.
	projected *projectedCorpus
	// meili, where set, is the Meilisearch corpus index switched on
	// (meili_reads.go): Search and Semantic answer from it, and
	// Fetch and the rest still from the listing.
	meili *meiliReads
	// slack is who a Slack participant is, as config.toml's [[roster]] says
	// now; its zero value lets no Slack identity grant.
	slack slackid.Directory
	// hides, where set, are the readers' own hides (serve_hide.go), which
	// documents drops for each reader; nil where nobody is known.
	hides *hidestore.Store
	// shares, where set, are the sessions their owners shared with team, the
	// readers on [[roster]] (serve_share.go).
	shares *sharestore.Store
	team   []string
	// cache, where set, holds a page's per-request reads until the index
	// reloads (serve_cache.go).
	cache *pageCache
}

// rosterSlack is config.toml's [[roster]] as the attendee rule reads a
// Slack identity: each row's slack_id and slack_handle as its email. Built
// from the file as it stands each time serve or the sweep starts, so a row
// added re-grants what is already filed (meeting/domain's MayRead).
func rosterSlack(cfg config.Config) (slackid.Directory, error) {
	rows := make([]slackid.Row, 0, len(cfg.Roster))
	for _, member := range cfg.Roster {
		rows = append(rows, slackid.Row{Address: member.Email, UserID: member.SlackID, Handle: member.SlackHandle})
	}
	directory, err := slackid.New(rows)
	if err != nil {
		return slackid.Directory{}, cli.NewExitError(exitInvalidInvocation, fmt.Errorf("%s's [[roster]]: %w", config.FileName, err))
	}
	return directory, nil
}

// mayReadConversation is the conversations' and documents' rule: a public
// source is anybody's, and any other a verified reader's where its roster
// carries them. A meeting's captures are read as the meeting, never twice.
func (p teamCorpus) mayReadConversation(ctx context.Context, capture intakedomain.Intake) bool {
	reader, known := corpusapp.ReaderFrom(ctx)
	kind := capture.Source.Kind
	if known && p.sharedReader(reader) {
		return slices.Contains(sharedReaderKinds, kind)
	}
	if slices.Contains(p.sources, kind) || known && p.readsAll(reader) {
		return true
	}
	return known && !slices.Contains(singleOperatorKinds, kind) && capture.MayRead(reader, p.slack)
}

// mayReadMeeting is the meetings' rule: the attendee rule over participants,
// or anything for --operator and a corpus admin, and never a shared reader's.
func (p teamCorpus) mayReadMeeting(ctx context.Context, participants []meetingdomain.Participant) bool {
	reader, known := corpusapp.ReaderFrom(ctx)
	return known && !p.sharedReader(reader) && (p.readsAll(reader) || meetingdomain.Meeting{Participants: participants}.MayRead(reader, p.slack))
}

// readsAll is whether a known reader is past the attendee rule: --operator's,
// or a corpus admin's.
func (p teamCorpus) readsAll(reader string) bool {
	return !p.sharedReader(reader) && (p.operator || slices.Contains(p.admins, strings.ToLower(strings.TrimSpace(reader))))
}

func (p teamCorpus) documents(ctx context.Context) ([]corpusapp.Document, error) {
	_, known := corpusapp.ReaderFrom(ctx)
	if !known && len(p.sources) == 0 {
		// Nothing public and nobody known is nothing, never everything.
		return nil, nil
	}
	indexed, err := p.indexed(ctx)
	if err != nil {
		return nil, err
	}
	shared, err := p.sharedSessions(ctx)
	if err != nil {
		return nil, err
	}
	var docs []corpusapp.Document
	if indexed != nil {
		docs = p.indexedDocuments(ctx, indexed, shared)
	} else if docs, err = p.projectedDocuments(ctx, shared); err != nil {
		return nil, err
	}
	return p.unhidden(ctx, docs)
}

// meetingRows is the meeting projection of this process's data store, newest
// first.
func meetingRows(ctx context.Context, stderr io.Writer) ([]meetingdomain.IndexRow, error) {
	data, err := dataStore()
	if err != nil {
		return nil, err
	}
	rows, _, err := meetingRowsIn(ctx, data, stderr, false)
	return rows, err
}

// meetingRowsIn is meetingRows over data; excluded keeps the meetings an
// exclude in force hides, answering each one's reason by meeting hash.
func meetingRowsIn(ctx context.Context, data objectstore.Store, stderr io.Writer, excluded bool) ([]meetingdomain.IndexRow, map[string]string, error) {
	projector := meetingapp.NewProjector(documentReader{docstore.New(data)}, overridestore.New(data))
	if excluded {
		projector = projector.IncludingExcluded()
	}
	projection, err := projector.Project(ctx)
	if err != nil {
		return nil, nil, err
	}
	writeUnreadable(theme.NewWriter(stderr), cliLines(ctx, stderr), unreadableIn(projection), "serve")
	return meetingdomain.Sort(projection.Rows, meetingdomain.OrderNewest), projection.Excluded, nil
}

// meetingDocument is one meeting as a document, marked by its first source.
// A meeting no source titled takes the title the model proposed for a
// transcript filed into it, beside its date, so a Granular call is not named
// by its date alone.
func meetingDocument(row meetingdomain.IndexRow, filed map[string]meetingapp.Filing) searchdomain.Document {
	source := "meeting"
	if len(row.Meeting.Sources) > 0 {
		source = row.Meeting.Sources[0]
	}
	title := row.Label
	if strings.TrimSpace(row.Meeting.Title) == "" {
		for _, part := range row.Meeting.Parts {
			if filing, ok := filed[part.ContentHash]; ok && filing.Title != "" {
				title = strings.TrimSpace(row.Meeting.Date + " " + filing.Title)
				break
			}
		}
	}
	return searchdomain.Document{
		Source:   source,
		Title:    title,
		Locator:  row.MeetingHash,
		Markdown: note.Render(row.Meeting, row.MeetingHash),
	}
}

// meetingMetadata is what /show draws above a meeting's body, read from its
// row: the participants by handle alone, since a name grants nothing. filed,
// by capture content hash, is what each transcript filed through serve's
// page was filed with. Where no source stated an attendee list, it says whom
// its filer named, drawn as theirs and never as attendees; and any part's
// recorded origin is the meeting's Origin, a source label beside its sources,
// which a join to a Teams call keeps.
// Rejected: drawing a filer's naming beside a stated list too, as on a filing
// joined to its Teams call: the call's own attendees are the record there,
// and a second list of bare names beside them says nothing the matrix
// does not.
func meetingMetadata(row meetingdomain.IndexRow, filed map[string]meetingapp.Filing) *corpusapp.Metadata {
	meeting := row.Meeting
	block := meetingcontract.Provenance(meeting)
	meta := &corpusapp.Metadata{Sources: meeting.Sources, Claim: block.Claim, Inputs: block.Inputs, Attribution: meetingapp.Attribution(meeting)}
	for _, evidence := range meeting.Evidence {
		if evidence.Field == meetingdomain.EvidenceSummary {
			meta.SummaryBy = evidence.SourceKind
		}
	}
	if meeting.Date != "" {
		meta.Date, meta.DateSource, meta.DateClaim = meeting.Date, string(meeting.DateSource), meetingapp.DateClaim(meeting.DateSource)
	}
	if zone, err := time.LoadLocation(meetingdomain.DefaultZone); err == nil && !meeting.OccurredAt.IsZero() {
		meta.Time = meeting.OccurredAt.In(zone).Format("15:04")
		meta.Approximate = meeting.DatePrecision == meetingdomain.DatePrecisionApproximate
	}
	meta.NeedsTranscript = meeting.Availability().Transcript == meetingdomain.HeldExpected
	for _, holding := range meeting.Holdings() {
		meta.Holds = append(meta.Holds, string(holding))
	}
	for _, participant := range meeting.Participants {
		if participant.Handle != "" {
			meta.Participants = append(meta.Participants, participant.Handle)
		}
	}
	for _, part := range meeting.Parts {
		filing, ok := filed[part.ContentHash]
		if !ok {
			continue
		}
		if meta.Named == nil && len(meeting.Participants) == 0 && len(filing.Named.People) > 0 {
			meta.Named = &filing.Named
		}
		if meta.Origin == "" {
			meta.Origin = filing.Origin
		}
	}
	return meta
}

// corpusDocument is doc as the surface answers it, before anything the
// surface adds beside the text.
func corpusDocument(doc searchdomain.Document) corpusapp.Document {
	return corpusapp.Document{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Markdown: doc.Markdown}
}

// searchable is docs as internal/search reads them.
func searchable(docs []corpusapp.Document) []searchdomain.Document {
	out := make([]searchdomain.Document, 0, len(docs))
	for _, doc := range docs {
		out = append(out, searchdomain.Document{Source: doc.Source, Title: doc.Title, Locator: doc.Locator, Markdown: doc.Markdown})
	}
	return out
}

// Search answers from the index where it is switched on, else by one linear
// pass, which reads every word of a document and so cannot leave out who
// said what: a search of content or metadata alone is the index's.
func (p teamCorpus) Search(ctx context.Context, query string, in corpusapp.SearchIn) ([]corpusapp.Hit, error) {
	if p.meili != nil {
		return p.meiliSearch(ctx, query, in)
	}
	if in != corpusapp.SearchAll {
		return nil, corpusapp.NotConsulted{Reason: "this service searches content or metadata alone only through its search index, which is not switched on"}
	}
	docs, err := p.documents(ctx)
	if err == nil {
		docs, err = p.withBodies(ctx, docs)
	}
	if err != nil {
		return nil, err
	}
	var hits []corpusapp.Hit
	for _, hit := range searchdomain.Search(searchable(docs), query) {
		marks := make([]corpusapp.Mark, len(hit.Marks))
		for i, span := range hit.Marks {
			marks[i] = corpusapp.Mark(span)
		}
		hits = append(hits, corpusapp.Hit{Source: hit.Source, Title: hit.Title, Locator: hit.Locator, Line: hit.Line, Marks: marks})
	}
	return hits, nil
}

// List is the reader's documents newest first by their own date, undated
// last, answered here and never from the index: serve already holds what the
// reader is granted, and asking Meilisearch to order it cost a page 0.1–0.9 s.
func (p teamCorpus) List(ctx context.Context) ([]corpusapp.Entry, error) {
	docs, err := p.documents(ctx)
	if err != nil {
		return nil, err
	}
	index := p.cachedIndex(ctx)
	entries := make([]corpusapp.Entry, 0, len(docs))
	for _, doc := range docs {
		entries = append(entries, p.entry(index, doc))
	}
	// Ordered by position, stably, rather than moving Entry values, which a
	// stable sort of 20,000 did at most of a page's time.
	order := make([]int, len(entries))
	for i := range order {
		order[i] = i
	}
	slices.SortFunc(order, func(a, b int) int {
		return cmp.Or(strings.Compare(entries[b].Date, entries[a].Date), a-b)
	})
	sorted := make([]corpusapp.Entry, len(entries))
	for i, at := range order {
		sorted[i] = entries[at]
	}
	return sorted, nil
}

func (p teamCorpus) Fetch(ctx context.Context, locator string) (corpusapp.Document, bool, error) {
	docs, err := p.documents(ctx)
	if err != nil {
		return corpusapp.Document{}, false, err
	}
	for _, doc := range docs {
		if doc.Locator == locator {
			doc, err := p.withBody(ctx, doc)
			return doc, err == nil, err
		}
	}
	return corpusapp.Document{}, false, nil
}

package console

// Default is cappy's catalogue: every operation, and the surfaces that offer
// it. An operation one surface alone offers is recorded rather than hidden, and
// its row says why; a binding is not a capability.
//
// Deliberately absent: `run`, `queue`, `cancel` and `clean`, because a
// request is dispatched as it arrives; `projects`, because a request is
// no longer scoped by config.toml's list; and `compose` and `rewrite`, two
// steps of composing a request rather than operations.
func Default() Catalogue {
	catalogue, err := New(operations())
	if err != nil {
		// A malformed catalogue is a programming error here, caught by
		// TestDefaultIsAValidCatalogue; failing loudly beats advertising a verb nothing routes.
		panic(err)
	}
	return catalogue
}

func operations() []Operation {
	// cappy-worker binds no speech or recording row (a
	// deliberate absence): cappy and the API serve them, and the worker's own
	// terminal was a third door nobody typed. A binding back needs a caller
	// neither cappy nor the API can serve.
	worker := func(verb string) Binding { return Binding{Surface: SurfaceWorker, Verb: verb} }
	cappy := func(verb string) Binding { return Binding{Surface: SurfaceCappy, Verb: verb} }
	// typed is an api row taking the words themselves.
	typed := func(name, argument string) Binding {
		return Binding{Surface: SurfaceAPI, Verb: name, Shape: &Shape{Arity: ArityText, Argument: argument}}
	}
	// cappy-corpus holds every row that resolves a tenant credential or reads what
	// one captured, and the rest of that vocabulary with them: the credential
	// decides the binary, and splitting one capability across two saves nothing.
	corpus := func(verb string) Binding { return Binding{Surface: SurfaceCorpus, Verb: verb} }
	// `cappy-corpus serve`'s door: the public sources and, behind IAP, what the
	// verified reader may read; GET only, every row bound to it being read-only.
	rest := func(verb string) Binding { return Binding{Surface: SurfaceREST, Verb: verb} }
	// The worker's API, where a row is routed under its own name; recorded
	// takes a recording as the request's body.
	overAPI := func(name string) Binding { return Binding{Surface: SurfaceAPI, Verb: name} }
	recorded := func(name string) Binding {
		return Binding{Surface: SurfaceAPI, Verb: name, Shape: &Shape{Arity: ArityNone}}
	}

	return []Operation{
		{
			// A terminal hands a file it can see; the API carries the words, hence the Shape.
			Name:       "speech-say",
			Summary:    "Synthesize a plain text file, or stdin, to speech and record the run",
			Capability: "transform/speak",
			Arity:      ArityOptionalOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				// cappy reads the file, or stdin, and writes the api's audio to a file.
				cappy("speech say"),
				typed("speech-say", "text"),
			},
		},
		{
			// llm's capability, because the prompt is the operation; speak is what it reaches.
			Name:       "speech-narrate",
			Summary:    "Rewrite a text file, or stdin, into a spoken explanation and speak it",
			Capability: "llm",
			Arity:      ArityOptionalOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("speech narrate"),
				typed("speech-narrate", "text"),
			},
		},
		{
			// speech-say with a voice per speaker; it files nothing, so custody
			// stays cappy-corpus's.
			Name:       "speech-dialogue",
			Summary:    "Speak a transcript file, or stdin, with a voice per speaker",
			Capability: "transform/speak",
			Arity:      ArityOptionalOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("speech dialogue"),
				typed("speech-dialogue", "text"),
			},
		},
		{
			// speech-dialogue's other shape: stock voices drawn afresh, several
			// turns a request, for a podcast's hosts rather than a meeting's people.
			Name:       "speech-revoice",
			Summary:    "Speak a conversation's transcript file, or stdin, in a fresh cast of voices",
			Capability: "transform/speak",
			Arity:      ArityOptionalOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("speech revoice"),
				typed("speech-revoice", "text"),
			},
		},
		{
			// One setting read per request, so every surface's voice and spend switch together.
			Name:       "speech-model-set",
			Summary:    "Choose the model every surface's speech speaks with",
			Capability: "transform/speak",
			Arity:      ArityOne,
			Argument:   "model",
			Mutating:   true,
			Bindings:   []Binding{cappy("speech model"), overAPI("speech-model-set")},
		},
		{
			Name:       "recording-transcribe",
			Summary:    "Transcribe an audio or video file with OpenRouter and record the run",
			Capability: "transform/transcribe",
			Arity:      ArityOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				// cappy uploads the file, and the api's recording is its body.
				cappy("recording transcribe"),
				recorded("recording-transcribe"),
			},
		},
		{
			// A sibling of transcribe, not a flag: a dictation wants back the text
			// one would have typed, not who said what.
			Name:       "recording-clean",
			Summary:    "Turn a recorded audio file into written text with AssemblyAI and record the run",
			Capability: "transform/dictate",
			Arity:      ArityOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("recording clean"),
				recorded("recording-clean"),
			},
		},
		{
			// The desk's alone: it reads files on this machine and sends nothing,
			// so history is measured where it already is.
			Name:       "recording-score",
			Summary:    "Score transcripts against hand-checked references: word, term and who-said-what error, by language",
			Capability: "transform/transcribe",
			Arity:      ArityNone,
			Bindings:   []Binding{cappy("recording score")},
		},
		{
			// recording-score's starting point: a reference is a rendered note's
			// turns, corrected by a person.
			Name:       "recording-gold",
			Summary:    "Write a rendered meeting note's turns as transcript lines, to hand-correct into a reference",
			Capability: "transform/transcribe",
			Arity:      ArityOne,
			Argument:   "note",
			Bindings:   []Binding{cappy("recording gold")},
		},
		{
			// One row however the words arrive; it writes a task down and never
			// scopes, routes or queues it.
			Name:       "backlog-add",
			Summary:    "Write a task down without running it",
			Capability: "agentrun",
			Arity:      ArityOptionalOne,
			Argument:   "task",
			Mutating:   true,
			Bindings: []Binding{
				worker("backlog add"),
				cappy("backlog add"),
				// Slack's is a mention or a DM: the whole thread is its text, saved
				// shared for the mentioning roster member, and nothing else is.
				{Surface: SurfaceSlack, Verb: "add", Shape: &Shape{Arity: ArityText, Argument: "task"}},
				// The API's body may also say "shared", "idle", "raw" and
				// "review", or carry the scratch pad's lines as "tasks"; Slack has none of them.
				{Surface: SurfaceAPI, Verb: "backlog-add", Shape: &Shape{Arity: ArityText, Argument: "task", List: "tasks", Flags: []string{"shared", "idle", "raw", "review"}}},
			},
		},
		{
			// The only writer of done, never inferred from a merge or a run;
			// cappy-worker's alone, because the work loop's integrator types it.
			Name:       "backlog-finish",
			Summary:    "Mark a saved task done by the pull request that finished it",
			Capability: "agentrun",
			Arity:      ArityTwo,
			Argument:   "task pull-request-url",
			Mutating:   true,
			Bindings:   []Binding{worker("backlog finish")},
		},
		{
			// Three rows, not flags: adding, listing and removing differ in arity
			// and in whether they act. The rule is agentrun/domain's ParseWhen.
			Name:       "backlog-schedule",
			Summary:    "Give a saved task a cron expression or an interval to be launched on",
			Capability: "agentrun",
			Arity:      ArityTwo,
			Argument:   "task when",
			Mutating:   true,
			Bindings:   []Binding{worker("backlog schedule"), overAPI("backlog-schedule")},
		},
		{
			Name:       "backlog-schedules",
			Summary:    "List every saved task's schedule",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings:   []Binding{worker("backlog schedules")},
		},
		{
			Name:       "backlog-unschedule",
			Summary:    "Remove a saved task's schedule",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "task",
			Mutating:   true,
			Bindings:   []Binding{worker("backlog unschedule"), overAPI("backlog-unschedule")},
		},
		{
			// Starts work without asking again, since the recording was the
			// decision; scoping is a guard, not an approval (agentrun/app's Dispatch).
			Name:       "recording-start",
			Summary:    "Turn a recording into work an agent starts on straight away",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("recording start"),
				recorded("recording-start"),
			},
		},
		{
			// The llm context infers task or launch; an inference nobody can stand
			// behind writes the task down, the cheaper of the two mistakes.
			Name:       "recording-decide",
			Summary:    "Turn a recording into whichever of a task or a launch the words imply",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "path",
			Mutating:   true,
			Bindings: []Binding{
				cappy("recording decide"),
				recorded("recording-decide"),
			},
		},
		{
			// The verb is the verdict, so no judge is asked; unset or denied, it
			// refuses naming [dispatch] knowledge_repository rather than fall back.
			Name:       "workspace-research",
			Summary:    "Start an agent on a research question in the knowledge repository",
			Capability: "agentrun",
			Arity:      ArityText,
			Argument:   "question",
			Mutating:   true,
			Bindings:   []Binding{overAPI("workspace-research")},
		},
		{
			// A model's reading of a draft against the funder's own criteria;
			// an inferred claim, recorded where the caller names.
			Name:       "grant-grade",
			Summary:    "Score a grant draft against a funder's published criteria, quoting the sentences that cost points",
			Capability: "grant",
			Arity:      ArityOne,
			Argument:   "draft",
			Bindings:   []Binding{corpus("grant grade")},
		},
		{
			// A funder's formal rules over a draft on this machine; it reads no
			// custody, and lives with the grader, which needs the model key.
			Name:       "grant-comply",
			Summary:    "Check a grant draft against a call's formal rules, pass or fail per rule",
			Capability: "grant",
			Arity:      ArityOne,
			Argument:   "draft",
			Bindings:   []Binding{corpus("grant comply")},
		},
		{
			Name:       "grant-backtest",
			Summary:    "Measure a grader's predicted scores against outcomes: rank correlation and top-k accuracy",
			Capability: "grant",
			Arity:      ArityNone,
			Bindings:   []Binding{corpus("grant backtest")},
		},
		{
			// Public funders' listings, read with no credential, against a profile on
			// this machine; it sits with the rest of the grant area.
			Name:       "grant-watch",
			Summary:    "Rank funders' open calls by the capabilities each needs and the evidence a profile holds for them",
			Capability: "grant",
			Arity:      ArityNone,
			Bindings:   []Binding{corpus("grant watch")},
		},
		{
			// The one write to the tenant, only as a registered organiser; opt-in, a no-op until configured.
			Name:       "capture-record",
			Summary:    "Turn Teams auto-recording on for registered users' all-registered meetings, and off for the rest",
			Capability: "automation",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture record")},
		},
		{
			// Named for its source, as every capture verb is: an operator knows which credential they set.
			Name:       "capture-pull-teams",
			Summary:    "Capture Microsoft Teams meetings and their recordings into cappy's custody",
			Capability: "meeting",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull teams")},
		},
		{
			// A human's judgement, never bound where a model answers: meeting/app's override_test.go.
			Name:       "corpus-override",
			Summary:    "Record an operator correction to how captures group into meetings, and rebuild the meetings it touches",
			Capability: "meeting",
			Arity:      ArityOne,
			Argument:   "kind",
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus override")},
		},
		{
			Name:       "corpus-transcript",
			Summary:    "File a transcript made of a held recording, and rebuild its meeting",
			Capability: "meeting",
			Arity:      ArityTwo,
			Argument:   "recording file",
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus transcript")},
		},
		{
			// The read-back, its own row because it writes nothing.
			Name:       "corpus-overrides",
			Summary:    "List the overrides in force and what each revoked or withdrew",
			Capability: "meeting",
			Arity:      ArityNone,
			Bindings:   []Binding{corpus("corpus overrides")},
		},
		{
			// The target comes from stdin, never an argument a history keeps: a note's path names its meeting.
			Name:       "corpus-purge",
			Summary:    "Remove a meeting and all it derived, and block its sources from capture",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus purge")},
		},
		{
			// A row, not a flag on a sweep: rebuilding from documents needs no
			// credential, which is what makes the index safe to delete.
			Name:       "corpus-rebuild",
			Summary:    "Rewrite each extraction still in an old shape as a note, assemble held captures no meeting holds, and rebuild serve's corpus index, where custody is held",
			Capability: "meeting",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus rebuild")},
		},
		{
			// Postgres's meeting projection, derived and disposable: compared
			// against Projector over the bucket, and replayed from it with --replay.
			Name:       "corpus-projection",
			Summary:    "Compare the meeting projection with the stored meeting documents, and rebuild it from them with --replay",
			Capability: "meeting",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus projection")},
		},
		{
			// The one removal of a capture, as artifactstore's package doc argues; a dry run unless --delete.
			Name:       "corpus-duplicates",
			Summary:    "Report every OneDrive or Teams capture whose bytes a Teams capture already holds, and delete it with --delete",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("corpus duplicates")},
		},
		{
			// Starts the hosted job from a workstation, on the operator's gcloud login and no tenant credential.
			Name:       "capture-sweep",
			Summary:    "Start the hosted capture job once and follow it to its end",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture sweep")},
		},
		{
			// cappy's alone: publication runs on the desk, never where the sweep
			// does, and renders as the dev, whom no worker's identity may stand in
			// for (meeting/app's Republisher), into the vault root and never team/.
			Name:       "capture-render",
			Summary:    "Write a note for every meeting already in cappy's custody, and on cappy every Zotero, literature and feed document your account may read",
			Capability: "meeting",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("capture render")},
		},
		{
			// The corpus rows' listener, for reach; not Mutating, though its IAP
			// upload route creates what a reader sends.
			Name:       "corpus-serve",
			Summary:    "Serve the corpus's search, fetch, listing and custody over REST and its page, per verified reader behind IAP",
			Capability: "search",
			Arity:      ArityNone,
			Bindings:   []Binding{corpus("serve")},
		},
		{
			// The terminal is the workstation holding every scope, so it takes --query beside --scope;
			// its sessions scope is the terminal's alone, the agent sessions never leaving it.
			Name:       "document-search",
			Summary:    "Search the public sources, and behind IAP every meeting and conversation the reader was on",
			Capability: "search",
			Arity:      ArityText,
			Argument:   "query",
			Bindings: []Binding{
				{Surface: SurfaceCorpus, Verb: "corpus search", Shape: &Shape{Arity: ArityNone}},
				rest("search"),
				cappy("search"),
			},
		},
		{
			// Its own row: its hits are inferred claims with a model's provenance,
			// and it can go unconsulted where search cannot (internal/search's SemanticIndex).
			Name:       "document-search-semantic",
			Summary:    "Search the same documents by meaning, each hit a passage and the embedding model that placed it",
			Capability: "search",
			Arity:      ArityText,
			Argument:   "query",
			Bindings:   []Binding{rest("semantic")},
		},
		{
			// An unreadable locator is not found, never refused, so no answer reveals an uninvited meeting.
			Name:       "document-read",
			Summary:    "Fetch one readable document's markdown by the locator a search hit names",
			Capability: "search",
			Arity:      ArityOne,
			Argument:   "locator",
			Bindings:   []Binding{rest("fetch"), cappy("fetch")},
		},
		{
			// Lists exactly what search could find, so it tells nobody more than search already could.
			Name:       "document-list",
			Summary:    "List every document the reader may fetch, newest meeting first, without its markdown",
			Capability: "search",
			Arity:      ArityNone,
			Bindings:   []Binding{rest("documents"), cappy("list")},
		},
		{
			// REST only: an agent wants documents and a copier wants keys.
			Name:       "capture-list",
			Summary:    "List every capture and meeting document the reader may copy, by key and content hash",
			Capability: "search",
			Arity:      ArityNone,
			Bindings:   []Binding{rest("custody")},
		},
		{
			// A key the reader may not read is not found, for document-read's reason.
			Name:       "capture-read",
			Summary:    "Fetch the bytes of one capture, sidecar or meeting document capture-list named",
			Capability: "search",
			Arity:      ArityOne,
			Argument:   "key",
			Bindings:   []Binding{rest("object")},
		},
		{
			// REST only, a desk's: the reader's vault rendered hosted, as changes since their cursor (internal/surface/corpus/app/vault.go).
			Name:       "vault-changes",
			Summary:    "List every vault file the reader's notes gained, changed or lost since their cursor, with the files' bytes",
			Capability: "search",
			Arity:      ArityOptionalOne,
			Argument:   "cursor",
			Bindings:   []Binding{rest("vault")},
		},
		{
			// REST only: a reading for a menu, on the listener holding the sweep's custody and its reader.
			Name:       "corpus-status",
			Summary:    "Say when the hosted sweep last finished, each source's state in it, and how many meetings the reader may read",
			Capability: "intake",
			Arity:      ArityNone,
			Bindings:   []Binding{rest("status")},
		},
		{
			Name:       "capture-pull-hubspot",
			Summary:    "Capture the HubSpot conversations inbox into cappy's custody",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull hubspot")},
		},
		{
			// Its own credential and watermark, so one sweep of both would fail
			// wholly when either did; named for the vendor, so the credential it spends is predictable.
			Name:       "capture-pull-slack",
			Summary:    "Capture the configured Slack channels into cappy's custody",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull slack")},
		},
		{
			// A fifth credential, CAPPY_ZOTERO_API_KEY, and so a row of its own. Read only.
			Name:       "capture-pull-zotero",
			Summary:    "Mirror the team's Zotero group library into cappy's custody",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull zotero")},
		},
		{
			// CAPPY_JAMIE_API_KEY, and so a row of its own. Read only: /me, or a workspace key's /workspace.
			Name:       "capture-pull-jamie",
			Summary:    "Capture the meetings you recorded with Jamie into cappy's custody",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull jamie")},
		},
		{
			// No credential: the feeds are public documents config.toml
			// lists, so a bare `pull` reads them wherever it runs.
			Name:       "capture-pull-feeds",
			Summary:    "Capture each new entry of the RSS and Atom feeds config.toml lists",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull feeds")},
		},
		{
			// Its own row for config.toml's [[literature]] queries of public
			// services; CAPPY_NCBI_API_KEY is optional. Read only.
			Name:       "capture-pull-literature",
			Summary:    "Hold the papers config.toml's saved queries find in PubMed and bioRxiv",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull literature")},
		},
		{
			// Sweeps every tenant source on the hosted job and is exit 2 on a
			// workstation. Starting the hosted job stays in mise: putting a Cloud
			// Run execution behind a verb is an operator decision nobody has taken.
			Name:       "capture-pull",
			Summary:    "Sweep every tenant source on the hosted job",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{corpus("capture pull")},
		},
		{
			Name:       "account-runs",
			Summary:    "List recorded runs, newest first",
			Capability: "runlog",
			Arity:      ArityNone,
			Bindings:   []Binding{worker("account runs"), overAPI("account-runs")},
		},
		{
			// A work-loop pass through agentrun/app, so it writes one run; what it
			// may touch is internal/workloop/domain's. cappy-worker's alone, because a
			// pass runs on a schedule on the workstation the checkout lives on.
			Name:       "loop-step",
			Summary:    "Run one of the work loop's scheduled agent passes",
			Capability: "workloop",
			Arity:      ArityOne,
			Argument:   "agent",
			Mutating:   true,
			Bindings:   []Binding{worker("loop step")},
		},
		{
			// A row, because its width is a rule (internal/workloop/domain.CapOf);
			// a dry run is a flag. cappy-worker's alone: a chat binding would let a
			// phone start agents against an unwatched checkout, an access decision.
			Name:       "loop-start-batch",
			Summary:    "Run one wave of the work loop's implementing agents",
			Capability: "workloop",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{worker("loop start batch")},
		},
		{
			// The format is the operator's, so a second surface gets it rather than
			// a second opinion; stdin is no part of the invocation, and spending is
			// not Mutating. The terminal's alone: its one caller pipes NOTIFY in.
			Name:       "loop-brief",
			Summary:    "Rewrite an agent's status message into the operator's brief",
			Capability: "llm",
			Arity:      ArityNone,
			Bindings:   []Binding{worker("loop brief")},
		},
		{
			Name:       "workspace-show",
			Summary:    "Show what the workspace is asking for you, or report it as plain text",
			Capability: "workspace",
			Arity:      ArityNone,
			// The API answers the report; `launch` is cappy's,
			// because the worker has no terminal.
			Bindings: []Binding{cappy("launch"), overAPI("workspace-show")},
		},
		{
			// The daemon: Slack, the schedules and the worker's API in one
			// process (cmd/cappy-worker's serve); no surface is required, so its
			// capability names the one every desk reaches it through.
			Name:       "serve",
			Summary:    "Run the worker: the Slack app, the schedules and the worker's API",
			Capability: "surface/api",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{worker("watch")},
		},
		{
			// The handover is always the daemon's own (internal/platform/selfupdate).
			Name:       "upgrade",
			Summary:    "Install the staged cappy-worker binary and hand the running daemon over to it",
			Capability: "selfupdate",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{worker("upgrade")},
		},

		// The agent-run operations carry no terminal binding: the run log
		// recorded no terminal launch of them. account-show keeps one, because
		// reading what a launch costs is not launching.
		{
			Name:       "backlog-list",
			Summary:    "List the tasks you have written down and not run",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings:   []Binding{cappy("backlog list"), overAPI("backlog-list")},
		},
		{
			// The API takes the session's id.
			Name:       "session-show",
			Summary:    "Show an agent session's transcript",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings: []Binding{
				{Surface: SurfaceAPI, Verb: "session-show", Shape: &Shape{Arity: ArityOne, Argument: "session"}},
			},
		},
		{
			// It spends each stored token only on its own usage endpoint, and none reaches the output.
			Name:       "account-show",
			Summary:    "Show what a launch would be paid for: the rotation's accounts and this machine's burn",
			Capability: "agentrun",
			Arity:      ArityNone,
			// No API binding: reading the rotation spends each account's
			// token, so binding it is a new decision.
			Bindings: []Binding{worker("account show")},
		},
		{
			// cappy's alone, because it opens a window on this desktop; not
			// mutating, as it writes and records nothing.
			Name:       "session-focus",
			Summary:    "Bring an agent session forward, or reopen it, as config.toml's [focus] says for its harness",
			Capability: "launchpad",
			Arity:      ArityOne,
			Argument:   "session-id",
			Bindings:   []Binding{cappy("session focus")},
		},
		{
			// The desk's: the files are on this machine, and serve redacts and
			// holds what arrives, granted to the uploader alone. `cappy watch`
			// runs it hourly.
			Name:       "session-push",
			Summary:    "Send this machine's ended Claude Code and Codex sessions to the corpus, read by you alone",
			Capability: "intake",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("session push")},
		},
		{
			// The terminal's alone: it hands the harness this terminal's stdin.
			Name:       "session-start",
			Summary:    "Run claude or codex in this terminal as one of the rotation's accounts, by default the one with most headroom",
			Capability: "agentrun",
			Arity:      ArityOptionalOne,
			Argument:   "slot",
			Mutating:   true,
			Bindings:   []Binding{worker("session start")},
		},
		{
			// agentrun/app's AsOwner's other side, started in the worker's
			// agent container with `docker exec`; nobody types it.
			Name:       "agent-launch",
			Summary:    "Run an agent in its owner's own clone, as the worker's docker exec starts it",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "branch",
			Mutating:   true,
			Bindings:   []Binding{worker("agent launch")},
		},
		{
			// cmd/cappy-worker's gh shim runs it on every gh call; nobody types it.
			Name:       "github-token",
			Summary:    "Print an installation token of the worker's GitHub App, minted or reused",
			Capability: "agentrun",
			Bindings:   []Binding{worker("github token")},
		},

		// A desk's acts over the worker's API: a key is not a binding, a route
		// is, and the worker asks every rule a key's handler asked, on every call.
		{
			Name:       "question-list",
			Summary:    "List every question an agent asked and nobody answered, newest first",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("question-list")},
		},
		{
			Name:       "question-answer",
			Summary:    "Answer an open question, resuming the session that asked it, or starting the answer as a task where its directory is gone",
			Capability: "agentrun",
			Arity:      ArityTwo,
			Argument:   "question answer",
			Mutating:   true,
			Bindings:   []Binding{overAPI("question-answer")},
		},
		{
			Name:       "question-dismiss",
			Summary:    "Dismiss an open question, resuming nothing",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "question",
			Mutating:   true,
			Bindings:   []Binding{overAPI("question-dismiss")},
		},
		{
			Name:       "backlog-delete",
			Summary:    "Forget a saved task nothing ran, scheduled or finished",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "task",
			Mutating:   true,
			Bindings:   []Binding{cappy("backlog delete"), overAPI("backlog-delete")},
		},
		{
			// Only the API names a caller by a verified address, so it is bound nowhere else.
			Name:       "backlog-mine",
			Summary:    "List the tasks you saved, each with its run status and pull request",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("backlog-mine")},
		},
		{
			// The caller's own token, API-only for backlog-mine's reason; none of the three answers it.
			Name:       "account-token-show",
			Summary:    "Say whether you have a Claude token stored on the worker, and since when",
			Capability: "agentrun",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("account-token-show")},
		},
		{
			Name:       "account-token-set",
			Summary:    "Store the output of `claude setup-token` as your Claude token on the worker",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "token",
			Mutating:   true,
			Bindings:   []Binding{overAPI("account-token-set")},
		},
		{
			Name:       "account-token-delete",
			Summary:    "Delete your Claude token from the worker",
			Capability: "agentrun",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{overAPI("account-token-delete")},
		},
		{
			// The desk measures the logins it holds and the worker keeps the
			// readings: cappy's verb measures and posts, the API's takes one
			// schemas/quota-reading.schema.json document. `cappy watch` runs it
			// every five minutes.
			Name:       "quota-push",
			Summary:    "Measure this machine's Claude profiles and hand the worker each account's quota, and nothing else",
			Capability: "agentrun",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings: []Binding{
				cappy("account push"),
				{Surface: SurfaceAPI, Verb: "quota-push", Shape: &Shape{Arity: ArityOne, Argument: "reading"}},
			},
		},
		{
			Name:       "backlog-start",
			Summary:    "Launch a saved task",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "task",
			Mutating:   true,
			Bindings:   []Binding{overAPI("backlog-start")},
		},
		{
			Name:       "session-continue",
			Summary:    "Resume an agent session with a next turn, under the subscription it ran on",
			Capability: "agentrun",
			Arity:      ArityTwo,
			Argument:   "session message",
			Mutating:   true,
			Bindings:   []Binding{overAPI("session-continue")},
		},
		{
			// A read, so a desk opens a pane over ssh and constructs no path of the worker's.
			Name:       "session-locate",
			Summary:    "Say where an agent session is reopened by hand: the worker's host, its directory and the resume command",
			Capability: "agentrun",
			Arity:      ArityOne,
			Argument:   "session",
			Bindings:   []Binding{overAPI("session-locate")},
		},
		{
			Name:       "workspace-remove-worktree",
			Summary:    "Remove a branch's worktree where domain.RemovableWorktree allows it",
			Capability: "workspace",
			Arity:      ArityTwo,
			Argument:   "repository branch",
			Mutating:   true,
			Bindings:   []Binding{overAPI("workspace-remove-worktree")},
		},
		{
			Name:       "workspace-delete-branch",
			Summary:    "Delete a branch with no worktree where domain.DeletableBranch allows it",
			Capability: "workspace",
			Arity:      ArityTwo,
			Argument:   "repository branch",
			Mutating:   true,
			Bindings:   []Binding{overAPI("workspace-delete-branch")},
		},
		{
			Name:       "workspace-review",
			Summary:    "Start an agent reviewing one of a repository's pull requests",
			Capability: "agentrun",
			Arity:      ArityTwo,
			Argument:   "repository pull-request",
			Mutating:   true,
			Bindings:   []Binding{overAPI("workspace-review")},
		},
		{
			// The worker starts the session; resuming it is the client's, by the id the answer names.
			Name:       "workspace-summarize",
			Summary:    "Start an agent reading the workspace's work into an overview",
			Capability: "agentrun",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{overAPI("workspace-summarize")},
		},
		{
			// The change is named, so a stale screen cannot press the wrong one.
			Name:       "loop-set-pace",
			Summary:    "Start a boost, stop a live one, or set or lift a written hold on the work loop",
			Capability: "workloop",
			Arity:      ArityOne,
			Argument:   "change",
			Mutating:   true,
			Bindings:   []Binding{overAPI("loop-set-pace")},
		},
		{
			// One row, not one per tab: a refresh is one moment, and twelve requests are twelve.
			Name:       "board",
			Summary:    "Read everything a desk client's board draws, in one answer",
			Capability: "workspace",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("board")},
		},
		{
			// The board's sessions alone, for a desk's per-second poll, without the workspace walk.
			Name:       "session-list",
			Summary:    "List the agent sessions in the worker's workspace",
			Capability: "workspace",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("session-list")},
		},
		{
			// The desk without the board on screen; `cappy launch` runs the same desk while it is open.
			Name:       "desk",
			Summary:    "Run the desk: the hotkeys, desktop notifications and your new meetings",
			Capability: "launchpad",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("watch")},
		},
		{
			// The desk's alone: it moves only where this desk sends, stopping no worker and moving no work.
			Name:       "worker",
			Summary:    "List the workers cappy can send to, or send to another",
			Capability: "console",
			Arity:      ArityOptionalOne,
			Argument:   "name",
			Mutating:   true,
			Bindings:   []Binding{cappy("worker")},
		},
		{
			// Not `upgrade`: a signed release, whose signature, not the worker, vouches for it.
			Name:       "upgrade-desk",
			Summary:    "Download the signed cappy release for this machine, install it and hand `cappy watch` over to it",
			Capability: "selfupdate",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("upgrade")},
		},
		{
			// Composes what the desk already does; the desk's alone, every step the dev's own identity.
			Name:       "setup",
			Summary:    "Make this machine a desk: claude-code with the team plugins and team-vault, each on unless `--without` names it, your meetings and the desk",
			Capability: "teamvault",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("setup")},
		},
		{
			// Registers a platform login service without a checkout.
			Name:       "install-desk",
			Summary:    "Run `cappy watch` at login on macOS or Windows WSL, or stop and remove it with --remove",
			Capability: "launchpad",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("install")},
		},
		{
			// The team repository's pre-commit hook; the desk's alone, because it
			// reads a checkout on this machine. Gating serve's git receive is undecided.
			Name:       "vault-check",
			Summary:    "Refuse a link in a staged or given team note that resolves nowhere in the team tree",
			Capability: "teamvault",
			Arity:      ArityOptionalOne,
			Argument:   "note",
			Bindings:   []Binding{cappy("vault check")},
		},
		{
			// Read-only, for an agent's VM: the shared reader fetches and never pushes.
			Name:       "vault-clone",
			Summary:    "Clone the team vault one commit deep into a directory, read-only",
			Capability: "teamvault",
			Arity:      ArityOne,
			Argument:   "dir",
			Bindings:   []Binding{cappy("vault clone")},
		},
		{
			Name:       "vault-pull",
			Summary:    "Reset a vault clone to the remote's head, one commit deep, cloning it where there is none",
			Capability: "teamvault",
			Arity:      ArityOne,
			Argument:   "dir",
			Bindings:   []Binding{cappy("vault pull")},
		},
		{
			// The dev's own IAP token, for the team vault's remote alone; the desk mints and stores none.
			Name:       "git-credential",
			Summary:    "Answer git's credential helper protocol with your IAP token, for the team vault's remote alone",
			Capability: "teamvault",
			Arity:      ArityOne,
			Argument:   "action",
			Bindings:   []Binding{cappy("git-credential")},
		},
		{
			// The token is the desk user's, never cappy's.
			Name:       "login",
			Summary:    "Sign in to Entra in your browser on macOS or Windows WSL",
			Capability: "console",
			Arity:      ArityNone,
			Mutating:   true,
			Bindings:   []Binding{cappy("login")},
		},
		{
			// Read with the worker's token for a desk holding none; the desk checks the signature.
			Name:       "release",
			Summary:    "Read a file of the latest release, for `cappy upgrade` to verify and install",
			Capability: "selfupdate",
			Arity:      ArityOne,
			Argument:   "file",
			Bindings:   []Binding{overAPI("release")},
		},
		{
			// A stream rather than a reply: see internal/surface/api.
			Name:       "events",
			Summary:    "Stream notices, NOTIFY, new questions, the watch log and the header's indicators",
			Capability: "console",
			Arity:      ArityNone,
			Bindings:   []Binding{overAPI("events")},
		},
	}
}

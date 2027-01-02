// Package config loads cappy's config.toml (config.example.toml's shape) —
// the daemon's projects and endpoints. The file arrived with the retired daemon
// that read it and is named for cappy now, because there is one
// binary: the vocabulary in a doc comment is the last place a merged tool
// stays two tools.
// It is shared infrastructure per internal/platform's own dependency rule:
// pure parsing, no bounded-context types, imported by composition roots and
// adapters that need typed project/endpoint configuration.
package config

import (
	"fmt"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is config.toml's full shape.
type Config struct {
	Service     Service     `toml:"service"`
	Selector    Selector    `toml:"selector"`
	Projects    []Project   `toml:"projects"`
	Fetch       Fetch       `toml:"fetch"`
	Search      Search      `toml:"search"`
	Serve       Serve       `toml:"serve"`
	TeamsSignIn TeamsSignIn `toml:"teams_signin"`
	Summaries   Summaries   `toml:"summaries"`
	Focus       Focus       `toml:"focus"`
	Loop        Loop        `toml:"loop"`
	Rotation    Rotation    `toml:"rotation"`
	Scopes      []Scope     `toml:"scopes"`
	Job         Job         `toml:"job"`
	Dispatch    Dispatch    `toml:"dispatch"`
	Workers     []Worker    `toml:"workers"`
	Worker      WorkerVM    `toml:"worker"`
	Roster      []Member    `toml:"roster"`
	Employees   Employees   `toml:"employees"`
	Feeds       []Feed      `toml:"feeds"`
	// Literature is every saved query `cappy-corpus capture pull literature` asks.
	Literature []Literature `toml:"literature"`
	// Lexicon is every [[lexicon]] term a meeting note's transcript is read against.
	Lexicon    []Term     `toml:"lexicon"`
	Transcribe Transcribe `toml:"transcribe"`
}

// Transcribe is the [transcribe] table: which OpenRouter speech models hear a
// recording. Unset, or one engine, is the single default model; two or more
// are a consensus, the first of them trusted for who spoke, SettleModel (a
// text model) choosing among their words where no majority agrees.
type Transcribe struct {
	Engines     []string `toml:"engines"`
	SettleModel string   `toml:"settle_model"`
}

// Term is one [[lexicon]] entry, kept by hand: a name the team spells one way
// (kind person, organisation, project, crop, pathogen or term), and other
// spellings it accepts as written. A garbled rendering of it in a transcript
// is written as spelled in the meeting's note; the stored capture keeps what
// was heard (meeting/domain's ResolveNames). ID defaults to the name.
type Term struct {
	ID      string   `toml:"id"`
	Name    string   `toml:"name"`
	Kind    string   `toml:"kind"`
	Aliases []string `toml:"aliases"`
}

// Worker is one [[workers]] entry: a worker cappy can send to, by name and
// url. IAP marks a worker behind IAP, the one kind sent the dev's token;
// a loopback worker takes none. Which one is active is cappy's choice and
// not this file's, so switching never rewrites the operator's config.
type Worker struct {
	Name string `toml:"name"`
	URL  string `toml:"url"`
	IAP  bool   `toml:"iap"`
}

// WorkerVM is the [worker] table, read on the worker VM itself. Repositories
// is every owner/name `mise run deploy` clones or fast-forwards under the
// VM's workspace root, and nothing else is: never the whole org. Its reader is
// scripts/deploy.sh, on the VM and without a TOML parser, so the list is one
// line; the loop's schedule is installed from morris-frank/cappy, so that entry
// is required where the loop runs.
type WorkerVM struct {
	Repositories []string `toml:"repositories"`
}

// Member is one [[roster]] entry: who may make what happen on the worker, by
// the address IAP verifies. A retired telegram key a row still names is
// ignored, as every unknown key is. Entra is the source of truth for who holds which entitlement; this
// is its mirror, written by hand until the worker reads the claim. The
// worker's API says what an entitlement grants; this is only the file's
// spelling. A file with no roster leaves the operator as the environment
// names them, and one with a roster is the whole of it.
//
// SlackID and SlackHandle are the Slack user id and handle the member is
// known by there, either optional: cappy-corpus's serve and its hosted sweep
// read a meeting or capture participant either names as this row's Email for
// the attendee rule, when the record is read (meeting/domain's MayRead says
// why), and grant nothing else.
type Member struct {
	Name         string   `toml:"name"`
	Email        string   `toml:"email"`
	SlackID      string   `toml:"slack_id"`
	SlackHandle  string   `toml:"slack_handle"`
	Entitlements []string `toml:"entitlements"`
}

// Employees is [employees]: Domain is the domain whose IAP-verified addresses
// hold the worker API's employee defaults with no [[roster]] row, and unset
// recognises nobody. The worker's API says what the defaults are.
type Employees struct {
	Domain string `toml:"domain"`
}

// Feed is one [[feeds]] entry `cappy-corpus capture pull feeds` reads. Name is its
// key in custody and its watermark's, so renaming one starts it over.
// Fulltext copies each new entry's linked article into custody as well: the
// operator's decision, per feed, that copying that publisher's text is
// acceptable, which is why it defaults to false and nothing else turns it on.
type Feed struct {
	Name     string `toml:"name"`
	URL      string `toml:"url"`
	Fulltext bool   `toml:"fulltext"`
}

// Literature is one [[literature]] saved query: Source is "pubmed", asked
// Query in PubMed's syntax, or "biorxiv", read by Category and narrowed by
// Keywords. FullText asks for the open-access papers' full text, and is off
// unless said. Name keys the query's watermark, so renaming one starts it
// over. The literature adapter says what is valid; this is only the file's
// spelling.
type Literature struct {
	Name     string   `toml:"name"`
	Source   string   `toml:"source"`
	Query    string   `toml:"query"`
	Category string   `toml:"category"`
	Keywords []string `toml:"keywords"`
	FullText bool     `toml:"fulltext"`
}

// Dispatch is the [dispatch] table. KnowledgeRepository is the notes and
// context repository, owner/name as the workspace walk names it, a dispatched
// research question goes to. A setting and not a credential, so no variable
// spells it. No default: unset, research routing is off and every dispatch is
// resolved as work, as a repository LOOP-DENY denies is.
type Dispatch struct {
	KnowledgeRepository string `toml:"knowledge_repository"`
}

// Job is the [job] table: Project is the Google Cloud project the hosted job
// runs in, which `cappy-corpus capture sweep` starts. No default: an unset one is said.
type Job struct {
	Project string `toml:"project"`
}

// Scope is one [[scopes]] entry: an owner — a GitHub owner, or the directory a
// checkout sits in under the workspace root — whose repositories' headings are
// drawn in Ink. theme's Scope says what an ink may be; this is only the file's
// spelling.
type Scope struct {
	Owner string `toml:"owner"`
	Ink   string `toml:"ink"`
}

// Rotation is the [rotation] table: the operator's pins over the measured
// rotation, each naming entries by name or account — First and Last move one
// to either end, Exclude leaves one out — and Owners, [rotation.owners], the
// address whose seat an entry so named is. agentrun's domain.Pins and
// domain.Holders say what they mean; this is only the file's spelling.
type Rotation struct {
	First   []string          `toml:"first"`
	Last    []string          `toml:"last"`
	Exclude []string          `toml:"exclude"`
	Owners  map[string]string `toml:"owners"`
}

// Loop is the [loop] table. QuotaFloor is the share of the best 5-hour window
// below which a wave starts no new agent; zero is workloop's default. There is
// no `rolling` any more: the supervisor is the one way the loop runs, and a
// file that still says it is read as any unknown key is, by being ignored.
type Loop struct {
	QuotaFloor float64 `toml:"quota_floor"`
}

// Focus is the [focus] table: how the desk reaches each harness's session. A
// value is a strategy internal/launchpad/adapter/focus runs ("iterm2", "terminal", "codex-desktop", "claude-desktop") or else a command template with
// CAPPY_LAUNCHPAD_FOCUS's placeholders; empty is that package's default, and
// the variable, where set, wins over both. Open is where a session it resumes,
// or a directory it opens, goes: "pane" or "window" (the default), the one
// choice every opener reads.
type Focus struct {
	Claude string `toml:"claude"`
	Codex  string `toml:"codex"`
	Open   string `toml:"open"`
}

// Search is the [search] table. Public is every capture source kind
// `cappy-corpus corpus search --scope public` may read, and nothing else is public:
// an empty list is nothing public rather than everything, because a source
// becomes shareable by somebody writing its name here and never by default.
type Search struct {
	Public []string `toml:"public"`
}

// Serve is the [serve] table. VaultReader is the one Google service account
// `cappy-corpus serve` admits beside the workforce pool, verified by IAP's
// assertion and only to fetch the team vault at /vault.git: the worker VM's,
// which keeps a team vault checkout and is nobody's employee identity. Unset
// admits none. SliceReader is the one service account that may name an owner
// at serve's /slice and be answered that owner's meetings, as
// though the owner were the verified reader: the worker VM's, which may be
// the same account. Unset, nobody names an owner. LinearTeam is the Linear
// team key a meeting's proposed issues are linked to Linear's new-issue form
// under: a key in a URL, never a credential, as serve holds no Linear one.
// Unset, the proposals are drawn unlinked. SharedReaders are the service
// accounts of shared workers, nobody's employee identity, each answered the
// sources every teammate may share and the team vault's fetch, and nothing a
// caller's identity scopes (cappy-corpus's serve_shared_reader.go). Unset
// admits none.
type Serve struct {
	VaultReader   string   `toml:"vault_reader"`
	SliceReader   string   `toml:"slice_reader"`
	LinearTeam    string   `toml:"linear_team"`
	SharedReaders []string `toml:"shared_readers"`
}

// TeamsSignIn is the [teams_signin] table: `cappy-corpus serve`'s opt-in
// delegated sign-in for Teams capture, behind IAP alone, as the single-tenant
// confidential client TenantID and ClientID name. ClientSecret is the Secret
// Manager id in SecretsProject holding the client's credential, never the
// credential; Bucket and KMSKey are where each opted-in user's refresh token
// is kept, sealed. Any of them absent, the sign-in is disabled and says so.
// RevokeSessions makes an opt-out also revoke the user's sign-in sessions
// everywhere; off unless set.
type TeamsSignIn struct {
	TenantID       string `toml:"tenant_id"`
	ClientID       string `toml:"client_id"`
	RedirectURL    string `toml:"redirect_url"`
	SecretsProject string `toml:"secrets_project"`
	ClientSecret   string `toml:"client_secret"`
	Bucket         string `toml:"bucket"`
	KMSKey         string `toml:"kms_key"`
	RevokeSessions bool   `toml:"revoke_sessions"`
}

// Summaries is the [summaries] table. Readers is every address the hosted
// pass builds a summary for, each over what MayRead grants that address; an
// empty list builds none, because who is on the team is somebody's statement
// and never every handle a roster carries.
type Summaries struct {
	Readers []string `toml:"readers"`
}

// Fetch is the [fetch] table: what narrows both capture copies. Sources,
// kinds and since each narrow, and an empty one leaves its axis whole. The
// retired opt_in is read as any unknown key is, by being ignored. Since is a YYYY-MM-DD date held as the string the file spells, so a
// malformed one is the command's refusal to say and not a decode error here.
//
// Bucket is where the hosted custody is read from, and Prefix the key prefix
// inside it; a nil Prefix is unset and an empty one a bucket dedicated to
// cappy, as CAPPY_GCS_PREFIX distinguishes them. They live here rather than in
// CAPPY_GCS_BUCKET because on a workstation that variable also moves every
// other store onto the bucket.
//
// URL is the `cappy-corpus serve` listener cappy reads; Bucket the
// hosted bucket itself, which cappy-worker's Telegram lock reads directly.
type Fetch struct {
	URL     string   `toml:"url"`
	Bucket  string   `toml:"bucket"`
	Prefix  *string  `toml:"prefix"`
	Sources []string `toml:"sources"`
	Kinds   []string `toml:"kinds"`
	// ExcludeKinds is the artifact kinds left in the bucket whatever else is
	// scoped, so a workstation can hold the corpus without its recordings.
	ExcludeKinds []string `toml:"exclude_kinds"`
	Since        string   `toml:"since"`
	// PollSeconds is how often `cappy watch` copies new meetings; unset,
	// one minute.
	PollSeconds int `toml:"poll_seconds"`
	// LiveSessions sends a running agent session as it stands, every five
	// minutes; unset, a session is sent hourly once it ended.
	LiveSessions bool `toml:"live_sessions"`
	// NewsDays and ResearchDays are how many days of notes `cappy capture
	// library` keeps in the vault's news/ and research/; unset, 30 and 90.
	NewsDays     int `toml:"news_days"`
	ResearchDays int `toml:"research_days"`
}

// Service mirrors config.example.toml's [service] table. The inherited
// quota_probe_interval_seconds, default_task_timeout_seconds and
// summary_characters had no reader and are gone; a file still naming them is
// read as any unknown key is, by ignoring it.
type Service struct {
	PollTimeoutSeconds     int `toml:"poll_timeout_seconds"`
	SelectorTimeoutSeconds int `toml:"selector_timeout_seconds"`
}

// Selector mirrors config.example.toml's [selector] table: the LLM-advisory
// CLI, kept optional throughout routing per "the LLM selector is advisory".
type Selector struct {
	Command []string `toml:"command"`
	Model   string   `toml:"model"`
}

// Project mirrors config.example.toml's [[projects]] table (formerly
// [[roots]], renamed because a project is what a request resolves to).
// description and timeout_seconds had no reader and are ignored like
// [service]'s.
type Project struct {
	Path              string   `toml:"path"`
	Name              string   `toml:"name"`
	PrimaryBranch     string   `toml:"primary_branch"`
	AdditionalFolders []string `toml:"additional_folders"`
	EnabledHarnesses  []string `toml:"enabled_harnesses"`
}

// EffectiveName returns Name, defaulting to the final path element per
// config.example.toml's documented default.
func (p Project) EffectiveName() string {
	if p.Name != "" {
		return p.Name
	}
	return p.Path[strings.LastIndexByte(p.Path, '/')+1:]
}

// Folders returns the root folder first, then any additional folders — the
// same ordering agentrun/app.Project.Folders relies on.
func (p Project) Folders() []string {
	return append([]string{p.Path}, p.AdditionalFolders...)
}

// Load parses the TOML file at path into a Config.
func Load(path string) (Config, error) {
	var cfg Config
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		return Config{}, fmt.Errorf("config: load %s: %w", path, err)
	}
	return cfg, nil
}

// ParseRoster reads a TOML document's [[roster]] rows, config.toml's
// spelling, from bytes: the worker's Slack roster arrives as a secret, not a
// file (cmd/cappy-worker's rosterSlack). Any other table is ignored.
func ParseRoster(data []byte) ([]Member, error) {
	var doc struct {
		Roster []Member `toml:"roster"`
	}
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return nil, fmt.Errorf("config: roster: %w", err)
	}
	return doc.Roster, nil
}

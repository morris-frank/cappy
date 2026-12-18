package app

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Entitlement is a set of catalogue rows a member may call. Entra is the
// source of truth for who holds which: the roster below mirrors it by hand
// until the worker reads the claim itself, which the IAP assertion does not
// carry today (it names the workforce subject and the email, and the pool's
// google.groups mapping stops at IAM). Reading it is a later change, and a
// Graph credential on the worker to look it up is the operator's call, not
// this file's.
type Entitlement string

const (
	// EntitlementOperator holds every row, including each row no other
	// entitlement names.
	EntitlementOperator Entitlement = "operator"
	// EntitlementSpeech is speech on the worker's key: nothing it does
	// starts work or reads anybody's.
	EntitlementSpeech Entitlement = "speech"
	// EntitlementWorkLoop is the work loop shared: saving, launching,
	// resuming and answering its work, pacing it, and removing what it left,
	// with the reads that draw it.
	EntitlementWorkLoop Entitlement = "work-loop"
	// EntitlementEmployee is what every employee holds with no roster row:
	// saving a task and listing their own, speech, and the desk's upgrade,
	// each acting only on the caller's own words. The rows that list or
	// answer the whole library are absent on purpose: they read and resume
	// everybody's work, not the caller's, which backlog-mine alone scopes.
	EntitlementEmployee Entitlement = "employee"
	// EntitlementCorpusAdmin is cappy-corpus serve's admin mode
	// (cmd/cappy-corpus's serve_admin.go), and here only quota-push: an admin's
	// desk measures the logins it holds for the worker's rotation.
	EntitlementCorpusAdmin Entitlement = "corpus-admin"
)

// rowEntitlements is which entitlements reach a row beside the operator's, by
// catalogue name. Deny by default: a row absent here is the operator's alone,
// so a row added to the catalogue is shared only by somebody writing it here,
// and a caller neither the roster nor the employee domain names reaches none.
var rowEntitlements = map[string][]Entitlement{
	"speech-say":           {EntitlementSpeech, EntitlementEmployee},
	"speech-narrate":       {EntitlementSpeech, EntitlementEmployee},
	"speech-dialogue":      {EntitlementSpeech, EntitlementEmployee},
	"speech-revoice":       {EntitlementSpeech, EntitlementEmployee},
	"recording-transcribe": {EntitlementSpeech, EntitlementEmployee},
	"recording-clean":      {EntitlementSpeech, EntitlementEmployee},
	// A desk upgrades itself whatever it is entitled to; the signature, not
	// the caller, vouches for the bytes.
	"release": {EntitlementSpeech, EntitlementWorkLoop, EntitlementEmployee},
	// A Claude token is acted on as the caller's own and nobody else's, so
	// whoever the worker identifies may keep theirs.
	"account-token-show":   {EntitlementSpeech, EntitlementWorkLoop, EntitlementEmployee},
	"account-token-set":    {EntitlementSpeech, EntitlementWorkLoop, EntitlementEmployee},
	"account-token-delete": {EntitlementSpeech, EntitlementWorkLoop, EntitlementEmployee},

	"backlog-add":               {EntitlementWorkLoop, EntitlementEmployee},
	"backlog-mine":              {EntitlementWorkLoop, EntitlementEmployee},
	"backlog-delete":            {EntitlementWorkLoop},
	"backlog-start":             {EntitlementWorkLoop},
	"backlog-schedule":          {EntitlementWorkLoop},
	"backlog-unschedule":        {EntitlementWorkLoop},
	"recording-start":           {EntitlementWorkLoop},
	"recording-decide":          {EntitlementWorkLoop},
	"session-continue":          {EntitlementWorkLoop},
	"session-locate":            {EntitlementWorkLoop},
	"question-answer":           {EntitlementWorkLoop},
	"question-dismiss":          {EntitlementWorkLoop},
	"loop-set-pace":             {EntitlementWorkLoop},
	"workspace-remove-worktree": {EntitlementWorkLoop},
	"workspace-delete-branch":   {EntitlementWorkLoop},
	"account-runs":              {EntitlementWorkLoop},
	"workspace-show":            {EntitlementWorkLoop},
	"backlog-list":              {EntitlementWorkLoop},
	"question-list":             {EntitlementWorkLoop},
	"board":                     {EntitlementWorkLoop},
	"session-list":              {EntitlementWorkLoop},
	// What the board's sessions tab opens, read as the board that lists
	// them is.
	"session-show": {EntitlementWorkLoop},
	"events":       {EntitlementWorkLoop},
	// A reading steers which account every launch runs under, so only the
	// operator and a corpus-admin hand the worker one.
	"quota-push": {EntitlementCorpusAdmin},
	// workspace-research is absent, the operator's alone: it starts work in
	// the operator's own notes repository.
}

// Member is one roster entry: who, by the address IAP verifies, and what
// they hold. Name is how a surface draws them, and grants nothing.
type Member struct {
	Name         string
	Email        string
	Entitlements []Entitlement
}

// Roster is who holds which entitlement. Its zero value entitles nobody.
type Roster struct {
	members []Member
	// employees is the domain whose verified addresses hold
	// EntitlementEmployee with no roster row, and empty recognises nobody.
	employees string
}

// NewRoster refuses an entitlement nobody defined, a member named twice, and
// one named by no address: a typo here would otherwise be a silent refusal,
// or a silent grant to the wrong person.
func NewRoster(members []Member) (Roster, error) {
	known := []Entitlement{EntitlementOperator, EntitlementSpeech, EntitlementWorkLoop, EntitlementEmployee, EntitlementCorpusAdmin}
	var errs []error
	emails := map[string]bool{}
	held := make([]Member, 0, len(members))
	for _, m := range members {
		m.Name, m.Email = strings.TrimSpace(m.Name), strings.ToLower(strings.TrimSpace(m.Email))
		switch {
		case m.Email == "":
			errs = append(errs, errors.New("a roster member names no email"))
		case emails[m.Email]:
			errs = append(errs, fmt.Errorf("%s is on the roster twice", m.Email))
		}
		for _, e := range m.Entitlements {
			if !slices.Contains(known, e) {
				errs = append(errs, fmt.Errorf("%q is no entitlement: %v are", e, known))
			}
		}
		emails[m.Email] = m.Email != ""
		held = append(held, m)
	}
	if err := errors.Join(errs...); err != nil {
		return Roster{}, fmt.Errorf("surface/api: roster: %w", err)
	}
	return Roster{members: held}, nil
}

// WithEmployees recognises every verified address at domain as an employee.
// The domain is the claim to read because hosted, IAP already admits only the
// workforce pool's subjects, and the address is all the assertion names
// besides; the domain is what tells the tenant's own staff from a guest the
// tenant admitted.
func (r Roster) WithEmployees(domain string) Roster {
	r.employees = strings.ToLower(strings.TrimPrefix(strings.TrimSpace(domain), "@"))
	return r
}

// Entitled says whether the caller IAP or the workstation verified may call
// operation: by their roster row where they have one, which is the whole of
// what they hold, else by the employee's defaults where their address is an
// employee's.
func (r Roster) Entitled(caller, operation string) bool {
	if m, ok := r.byEmail(caller); ok {
		return m.may(operation)
	}
	employee := Member{Entitlements: []Entitlement{EntitlementEmployee}}
	return r.employees != "" && strings.HasSuffix(strings.ToLower(strings.TrimSpace(caller)), "@"+r.employees) && employee.may(operation)
}

func (r Roster) byEmail(email string) (Member, bool) {
	email = strings.ToLower(strings.TrimSpace(email))
	for _, m := range r.members {
		if email != "" && m.Email == email {
			return m, true
		}
	}
	return Member{}, false
}

func (m Member) may(operation string) bool {
	if slices.Contains(m.Entitlements, EntitlementOperator) {
		return true
	}
	for _, e := range rowEntitlements[operation] {
		if slices.Contains(m.Entitlements, e) {
			return true
		}
	}
	return false
}

// notEntitled is the 403's words: which row, and that the roster decides.
func notEntitled(operation string) string {
	return "not entitled: " + operation + " is not among what the roster grants you; the operator grants it"
}

package domain

import (
	"regexp"
	"strings"
)

// PlanItem is one item bullet under a PLAN lane header, as the orchestrator
// writes it:
//
//   - Sg4 `add-cappy-login-with-entra-pkce-and-keyc`: parked (…). behind Sg2, Sg3.
//   - Lp1 in-review https://github.com/Acme/platform/pull/523 — … Behind Lg1.
//
// the second, with no task id, being how it writes them since. State is the
// first word after the colon, or after the id, and Behind the item ids after
// "behind", in the order written. It is the order the orchestrator decided,
// read for drawing; nothing launches from it.
type PlanItem struct {
	Lane   string
	ID     string
	Task   string
	State  string
	Behind []string
	// Note is what the bullet says after its state, its behind clause aside:
	// why an item is parked, which pull request holds it.
	Note string
	// Pulls is the pull requests the bullet names, as written.
	Pulls []string
}

// The states an item bullet may be in. Any other word is prose.
// "done" is an operator's step finished, which no pull request holds.
var planStates = map[string]bool{"parked": true, "ready": true, "in-flight": true, "in-review": true, "merged": true, "done": true}

var (
	itemBullet  = regexp.MustCompile("^-\\s+([A-Za-z][A-Za-z0-9-]*)\\s+`([^`]+)`[^:]*:\\s*([a-z-]+)")
	stateBullet = regexp.MustCompile(`^-\s+([A-Za-z][A-Za-z]*[0-9][A-Za-z0-9-]*)\s+([a-z-]+)`)
	behindList  = regexp.MustCompile(`(?i)\bbehind\s+([^.(]+)`)
	// itemID has a digit, so "Behind Lg1, merged and applied" names Lg1 alone.
	itemID = regexp.MustCompile(`^[A-Za-z][A-Za-z]*[0-9][A-Za-z0-9-]*$`)
	// pullRef leaves a bare #N out: a lane's bullet cites other repositories'
	// pull requests by it, so its repository is never the lane's for sure.
	pullRef  = regexp.MustCompile(`https://github\.com/[\w.-]+/[\w.-]+/pull/\d+|\b[\w.-]+#\d+`)
	repoPull = regexp.MustCompile(`^([\w.-]+)#(\d+)$`)
)

// PullURL is a pull request reference's GitHub link: a URL as it stands,
// repo#N in owner's, any other "" (and a bare repo#N with no owner).
func PullURL(owner, ref string) string {
	if strings.HasPrefix(ref, "https://") {
		return ref
	}
	if m := repoPull.FindStringSubmatch(ref); m != nil && owner != "" {
		return "https://github.com/" + owner + "/" + m[1] + "/pull/" + m[2]
	}
	return ""
}

// ParsePlanOrder reads PLAN's item bullets under each lane header, in file
// order. A bullet it cannot read — no task id, a state it does not know, a
// bullet before any lane — is the orchestrator's prose and is skipped, never
// an error: the order is drawn, and a line drawn wrong is worse than none.
func ParsePlanOrder(plan string) []PlanItem {
	var items []PlanItem
	lane := ""
	for _, line := range strings.Split(plan, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			lane = ""
			if m := laneHeader.FindStringSubmatch(line); m != nil {
				lane = m[1]
			}
			continue
		}
		m := itemBullet.FindStringSubmatch(line)
		if m == nil {
			if s := stateBullet.FindStringSubmatch(line); s != nil {
				m = []string{s[0], s[1], "", s[2]}
			}
		}
		if lane == "" || m == nil || !planStates[m[3]] {
			continue
		}
		item := PlanItem{Lane: lane, ID: m[1], Task: m[2], State: m[3]}
		note := line[len(m[0]):]
		if at := behindList.FindStringIndex(note); at != nil {
			note = note[:at[0]]
		}
		item.Note = strings.Trim(note, " .,;:—")
		item.Pulls = pullRef.FindAllString(line, -1)
		if b := behindList.FindStringSubmatch(line); b != nil {
			for _, id := range strings.Split(strings.ReplaceAll(b[1], " and ", ","), ",") {
				if id = strings.TrimSpace(id); itemID.MatchString(id) {
					item.Behind = append(item.Behind, id)
				}
			}
		}
		items = append(items, item)
	}
	return items
}

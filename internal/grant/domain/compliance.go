package domain

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
)

// Rules are a call's formal rules, each checked pass or fail. A page limit
// is measured on the submitted PDF; from markdown it is an estimate at
// WordsPerPage, and says so. Eligibility is never read out of a draft: a
// person declares each fact, and an undeclared one is unknown.
type Rules struct {
	MaxWords         int         `json:"maxWords,omitempty"`
	MaxPages         int         `json:"maxPages,omitempty"`
	WordsPerPage     int         `json:"wordsPerPage,omitempty"`
	RequiredSections []string    `json:"requiredSections,omitempty"`
	Budget           bool        `json:"budget,omitempty"`
	Eligibility      Eligibility `json:"eligibility"`
}

// Eligibility is the facts a call requires and what a person declared of each.
type Eligibility struct {
	Required []string        `json:"required,omitempty"`
	Declared map[string]bool `json:"declared,omitempty"`
}

// ParseRules reads a rules file.
func ParseRules(raw []byte) (Rules, error) {
	var r Rules
	if err := json.Unmarshal(raw, &r); err != nil {
		return Rules{}, fmt.Errorf("rules: %w", err)
	}
	return r, nil
}

// Status is one rule's outcome. Unknown is a rule the draft gives nothing to
// check it against, which is not a pass.
type Status string

const (
	Pass    Status = "pass"
	Fail    Status = "fail"
	Unknown Status = "unknown"
)

// RuleResult is one rule checked.
type RuleResult struct {
	Rule   string `json:"rule"`
	Status Status `json:"status"`
	Detail string `json:"detail"`
}

// Check runs every rule rules sets against a markdown draft, in a fixed order.
func Check(draft string, rules Rules) []RuleResult {
	var out []RuleResult
	words := len(strings.Fields(draft))
	if rules.MaxWords > 0 {
		out = append(out, limit("words", words, rules.MaxWords, fmt.Sprintf("%d words, limit %d", words, rules.MaxWords)))
	}
	if rules.MaxPages > 0 {
		if rules.WordsPerPage <= 0 {
			out = append(out, RuleResult{"pages", Unknown, "no wordsPerPage to estimate pages from markdown; check the PDF"})
		} else {
			pages := int(math.Ceil(float64(words) / float64(rules.WordsPerPage)))
			out = append(out, limit("pages", pages, rules.MaxPages,
				fmt.Sprintf("%d pages, an estimate at %d words a page; limit %d; the PDF's count is the one that is checked", pages, rules.WordsPerPage, rules.MaxPages)))
		}
	}
	headings := headingsOf(draft)
	for _, s := range rules.RequiredSections {
		r := RuleResult{"section " + s, Fail, "no heading names it"}
		for _, h := range headings {
			if strings.Contains(strings.ToLower(h), strings.ToLower(s)) {
				r = RuleResult{"section " + s, Pass, "heading: " + h}
				break
			}
		}
		out = append(out, r)
	}
	if rules.Budget {
		out = append(out, budget(draft))
	}
	for _, f := range rules.Eligibility.Required {
		declared, ok := rules.Eligibility.Declared[f]
		switch {
		case !ok:
			out = append(out, RuleResult{"eligibility " + f, Unknown, "not declared"})
		case declared:
			out = append(out, RuleResult{"eligibility " + f, Pass, "declared true"})
		default:
			out = append(out, RuleResult{"eligibility " + f, Fail, "declared false"})
		}
	}
	return out
}

func limit(rule string, n, max int, detail string) RuleResult {
	if n > max {
		return RuleResult{rule, Fail, detail}
	}
	return RuleResult{rule, Pass, detail}
}

func headingsOf(draft string) []string {
	var hs []string
	for _, line := range strings.Split(draft, "\n") {
		if t := strings.TrimSpace(line); strings.HasPrefix(t, "#") {
			hs = append(hs, strings.TrimSpace(strings.TrimLeft(t, "#")))
		}
	}
	return hs
}

// budget checks every markdown table holding a row that starts "total": each
// numeric column's total equals the sum of the rows above it since the last
// total, and a column headed with % sums to 100 over those rows. A total also
// passes where it equals that sum with unlabelled subtotals ("Direct costs")
// counted once, as the rows they sum.
func budget(draft string) RuleResult {
	var problems []string
	checked := 0
	for _, t := range tables(draft) {
		header, rows := t[0], t[1:]
		var since [][]string
		for _, row := range rows {
			first := strings.ToLower(strings.Trim(cell(row, 0), "* "))
			if !strings.HasPrefix(first, "total") && !strings.HasPrefix(first, "subtotal") {
				since = append(since, row)
				continue
			}
			checked++
			folded := foldSubtotals(since, len(header))
			for c := 1; c < len(header); c++ {
				want, ok := number(cell(row, c))
				if !ok {
					continue
				}
				sum := columnSum(since, c)
				if alt := columnSum(folded, c); math.Abs(sum-want) > 0.5 && math.Abs(alt-want) <= 0.5 {
					sum = alt
				}
				if math.Abs(sum-want) > 0.5 {
					problems = append(problems, fmt.Sprintf("%q column %q: rows sum to %s, total says %s", cell(row, 0), header[c], fmtNum(sum), fmtNum(want)))
				}
				if strings.Contains(header[c], "%") && math.Abs(sum-100) > 0.5 {
					problems = append(problems, fmt.Sprintf("column %q sums to %s%%, not 100%%", header[c], fmtNum(sum)))
				}
			}
			since = nil
		}
	}
	switch {
	case checked == 0:
		return RuleResult{"budget arithmetic", Unknown, "no table with a total row"}
	case len(problems) > 0:
		return RuleResult{"budget arithmetic", Fail, strings.Join(problems, "; ")}
	}
	return RuleResult{"budget arithmetic", Pass, fmt.Sprintf("%d total rows add up", checked)}
}

func columnSum(rows [][]string, c int) float64 {
	sum := 0.0
	for _, r := range rows {
		v, _ := number(cell(r, c))
		sum += v
	}
	return sum
}

// foldSubtotals replaces each run of two or more rows with the row after it
// where that row's every number equals the run's sum: a subtotal, which stands
// for the rows it adds up.
func foldSubtotals(rows [][]string, cols int) [][]string {
	var out [][]string
	for _, row := range rows {
		numbers, equal := 0, len(out) >= 2
		for c := 1; c < cols && equal; c++ {
			if v, ok := number(cell(row, c)); ok {
				numbers++
				equal = math.Abs(columnSum(out, c)-v) <= 0.5
			}
		}
		if equal && numbers > 0 {
			out = nil
		}
		out = append(out, row)
	}
	return out
}

// tables are the draft's markdown tables, each a header and its body rows,
// the delimiter row dropped.
func tables(draft string) [][][]string {
	var out [][][]string
	var cur [][]string
	flush := func() {
		if len(cur) > 1 {
			out = append(out, cur)
		}
		cur = nil
	}
	for _, line := range strings.Split(draft, "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "|") {
			flush()
			continue
		}
		cells := strings.Split(strings.Trim(t, "|"), "|")
		for i := range cells {
			cells[i] = strings.TrimSpace(cells[i])
		}
		if strings.Trim(strings.Join(cells, ""), "-: ") == "" {
			continue
		}
		cur = append(cur, cells)
	}
	flush()
	return out
}

func cell(row []string, i int) string {
	if i < len(row) {
		return row[i]
	}
	return ""
}

// number reads a cell as a number: currency, emphasis and space thousands
// separators stripped; an empty or wordy cell is no number. A comma is the
// decimal mark where it is the last separator and one or two digits follow
// it ("5 195,55"), else a thousands separator ("1,000", "3,104.45").
func number(s string) (float64, bool) {
	s = strings.NewReplacer("€", "", "EUR", "", "%", "", "*", "", " ", "", "\u00a0", "").Replace(s)
	if s == "" {
		return 0, false
	}
	if c := strings.LastIndex(s, ","); c >= 0 && c > strings.LastIndex(s, ".") && len(s)-c-1 <= 2 {
		s = strings.ReplaceAll(s[:c], ".", "") + "." + s[c+1:]
	}
	s = strings.ReplaceAll(s, ",", "")
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil
}

func fmtNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

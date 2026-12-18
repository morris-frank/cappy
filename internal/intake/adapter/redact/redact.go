// Package redact implements intake/app's Redactor over gitleaks' detect
// package, running the rule set `mise run check`'s gitleaks scans the checkout with:
// .gitleaks.toml, which extends gitleaks' defaults. One rule set, so a token
// shape the scan learns is one a held session loses.
//
// A line is scanned as written. One with no finding is held byte for byte; one
// with a finding has each JSON string that holds it decoded, the secret
// replaced by [REDACTED:<rule-id>], and the string encoded again, so the line
// stays the record it was. A line that is not JSON — the half-written last
// record of a session still being written — has the secret replaced where it
// sits. A secret neither can remove is an error, and the session is not held.
//
// Nothing a finding says reaches an error: an error names a line number. The
// gitleaks logger writes to stderr at info, and every event of its that
// carries a finding's text is debug or trace.
package redact

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"

	"github.com/spf13/viper"
	"github.com/zricethezav/gitleaks/v8/config"
	"github.com/zricethezav/gitleaks/v8/detect"

	"github.com/morris-frank/cappy/internal/intake/domain"
)

const module = "github.com/zricethezav/gitleaks/v8"

// Gitleaks is a Redactor over one rule set.
type Gitleaks struct {
	detector *detect.Detector
	ruleSet  string
	version  string
	// slots bounds the lines scanned at once over every Redact together, a
	// core short of the process's: a push of ~900 sessions held both of
	// serve's cores and Cloud Run answered its web pages 429 (2026-12-02).
	slots chan struct{}
}

// New builds a Redactor from a gitleaks TOML rule set, cappy.GitleaksRules()
// at the composition root. A set that says [extend] useDefault is merged with
// gitleaks' defaults here rather than by gitleaks: its own extension counts
// depth in a package global nothing resets, so the third rule set a process
// built came back without the defaults and said nothing. A rule of ours
// replaces a default of the same id whole, where gitleaks merges field by
// field; .gitleaks.toml overrides none.
func New(rules []byte) (*Gitleaks, error) {
	vc, err := read(rules)
	if err != nil {
		return nil, err
	}
	if vc.Extend.UseDefault {
		defaults, err := read([]byte(config.DefaultConfig))
		if err != nil {
			return nil, err
		}
		vc = withDefaults(vc, defaults)
	}
	cfg, err := vc.Translate()
	if err != nil {
		return nil, fmt.Errorf("redact: read rules: %w", err)
	}
	return &Gitleaks{
		detector: detect.NewDetector(cfg),
		ruleSet:  fmt.Sprintf(".gitleaks.toml@sha256:%x", sha256.Sum256(rules)),
		version:  version(),
		slots:    make(chan struct{}, max(1, runtime.GOMAXPROCS(0)-1)),
	}, nil
}

func read(rules []byte) (config.ViperConfig, error) {
	v := viper.New()
	v.SetConfigType("toml")
	var vc config.ViperConfig
	if err := v.ReadConfig(bytes.NewReader(rules)); err != nil {
		return vc, fmt.Errorf("redact: read rules: %w", err)
	}
	if err := v.Unmarshal(&vc); err != nil {
		return vc, fmt.Errorf("redact: read rules: %w", err)
	}
	return vc, nil
}

// withDefaults is vc with every default rule it neither defines nor disables,
// and every default allowlist, leaving nothing for Translate to extend.
func withDefaults(vc, defaults config.ViperConfig) config.ViperConfig {
	skip := map[string]bool{}
	for _, id := range vc.Extend.DisabledRules {
		skip[id] = true
	}
	for _, r := range vc.Rules {
		skip[r.ID] = true
	}
	for _, r := range defaults.Rules {
		if !skip[r.ID] {
			vc.Rules = append(vc.Rules, r)
		}
	}
	// The defaults still write their allowlist in the deprecated [allowlist]
	// form, so the shim is the only field that carries it.
	if defaults.AllowList != nil { //nolint:staticcheck // gitleaks' own defaults use the shim
		vc.Allowlists = append(vc.Allowlists, defaults.AllowList) //nolint:staticcheck // as above
	}
	vc.Allowlists = append(vc.Allowlists, defaults.Allowlists...)
	vc.Extend = config.Extend{}
	return vc
}

// version is the gitleaks module linked into this binary, verbatim.
func version() string {
	if info, ok := debug.ReadBuildInfo(); ok {
		for _, dep := range info.Deps {
			if dep.Path == module {
				return dep.Version
			}
		}
	}
	return "unknown"
}

// Redact implements app.Redactor.
func (g *Gitleaks) Redact(ctx context.Context, jsonl []byte) ([]byte, domain.Redaction, error) {
	redaction := domain.Redaction{
		Redactor: "gitleaks", Version: g.version, RuleSet: g.ruleSet,
		Findings: map[string]int{},
	}
	// Lines are scanned in parallel within g.slots, gitleaks' detector being
	// safe for it as its own file scans use it, and joined in order.
	lines := bytes.SplitAfter(jsonl, []byte{'\n'})
	type scanned struct {
		held   []byte
		counts map[string]int
		err    error
	}
	results := make([]scanned, len(lines))
	var wg sync.WaitGroup
	slots := g.slots
	for i, line := range lines {
		wg.Add(1)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots; wg.Done() }()
			if err := ctx.Err(); err != nil {
				results[i].err = err
				return
			}
			body, newline := bytes.CutSuffix(line, []byte{'\n'})
			counts := map[string]int{}
			held, err := g.line(body, counts)
			if newline {
				held = append(held[:len(held):len(held)], '\n')
			}
			results[i] = scanned{held: held, counts: counts, err: err}
		}()
	}
	wg.Wait()
	out := make([]byte, 0, len(jsonl))
	for i, r := range results {
		if r.err != nil {
			return nil, domain.Redaction{}, fmt.Errorf("redact: line %d: %w", i+1, r.err)
		}
		out = append(out, r.held...)
		for rule, n := range r.counts {
			redaction.Findings[rule] += n
		}
	}
	return out, redaction, nil
}

// line redacts one line, adding what it removed to counts.
func (g *Gitleaks) line(line []byte, counts map[string]int) ([]byte, error) {
	found := g.detector.DetectString(string(line))
	if len(found) == 0 {
		return line, nil
	}
	// The secrets as written, and — where one sits inside a JSON string with
	// an escape in it, as a PEM key's newlines do — as that string decodes.
	secrets := map[string]string{}
	for _, f := range found {
		if f.Secret == "" {
			continue
		}
		addSecret(secrets, f.Secret, f.RuleID)
		var decoded string
		if json.Unmarshal([]byte(`"`+f.Secret+`"`), &decoded) == nil {
			addSecret(secrets, decoded, f.RuleID)
		}
	}
	var held []byte
	if json.Valid(line) {
		held = g.literals(line, secrets, counts)
	} else {
		held = []byte(replace(string(line), secrets, counts))
	}
	for secret := range secrets {
		if bytes.Contains(held, []byte(secret)) {
			return nil, fmt.Errorf("a %s finding could not be removed", secrets[secret])
		}
	}
	return held, nil
}

func addSecret(secrets map[string]string, secret, rule string) {
	if _, ok := secrets[secret]; !ok {
		secrets[secret] = rule
	}
}

// literals rewrites each JSON string literal of a valid line that holds a
// secret, leaving every other byte where it was.
func (g *Gitleaks) literals(line []byte, secrets map[string]string, counts map[string]int) []byte {
	var out []byte
	for i := 0; i < len(line); i++ {
		if line[i] != '"' {
			out = append(out, line[i])
			continue
		}
		end := i + 1
		for line[end] != '"' {
			if line[end] == '\\' {
				end++
			}
			end++
		}
		literal := line[i : end+1]
		i = end
		var s string
		if json.Unmarshal(literal, &s) != nil {
			out = append(out, literal...)
			continue
		}
		// A string can hold a secret the whole line's scan did not, once its
		// escapes are decoded; it is scanned in its own right.
		for _, f := range g.detector.DetectString(s) {
			if f.Secret != "" {
				addSecret(secrets, f.Secret, f.RuleID)
			}
		}
		redacted := replace(s, secrets, counts)
		if redacted == s {
			out = append(out, literal...)
			continue
		}
		out = append(out, encode(redacted)...)
	}
	return out
}

// replace substitutes every secret in s, longest first so one that contains
// another is taken whole.
func replace(s string, secrets map[string]string, counts map[string]int) string {
	for _, secret := range longestFirst(secrets) {
		if n := strings.Count(s, secret); n > 0 {
			counts[secrets[secret]] += n
			s = strings.ReplaceAll(s, secret, "[REDACTED:"+secrets[secret]+"]")
		}
	}
	return s
}

func longestFirst(secrets map[string]string) []string {
	keys := make([]string, 0, len(secrets))
	for k := range secrets {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if len(keys[i]) != len(keys[j]) {
			return len(keys[i]) > len(keys[j])
		}
		return keys[i] < keys[j]
	})
	return keys
}

// encode is s as a JSON string, without the HTML escaping json.Marshal adds
// and nothing in a session asked for.
func encode(s string) []byte {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(s)
	return bytes.TrimSuffix(b.Bytes(), []byte{'\n'})
}

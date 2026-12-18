package redact_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"math/rand/v2"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/morris-frank/cappy"
	"github.com/morris-frank/cappy/internal/intake/adapter/redact"
)

// shape is one token shape this corpus holds, built at test time: a literal
// here would be a finding `mise run check`'s gitleaks fails the checkout on, which is
// the scan doing its job.
type shape struct {
	rule  string
	token string
	// context is the words around it, for the rules that need a keyword.
	context string
}

func shapes() []shape {
	r := rand.New(rand.NewPCG(7, 11))
	pick := func(alphabet string, n int) string {
		var b strings.Builder
		for range n {
			b.WriteByte(alphabet[r.IntN(len(alphabet))])
		}
		return b.String()
	}
	const alnum = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	const lower = "abcdefghijklmnopqrstuvwxyz0123456789"
	const digits = "0123456789"
	pem := "-----BEGIN RSA " + "PRIVATE KEY-----\n" + pick(alnum, 64) + "\n" + pick(alnum, 64) + "\n-----END RSA PRIVATE KEY-----"
	return []shape{
		{rule: "anthropic-api-key", token: "sk-ant-api03-" + pick(alnum, 93) + "AA"},
		{rule: "anthropic-oauth-token", token: "sk-ant-oat01-" + pick(alnum, 95)},
		{rule: "openai-api-key", token: "sk-proj-" + pick(alnum, 74) + "T3BlbkFJ" + pick(alnum, 74)},
		{rule: "github-pat", token: "ghp_" + pick(alnum, 36)},
		{rule: "slack-bot-token", token: "xoxb-" + pick(digits, 12) + "-" + pick(digits, 12) + "-" + pick(alnum, 24)},
		{rule: "linear-api-key", token: "lin_api_" + pick(lower, 40)},
		{rule: "telegram-bot-api-token", token: pick(digits, 10) + ":A" + pick(alnum, 34), context: "TELEGRAM_BOT_TOKEN="},
		{rule: "gcp-api-key", token: "AIza" + pick(alnum, 35)},
		{rule: "aws-access-token", token: "AKIA" + pick("ABCDEFGHIJKLMNOPQRSTUVWXYZ234567", 16)},
		{rule: "private-key", token: pem},
	}
}

// fixture is a Claude Code session whose tool results carry each shape, as a
// Read of an .env or a key file would.
func fixture(t *testing.T, all []shape) []byte {
	t.Helper()
	var b bytes.Buffer
	b.WriteString(`{"type":"user","message":{"role":"user","content":"read the env"},"sessionId":"s1"}` + "\n")
	for i, s := range all {
		line, err := json.Marshal(map[string]any{
			"type": "user", "sessionId": "s1", "uuid": i,
			"message": map[string]any{"role": "user", "content": []any{map[string]any{
				"type": "tool_result", "tool_use_id": "toolu_1", "content": s.context + s.token + "\n",
			}}},
		})
		if err != nil {
			t.Fatal(err)
		}
		b.Write(line)
		b.WriteByte('\n')
	}
	return b.Bytes()
}

func newRedactor(t *testing.T) *redact.Gitleaks {
	t.Helper()
	g, err := redact.New(cappy.GitleaksRules())
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func TestEveryTokenShapeComesOutRedactedAndParseable(t *testing.T) {
	all := shapes()
	raw := fixture(t, all)
	var got []byte
	var err error
	stderr := captureStderr(t, func() {
		got, _, err = newRedactor(t).Redact(context.Background(), raw)
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range all {
		if bytes.Contains(got, []byte(s.token)) || bytes.Contains(got, []byte(jsonText(s.token))) {
			t.Errorf("%s survived redaction", s.rule)
		}
		if !bytes.Contains(got, []byte("[REDACTED:"+s.rule+"]")) {
			t.Errorf("no [REDACTED:%s] in the held bytes", s.rule)
		}
		if strings.Contains(stderr, s.token) || strings.Contains(stderr, jsonText(s.token)) {
			t.Errorf("%s reached stderr", s.rule)
		}
	}
	lines := bufio.NewScanner(bytes.NewReader(got))
	lines.Buffer(nil, 1<<20)
	n := 0
	for lines.Scan() {
		n++
		if !json.Valid(lines.Bytes()) {
			t.Errorf("line %d is no longer JSON: %s", n, lines.Bytes())
		}
	}
	if n != len(all)+1 {
		t.Fatalf("%d lines held, want %d", n, len(all)+1)
	}
}

func TestTheRedactionSaysWhatRanAndWhatItFound(t *testing.T) {
	all := shapes()
	_, redaction, err := newRedactor(t).Redact(context.Background(), fixture(t, all))
	if err != nil {
		t.Fatal(err)
	}
	if redaction.Redactor != "gitleaks" || redaction.Version == "" || !strings.HasPrefix(redaction.RuleSet, ".gitleaks.toml@sha256:") {
		t.Fatalf("redaction = %+v", redaction)
	}
	for _, s := range all {
		if redaction.Findings[s.rule] != 1 {
			t.Errorf("findings[%s] = %d, want 1", s.rule, redaction.Findings[s.rule])
		}
	}
	if len(redaction.Findings) != len(all) {
		t.Errorf("findings = %v, want exactly the %d planted rules", redaction.Findings, len(all))
	}
}

func TestALineWithNothingToRedactIsHeldByteForByte(t *testing.T) {
	raw := []byte("{\"b\":1,  \"a\":\"\\u00e9 <x>\"}\n{\"half\":")
	got, redaction, err := newRedactor(t).Redact(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, raw) {
		t.Fatalf("held %q, want %q", got, raw)
	}
	if redaction.Findings == nil || len(redaction.Findings) != 0 {
		t.Fatalf("findings = %#v, want an empty set: it ran and found nothing", redaction.Findings)
	}
}

func TestAHalfWrittenLineIsStillRedacted(t *testing.T) {
	token := shapes()[3].token
	raw := []byte(`{"type":"user","message":{"content":"` + token)
	got, _, err := newRedactor(t).Redact(context.Background(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(got, []byte(token)) {
		t.Fatalf("a half-written record kept its token: %s", got)
	}
}

func TestAnErrorQuotesNoFinding(t *testing.T) {
	all := shapes()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := newRedactor(t).Redact(ctx, fixture(t, all))
	if err == nil {
		t.Fatal("a cancelled redaction succeeded")
	}
	for _, s := range all {
		if strings.Contains(err.Error(), s.token) {
			t.Errorf("error quotes %s: %v", s.rule, err)
		}
	}
}

func jsonText(s string) string {
	b, _ := json.Marshal(s)
	return string(b[1 : len(b)-1])
}

// captureStderr is gitleaks' logger's destination, which it chooses at init.
func captureStderr(t *testing.T, f func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	saved := os.Stderr
	os.Stderr = w
	done := make(chan string)
	go func() {
		b, _ := io.ReadAll(r)
		done <- string(b)
	}()
	f()
	os.Stderr = saved
	_ = w.Close()
	return <-done
}

// gitleaks extends a rule set with its defaults through a depth counter it
// never resets, so a third New once came back with no default rules at all.
func TestEveryRedactorAProcessBuildsHasTheDefaultRules(t *testing.T) {
	token := shapes()[3].token
	for i := range 4 {
		got, _, err := newRedactor(t).Redact(context.Background(), []byte(token))
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(got, []byte(token)) {
			t.Fatalf("redactor %d kept a github-pat", i+1)
		}
	}
}

// Redaction leaves a core to everything else the process serves, however many
// sessions are redacted at once: a desk's push of ~900 sessions held both of
// serve's cores and Cloud Run answered its web pages 429 (2026-12-02).
func TestRedactionLeavesACoreFree(t *testing.T) {
	want := max(1, runtime.GOMAXPROCS(0)-1)
	if got := redact.Scanners(newRedactor(t)); got != want {
		t.Fatalf("scans %d lines at once on %d cores; want %d", got, runtime.GOMAXPROCS(0), want)
	}
}

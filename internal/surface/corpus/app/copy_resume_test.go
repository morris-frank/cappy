package app

import (
	"html"
	"strings"
	"testing"
)

// A session's Copy resume command puts the exact command on the clipboard
// whatever the browser makes of the Clipboard API. The action is a focusable
// button carrying the command, which page.js copies on a click, Enter or
// Space. Where the browser lacks that API (an origin it does not count
// secure) or refuses it (a blocked or unanswerable permission), the click
// once did nothing at all or said it failed; now it falls back to the copy
// command over a selection, which needs only the click, and says it failed
// only where both refused.
func TestCopyResumeCommandCopiesWhereTheClipboardAPIIsRefused(t *testing.T) {
	body := showBody(t, sessionDoc())
	const command = "cd /home/operator/code/mario && claude --resume 3f6c2a1e"
	action := `<span class="action" role="button" tabindex="0" data-copy="` + html.EscapeString(command) + `"`
	if inlineScript(body) || !strings.Contains(body, action) || !strings.Contains(body, "Copy resume command</span>") {
		t.Fatalf("the session page lacks its resume action %s, or loads more than page.js:\n%s", action, body)
	}

	script := servedScript(t)
	// Enter and Space on a focused copy button are its click.
	for _, want := range []string{`closest("[data-copy][role=button]")`, `event.key === "Enter" || event.key === " "`, "target.click();"} {
		if !strings.Contains(script, want) {
			t.Errorf("page.js lacks %q", want)
		}
	}
	_, click, found := strings.Cut(script, `var target = event.target.closest("[data-copy]");`)
	click, _, _ = strings.Cut(click, "\n});")
	if !found {
		t.Fatal("page.js no longer finds a data-copy element on a click")
	}
	if strings.Contains(click, "navigator.clipboard") {
		t.Errorf("a data-copy click still hinges on the Clipboard API, so a browser without it copies nothing:\n%s", click)
	}
	for _, want := range []string{
		`copyText(target.getAttribute("data-copy"))`,
		`said(target, "copied", "Copied", 1500);`,
		`said(target, "copy-failed", "Copy failed: select the text", 4000);`,
	} {
		if !strings.Contains(click, want) {
			t.Errorf("a data-copy click lacks %q:\n%s", want, click)
		}
	}
	// A second copy's status is not cleared by the first's timer.
	if !strings.Contains(script, "if (turn === saying) {\n      copyStatus.textContent = \"\";") {
		t.Error("an earlier copy's timer still clears a later copy's status")
	}
	_, copyText, found := strings.Cut(script, "var copyText = function (words) {")
	copyText, _, _ = strings.Cut(copyText, "\n};")
	if !found {
		t.Fatal("page.js has no copyText")
	}
	for _, want := range []string{
		`document.execCommand("copy")`,
		"if (!navigator.clipboard || !navigator.clipboard.writeText) {\n    return byCommand();",
		"navigator.clipboard.writeText(words).catch(byCommand)",
	} {
		if !strings.Contains(copyText, want) {
			t.Errorf("copyText lacks %q, so a missing or refused Clipboard API is not covered:\n%s", want, copyText)
		}
	}
}

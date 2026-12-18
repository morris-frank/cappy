package main

import (
	"bytes"
	_ "embed"
	"encoding/xml"
	"strings"
	"text/template"
)

// deskLabel is the desk's launchd label, the bundle identifier's.
const deskLabel = "com.maurice-frank.cappy"

// formerLabels are the desk's label before the rename and the mario jobs no
// release installs any more, the work loop's among them: retire boots each out
// and deletes its plist, so none keeps running from a stale checkout. The
// first stays first, adopt reads it. Goes with oldnames.
var formerLabels = []string{
	"mario.cappy", "mario.capture-conversations",
	"mario.loop", "mario.rosalina", "mario.plan", "mario.plan-on-task", "mario.drift", "mario.compact", "mario.capture-hubspot",
}

//go:embed launchagent.plist.tmpl
var launchAgentTemplate string

// launchAgent is the plist `cappy install` writes. The template ships inside
// the binary because a coworker who downloaded cappy has no checkout to render
// one from.
type launchAgent struct {
	// Binary is deskBinary's, the one `cappy upgrade` installs over, so an
	// upgrade needs no reinstall.
	Binary string
	LogDir string
	// Path is the installer's PATH, so the desk finds the player and the
	// focus command a login shell would.
	Path string
	// Home is the working directory, where a .env is read from.
	Home string
}

// Bundle is the bundle identifier when Binary is Cappy.app's, which the
// template names so Login Items shows Cappy and not a bare label.
func (a launchAgent) Bundle() string {
	if inBundle(a.Binary) {
		return bundleID
	}
	return ""
}

// Label is the template's, so the label is spelled once.
func (launchAgent) Label() string { return deskLabel }

// render fills the template, every machine-supplied value XML-escaped: a path
// with an ampersand in it is a plist launchd will not parse, and the failure
// is a job that installs and never runs.
func (a launchAgent) render() ([]byte, error) {
	tmpl, err := template.New("plist").Funcs(template.FuncMap{"xml": func(s string) string {
		var b strings.Builder
		_ = xml.EscapeText(&b, []byte(s))
		return b.String()
	}}).Parse(launchAgentTemplate)
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	if err := tmpl.Execute(&out, a); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

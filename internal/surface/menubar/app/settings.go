package app

import (
	"context"
	"strings"
)

// Settings are this Mac's capture sources and setup's components, read and
// never toggled: a source is on or off as config.toml's [fetch] says and a
// component present or absent as `cappy setup` finds it, so each stays
// changed in one place, which EditConfig and RunSetup open. A present
// component's Open opens the component itself. None writes anything. The
// hosted sweep's sources are the corpus page's, not drawn here.
type Settings struct {
	Sources []Setting
	// SourcesUnread is why [fetch] could not be read, drawn in place of the
	// sources: a source not consulted is not one that is off.
	SourcesUnread string
	Components    []Setting
	EditConfig    func(context.Context)
	RunSetup      func(context.Context)
}

// Setting is one source or component and whether it is on; Open, a present
// component's press, is nil where it has nothing to open. Version is a
// component's as found on disk, empty where nobody read it.
type Setting struct {
	Name    string
	On      bool
	Version string
	Open    func(context.Context)
}

// SettingsView is the gear's view: the local capture sources as icons, one
// row of three tiles — the agent, the vault and cappy, each with its version,
// the vault's its last sync — then the upgrade and Quit. There is no worker
// switch: the hosted worker is assumed (round two, 2026-12-05), and `cappy
// worker` still switches.
type SettingsView struct {
	Sources       []TileView      `json:"sources"`
	SourcesUnread string          `json:"sourcesUnread,omitempty"`
	Components    []ComponentView `json:"components"`
	UpdateFailed  string          `json:"updateFailed,omitempty"`
	Upgrade       *Button         `json:"upgrade,omitempty"`
	EditConfig    string          `json:"editConfig,omitempty"`
	Quit          string          `json:"quit,omitempty"`
}

// TileView is one icon: Icon names an embedded image or glyph, State "ok",
// "off", "broken" or "unknown", Tip the reading in words, and Action where it
// is changed or opened.
type TileView struct {
	Name   string `json:"name"`
	Icon   string `json:"icon,omitempty"`
	State  string `json:"state"`
	Tip    string `json:"tip"`
	Action string `json:"action,omitempty"`
}

// ComponentView is one of the three tiles: a TileView with its Label and
// Version beneath, "?" where nobody read it.
type ComponentView struct {
	TileView
	Label   string `json:"label"`
	Version string `json:"version"`
}

func (d Desk) settings(a Actions) SettingsView {
	s := d.Settings
	v := SettingsView{Sources: []TileView{}, Components: []ComponentView{}, SourcesUnread: s.SourcesUnread, UpdateFailed: d.UpdateFailed}
	edit := a.press("config.edit", s.EditConfig)
	v.EditConfig = edit
	if s.SourcesUnread == "" {
		for _, src := range s.Sources {
			t := TileView{Name: src.Name, Icon: sourceIcons[src.Name], State: "ok", Tip: src.Name + " on"}
			if !src.On {
				t.State, t.Tip, t.Action = "off", src.Name+" off: edit config.toml", edit
			}
			v.Sources = append(v.Sources, t)
		}
	}
	for _, c := range s.Components {
		label := componentLabels[c.Name]
		if label == "" {
			label = c.Name
		}
		t := ComponentView{TileView: TileView{Name: c.Name, Icon: componentIcons[c.Name], State: "ok", Tip: label + " present", Action: a.press("component.open/"+c.Name, c.Open)}, Label: label, Version: c.Version}
		if c.Name == "team-vault" {
			word, why := vaultLine(d.Vault)
			t.Version, t.Tip = word, strings.TrimSuffix("Vault "+word+": "+why, ": ")
		}
		if t.Version == "" {
			t.Version = "?"
		}
		if !c.On {
			t.State, t.Tip, t.Action = "broken", c.Name+" absent: run setup", a.press("setup.run", s.RunSetup)
		}
		v.Components = append(v.Components, t)
	}
	cappy := ComponentView{TileView: TileView{Name: "cappy", Icon: "cappy", State: "ok", Tip: "Cappy " + d.Version}, Label: "Cappy", Version: d.Version}
	if cappy.Version == "" {
		cappy.Version, cappy.State = "?", "unknown"
	}
	v.Components = append(v.Components, cappy)
	if d.Upgrade != nil {
		v.Upgrade = &Button{Label: "Upgrade", Icon: "refresh", Action: a.press("upgrade", d.Upgrade), Confirm: &Confirmation{
			Question: "Upgrade Cappy?",
			Detail:   "Cappy installs the newest signed release, as cappy upgrade does, and restarts in its place.",
			Answer:   "Upgrade",
		}}
	}
	v.Quit = a.press("quit", d.Quit)
	return v
}

// The images and glyphs the page draws for a source or component, by the
// embedded asset's name (adapter/appkit's images/ and web/icons/). Every
// source kind has one; one with none would draw its initial.
var (
	componentIcons  = map[string]string{"claude-code": "claude", "team-vault": "vault"}
	componentLabels = map[string]string{"claude-code": "Claude Code", "team-vault": "Vault"}
	sourceIcons     = map[string]string{
		"teams": "teams", "graph": "teams", "onedrive": "onedrive", "slack": "slack", "zotero": "zotero",
		"feed": "feeds", "feeds": "feeds",
		"local-file": "file", "hubspot": "hubspot", "link": "link", "literature": "book",
		"jamie": "jamie", "sessions": "message-circle",
	}
)

package appkit

import (
	"embed"
	"encoding/base64"
	"encoding/json"
	"strings"
)

// The popover's page: web/'s HTML, CSS and script, embedded and assembled
// into one self-contained document, so the web view loads nothing from disk
// or the network and Cappy.app stays one binary.
//
// images are the page's own icons, 36 pixels square for 18 points: the team
// vault cut from the vault's brand/icon, Cappy's from the repository's icon,
// Claude's mark from lobehub.com's icons, Codex's OpenAI's own, and the
// sources' from dashboardicons.com.
//
//go:embed images/*.png
var images embed.FS

// web/icons are the page's line glyphs, inlined as markup so they take the
// text's colour: Tabler outline icons under Tabler's own names (1.5 stroke on
// its 24px grid, 1px at 16px), as the design system draws them, and
// Jamie's and HubSpot's marks as the corpus page draws them
// (internal/platform/web/templates/marks.html).
//
//go:embed web/index.html web/popover.css web/popover.js web/icons/*.svg
var web embed.FS

// page is the document the web view loads: index.html with the stylesheet,
// the images as data URIs by name, the glyphs as markup by name, and the
// script inlined in its place.
func page() string {
	read := func(name string) string {
		b, err := web.ReadFile("web/" + name)
		if err != nil {
			// The embedded directory: a failure is an edit here.
			panic(err)
		}
		return string(b)
	}
	icons := map[string]string{}
	files, err := images.ReadDir("images")
	if err != nil {
		panic(err)
	}
	for _, f := range files {
		png, err := images.ReadFile("images/" + f.Name())
		if err != nil {
			panic(err)
		}
		icons[strings.TrimSuffix(f.Name(), ".png")] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	}
	iconJSON, err := json.Marshal(icons)
	if err != nil {
		panic(err)
	}
	glyphs := map[string]string{}
	svgs, err := web.ReadDir("web/icons")
	if err != nil {
		panic(err)
	}
	for _, f := range svgs {
		// Inline SVG needs no namespace, and the page names no URL at all.
		svg := strings.Replace(strings.TrimSpace(read("icons/"+f.Name())), ` xmlns="http://www.w3.org/2000/svg"`, "", 1)
		glyphs[strings.TrimSuffix(f.Name(), ".svg")] = svg
	}
	glyphJSON, err := json.Marshal(glyphs)
	if err != nil {
		panic(err)
	}
	return strings.NewReplacer(
		"/*STYLE*/", read("popover.css"),
		"/*ICONS*/", "window.CAPPY_ICONS = "+string(iconJSON)+";",
		"/*GLYPHS*/", "window.CAPPY_GLYPHS = "+string(glyphJSON)+";",
		"/*SCRIPT*/", read("popover.js"),
	).Replace(read("index.html"))
}

package theme_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// tuiLipgloss is everything a tui package may name from lipgloss: measurement,
// the Style type theme hands out, and layout. Nothing here constructs an ink.
var tuiLipgloss = map[string]bool{
	"Width": true, "Height": true, "Size": true, "Style": true,
	"NewCanvas": true, "Canvas": true, "NewLayer": true, "Layer": true,
	"NewCompositor": true, "Compositor": true,
	"Place": true, "PlaceHorizontal": true, "PlaceVertical": true,
	"JoinHorizontal": true, "JoinVertical": true,
	"Position": true, "Left": true, "Right": true, "Center": true, "Top": true, "Bottom": true,
}

// unseededNames are theme's styles that no binary's seed grew: the Profile a
// command line prints with, and what builds one. A tui package draws from the
// Components theme.For hands it, so naming either is drawing in nobody's
// colours. Board and DefaultBoard are gone; they stay named so they stay gone.
// seedNames, the other half of the list, is seed_guard_test.go's.
var unseededNames = map[string]bool{
	"Profile": true, "Default": true, "DefaultAt": true, "BinaryInk": true,
	"Board": true, "DefaultBoard": true, "SeedOf": true,
}

// styleOffences is every way file, at slashed, draws outside the seeded
// components, each through the file's own import alias.
func styleOffences(fset *token.FileSet, file *ast.File, slashed string) []string {
	var offences []string
	lipglossAlias, themeAlias := "", ""
	for _, imp := range file.Imports {
		p, _ := strconv.Unquote(imp.Path.Value)
		name := ""
		if imp.Name != nil {
			name = imp.Name.Name
		}
		switch {
		case strings.HasPrefix(p, "charm.land/lipgloss"):
			lipglossAlias = "lipgloss"
			if name != "" {
				lipglossAlias = name
			}
		case p == "github.com/morris-frank/cappy/internal/platform/theme":
			themeAlias = "theme"
			if name != "" {
				themeAlias = name
			}
		case p == "image/color":
			offences = append(offences, fset.Position(imp.Pos()).String()+
				": imports image/color; a tui package takes its inks from theme's scheme")
		}
	}
	ast.Inspect(file, func(n ast.Node) bool {
		sel, ok := n.(*ast.SelectorExpr)
		if !ok {
			return true
		}
		x, ok := sel.X.(*ast.Ident)
		switch {
		case !ok:
		case lipglossAlias != "" && x.Name == lipglossAlias && !tuiLipgloss[sel.Sel.Name]:
			offences = append(offences, fset.Position(sel.Pos()).String()+": names lipgloss."+sel.Sel.Name+
				"; a tui package takes its styles from internal/platform/theme")
		case themeAlias != "" && x.Name == themeAlias && (unseededNames[sel.Sel.Name] || seedNames[sel.Sel.Name]):
			offences = append(offences, fset.Position(sel.Pos()).String()+": names theme."+sel.Sel.Name+
				"; a tui package draws from the components theme.For seeds for its binary")
		}
		return true
	})
	return offences
}

// TestNoTUIPackageConstructsAStyle is the guard on theme being where every
// style comes from. Every tui package imports lipgloss, for Width and the
// compositor, so depguard — which sees imports and not calls — cannot deny it
// without denying layout too; the rule is about which identifiers are named.
// So the net is an allowlist, checked through each file's own import alias:
// NewStyle, Color, a border, anything not measurement or layout, in any file
// under a tui directory, tests included. Beside it, theme's unseeded profile
// and seeded constructors, and image/color. A tui package
// needing an ink asks theme for it; a layout helper missing here is added here.
func TestNoTUIPackageConstructsAStyle(t *testing.T) {
	t.Parallel()
	root := filepath.Join("..", "..", "..", "internal")
	fset := token.NewFileSet()
	walked := 0
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		slashed := filepath.ToSlash(path)
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") ||
			!strings.Contains(slashed, "/tui/") || strings.Contains(slashed, "/boundaryfixture/") {
			return err
		}
		walked++
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			return err
		}
		for _, o := range styleOffences(fset, file, slashed) {
			t.Error(o)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if walked == 0 {
		t.Fatal("the guard walked no file, so it guards nothing")
	}
}

// TestTheStyleGuardFiresOnEveryRule proves each rule can fail: one violation
// per rule, each through an alias.
func TestTheStyleGuardFiresOnEveryRule(t *testing.T) {
	t.Parallel()
	const at = "../../../internal/workspace/adapter/tui/x.go"
	for name, c := range map[string]struct {
		src, path string
		want      bool
	}{
		"a lipgloss ink":        {`import lg "charm.land/lipgloss/v2"; var _ = lg.NewStyle()`, at, true},
		"lipgloss layout":       {`import "charm.land/lipgloss/v2"; var _ = lipgloss.Width("")`, at, false},
		"the unseeded Profile":  {`import th "github.com/morris-frank/cappy/internal/platform/theme"; var _ th.Profile`, at, true},
		"the retired Board":     {`import "github.com/morris-frank/cappy/internal/platform/theme"; var _ theme.Board`, at, true},
		"a literal seed":        {`import "github.com/morris-frank/cappy/internal/platform/theme"; var _ = theme.ComponentsAt(theme.LimeSeed, theme.Appearance{}, 0)`, at, true},
		"a scheme at a seed":    {`import "github.com/morris-frank/cappy/internal/platform/theme"; var s, _ = theme.SeedOf("#8EDE3D"); var _ = theme.SchemeAt(s, 0, 0)`, at, true},
		"the seeded components": {`import "github.com/morris-frank/cappy/internal/platform/theme"; var _, _ = theme.For("cappy-worker", theme.Appearance{})`, at, false},
		"an RGBA ink":           {`import "image/color"; var _ = color.RGBA{A: 0xFF}`, at, true},
	} {
		fset := token.NewFileSet()
		file, err := parser.ParseFile(fset, c.path, "package tui; "+c.src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if got := len(styleOffences(fset, file, c.path)) > 0; got != c.want {
			t.Errorf("%s: offended = %v, want %v", name, got, c.want)
		}
	}
}

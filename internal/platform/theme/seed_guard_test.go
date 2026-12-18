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

// seedNames are theme's identifiers that choose a seed. Outside theme a scheme
// is reached only through For, handed the binary, so no screen can be drawn in
// somebody else's colours.
var seedNames = map[string]bool{
	"LimeSeed": true, "Seed": true, "SchemeAt": true, "ComponentsAt": true, "BinaryBrand": true,
}

// TestNoTUIPackageNamesASeed walks every tui package and every composition
// root, tests included, through each file's own alias for theme.
func TestNoTUIPackageNamesASeed(t *testing.T) {
	t.Parallel()
	fset := token.NewFileSet()
	walked := 0
	for _, root := range []string{filepath.Join("..", "..", "..", "internal"), filepath.Join("..", "..", "..", "cmd")} {
		err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			slashed := filepath.ToSlash(path)
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.Contains(slashed, "/boundaryfixture/") ||
				(strings.Contains(slashed, "/internal/") && !strings.Contains(slashed, "/tui/")) {
				return err
			}
			walked++
			file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			alias := ""
			for _, imp := range file.Imports {
				if p, _ := strconv.Unquote(imp.Path.Value); p == "github.com/morris-frank/cappy/internal/platform/theme" {
					alias = "theme"
					if imp.Name != nil {
						alias = imp.Name.Name
					}
				}
			}
			if alias == "" {
				return nil
			}
			ast.Inspect(file, func(n ast.Node) bool {
				if sel, ok := n.(*ast.SelectorExpr); ok {
					if x, ok := sel.X.(*ast.Ident); ok && x.Name == alias && seedNames[sel.Sel.Name] {
						t.Errorf("%s: names theme.%s; a screen is seeded by theme.For and its binary",
							fset.Position(sel.Pos()), sel.Sel.Name)
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if walked == 0 {
		t.Fatal("the guard walked no file, so it guards nothing")
	}
}

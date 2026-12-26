package repocheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// realAdapters are the types and functions that reach a real system.
var realAdapters = []string{"guest.OpenSSH", "steps.System", "secret.Host", "libvirt.Dial"}

// adapterFiles may name a real adapter. Each file outside cmd/werft has the
// reason why.
var adapterFiles = map[string]string{
	"cmd/werft/main.go":             "",
	"cmd/werft/adapters.go":         "",
	"cmd/werft/cli.go":              "the type of the shell field, which main.go fills",
	"internal/pipeline/run.go":      "formats the ssh command a person runs, and runs none",
	"internal/livetest/livetest.go": "test support, which dials the real libvirt",
}

// TestRealAdaptersAreBuiltInTwoFiles fails on a host file outside
// adapterFiles that names a real adapter, and on an entry of adapterFiles
// that names none.
func TestRealAdaptersAreBuiltInTwoFiles(t *testing.T) {
	fset := token.NewFileSet()
	used := map[string]bool{}
	for _, path := range tracked(t, "cmd/*.go", "internal/*.go") {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, path), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			sel, ok := n.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			pkg, ok := sel.X.(*ast.Ident)
			if !ok || !slices.Contains(realAdapters, pkg.Name+"."+sel.Sel.Name) {
				return true
			}
			used[path] = true
			if _, allowed := adapterFiles[path]; !allowed {
				t.Errorf("%s:%d: names %s.%s; see docs/CODING.md, \"Where code goes\"", path, fset.Position(sel.Pos()).Line, pkg.Name, sel.Sel.Name)
			}
			return true
		})
	}
	for path := range adapterFiles {
		if !used[path] {
			t.Errorf("%s names no real adapter; remove it from adapterFiles", path)
		}
	}
}

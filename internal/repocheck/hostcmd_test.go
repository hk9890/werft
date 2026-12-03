package repocheck

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestHostCodeRunsNoVirshOrSudo fails on an exec.Command or
// exec.CommandContext in host code whose program is a string literal that
// names virsh or sudo, also by its path: werft reaches libvirt only through
// virt.Hypervisor, and runs unprivileged.
func TestHostCodeRunsNoVirshOrSudo(t *testing.T) {
	fset := token.NewFileSet()
	for _, path := range tracked(t, "cmd/*.go", "internal/*.go") {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(root, path), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(f, func(n ast.Node) bool {
			if name, pos, ok := execName(n); ok && (filepath.Base(name) == "virsh" || filepath.Base(name) == "sudo") {
				t.Errorf("%s:%d: runs %s; see docs/CODING.md, \"Where code goes\" and \"Act only on test domains\"", path, fset.Position(pos).Line, name)
			}
			return true
		})
	}
}

// execName returns the program of an exec.Command or exec.CommandContext
// call when it is a string literal.
func execName(n ast.Node) (string, token.Pos, bool) {
	call, ok := n.(*ast.CallExpr)
	if !ok {
		return "", 0, false
	}
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok {
		return "", 0, false
	}
	if pkg, ok := sel.X.(*ast.Ident); !ok || pkg.Name != "exec" {
		return "", 0, false
	}
	i, ok := map[string]int{"Command": 0, "CommandContext": 1}[sel.Sel.Name]
	if !ok || len(call.Args) <= i {
		return "", 0, false
	}
	lit, ok := call.Args[i].(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", 0, false
	}
	name, err := strconv.Unquote(lit.Value)
	return name, call.Pos(), err == nil
}

package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// A newcomer's agent finds the verbs from the usage line, so the line names
// every verb main dispatches: each "case" of a switch on cmd and each
// cmd == "..." comparison in main.go, besides the version flags.
func TestTheUsageLineNamesEveryVerbMainDispatches(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	isCmd := func(e ast.Expr) bool { id, ok := e.(*ast.Ident); return ok && id.Name == "cmd" }
	lit := func(e ast.Expr) (string, bool) {
		b, ok := e.(*ast.BasicLit)
		if !ok || b.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(b.Value)
		return v, err == nil
	}
	dispatched := map[string]bool{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.SwitchStmt:
			if !isCmd(n.Tag) {
				return true
			}
			for _, c := range n.Body.List {
				for _, e := range c.(*ast.CaseClause).List {
					if v, ok := lit(e); ok {
						dispatched[v] = true
					}
				}
			}
		case *ast.BinaryExpr:
			if n.Op == token.EQL && isCmd(n.X) {
				if v, ok := lit(n.Y); ok {
					dispatched[v] = true
				}
			}
		}
		return true
	})
	if len(dispatched) < 40 {
		t.Fatalf("found only %d dispatched verbs; the parse missed the dispatch", len(dispatched))
	}
	for v := range dispatched {
		if strings.HasPrefix(v, "-") || v == "linear" || v == "directory" { // version flags; the first word of a two-word verb
			continue
		}
		if !slices.Contains(verbs, v) {
			t.Errorf("main dispatches %q but the usage line does not name it", v)
		}
	}
	out, _ := exec.Command("go", "run", ".").CombinedOutput()
	for _, v := range verbs {
		if !strings.Contains(string(out), v) {
			t.Errorf("usage line lacks %q: %s", v, out)
		}
	}
}

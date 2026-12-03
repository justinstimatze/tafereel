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

// An agent asking one verb for help reads that verb's flags, not all of
// them: claim -h names -scope and -ttl and leaves out derive's -gaps and
// linear import's -team.
func TestVerbHelpListsOnlyTheFlagsThatVerbReads(t *testing.T) {
	bin := t.TempDir() + "/tafereel"
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	out, err := exec.Command(bin, "claim", "-h").CombinedOutput()
	if err != nil {
		t.Fatalf("claim -h: %v\n%s", err, out)
	}
	help := string(out)
	for _, want := range []string{"usage: tafereel claim", "-scope", "-ttl", "-task", "every verb also takes -repo"} {
		if !strings.Contains(help, want) {
			t.Errorf("claim -h lacks %q:\n%s", want, help)
		}
	}
	for _, not := range []string{"-gaps", "-team", "-roots string"} {
		if strings.Contains(help, not) {
			t.Errorf("claim -h lists %q, which claim never reads:\n%s", not, help)
		}
	}
}

// Help picks a verb's flags by the verbs each usage names, so every flag a
// dispatch case reads must name one of that case's verbs, or be one of the
// common flags; a flag that drifts out of its verb's help turns this red.
// A case shared by several verbs ("claim", "next", "renew") is checked as a
// whole: a flag only one of them reads passes if it names any of them.
func TestEveryFlagADispatchCaseReadsNamesOneOfItsVerbs(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "main.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var str func(e ast.Expr) string
	str = func(e ast.Expr) string {
		switch e := e.(type) {
		case *ast.BasicLit:
			if v, err := strconv.Unquote(e.Value); err == nil {
				return v
			}
		case *ast.BinaryExpr:
			return str(e.X) + str(e.Y)
		}
		return ""
	}
	fsCall := func(e ast.Expr) (*ast.CallExpr, bool) {
		c, ok := e.(*ast.CallExpr)
		if !ok {
			return nil, false
		}
		s, ok := c.Fun.(*ast.SelectorExpr)
		if !ok {
			return nil, false
		}
		id, ok := s.X.(*ast.Ident)
		return c, ok && id.Name == "fs" && s.Sel.Name != "Parse" && len(c.Args) >= 3
	}
	ptr, val, usage := map[string]string{}, map[string]string{}, map[string]string{}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt: // x := fs.String("name", def, "usage")
			if len(n.Lhs) == 1 && len(n.Rhs) == 1 {
				if c, ok := fsCall(n.Rhs[0]); ok {
					if id, ok := n.Lhs[0].(*ast.Ident); ok {
						ptr[id.Name] = str(c.Args[0])
						usage[str(c.Args[0])] = str(c.Args[len(c.Args)-1])
					}
				}
			}
		case *ast.ExprStmt: // fs.Var(&v, "name", "usage"), fs.BoolVar(&v, "name", def, "usage")
			if c, ok := fsCall(n.X); ok {
				if u, ok := c.Args[0].(*ast.UnaryExpr); ok && u.Op == token.AND {
					if id, ok := u.X.(*ast.Ident); ok {
						val[id.Name] = str(c.Args[1])
						usage[str(c.Args[1])] = str(c.Args[len(c.Args)-1])
					}
				}
			}
		}
		return true
	})
	if len(usage) < 90 {
		t.Fatalf("found only %d flags; the parse missed the flag set", len(usage))
	}
	checked := 0
	ast.Inspect(f, func(n ast.Node) bool {
		sw, ok := n.(*ast.SwitchStmt)
		if !ok {
			return true
		}
		if id, ok := sw.Tag.(*ast.Ident); !ok || id.Name != "cmd" {
			return true
		}
		for _, s := range sw.Body.List {
			c := s.(*ast.CaseClause)
			var vs []string
			for _, e := range c.List {
				vs = append(vs, str(e))
			}
			read := map[string]bool{}
			for _, st := range c.Body {
				ast.Inspect(st, func(n ast.Node) bool {
					if s, ok := n.(*ast.StarExpr); ok {
						if id, ok := s.X.(*ast.Ident); ok && ptr[id.Name] != "" {
							read[ptr[id.Name]] = true
						}
					}
					if id, ok := n.(*ast.Ident); ok && val[id.Name] != "" {
						read[val[id.Name]] = true
					}
					return true
				})
			}
			for name := range read {
				if slices.Contains(commonFlags, name) {
					continue
				}
				checked++
				if !slices.ContainsFunc(vs, func(v string) bool { return serves(usage[name], v) }) {
					t.Errorf("%v reads -%s, whose usage names none of them, so their help leaves it out: %q", vs, name, usage[name])
				}
			}
		}
		return true
	})
	if checked < 60 {
		t.Fatalf("checked only %d flag reads; the walk missed the dispatch", checked)
	}
}

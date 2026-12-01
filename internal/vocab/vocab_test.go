package vocab

import (
	"go/ast"
	"go/parser"
	"go/token"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Every Event* constant is in EventKinds, once: a kind left out would be
// refused by `comebye log --kind`.
func TestEventKindsComplete(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), "vocab.go", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, sp := range g.Specs {
			vs := sp.(*ast.ValueSpec)
			for i, name := range vs.Names {
				if !strings.HasPrefix(name.Name, "Event") {
					continue
				}
				v, _ := strconv.Unquote(vs.Values[i].(*ast.BasicLit).Value)
				if !slices.Contains(EventKinds, v) {
					t.Errorf("%s (%q) is not in EventKinds", name.Name, v)
				}
				n++
			}
		}
	}
	if n != len(EventKinds) {
		t.Errorf("%d Event constants, %d EventKinds", n, len(EventKinds))
	}
}

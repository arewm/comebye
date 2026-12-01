package server

import (
	"go/ast"
	"go/parser"
	gotoken "go/token"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/jhjaggars/comebye/internal/vocab"
)

// Every event the hub logs has a kind from vocab.EventKinds (the list
// `comebye log --kind` checks against): each logEvent and queueLine call
// names an ev* constant, never a string of its own, and every ev* constant
// is one of vocab's.
func TestEventKindsFromVocab(t *testing.T) {
	fset := gotoken.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi os.FileInfo) bool { return !strings.HasSuffix(fi.Name(), "_test.go") }, 0)
	if err != nil {
		t.Fatal(err)
	}
	evConsts := map[string]bool{}
	calls := 0
	for _, p := range pkgs {
		for _, f := range p.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.ValueSpec:
					for i, name := range n.Names {
						if !strings.HasPrefix(name.Name, "ev") || len(name.Name) < 3 || name.Name[2] < 'A' || name.Name[2] > 'Z' || i >= len(n.Values) {
							continue
						}
						evConsts[name.Name] = true
						if sel, ok := n.Values[i].(*ast.SelectorExpr); !ok || sel.X.(*ast.Ident).Name != "vocab" {
							t.Errorf("%s: %s is not a vocab.Event* constant", fset.Position(name.Pos()), name.Name)
						}
					}
				case *ast.CallExpr:
					sel, ok := n.Fun.(*ast.SelectorExpr)
					if !ok || (sel.Sel.Name != "logEvent" && sel.Sel.Name != "queueLine") || len(n.Args) == 0 {
						return true
					}
					calls++
					id, ok := n.Args[0].(*ast.Ident)
					if !ok {
						t.Errorf("%s: %s's kind is not an ev* constant (add it to package vocab)", fset.Position(n.Pos()), sel.Sel.Name)
					} else if !strings.HasPrefix(id.Name, "ev") && id.Name != "kind" { // kind: routineLine's, evLanded (TestRoutineLineClassification)
						t.Errorf("%s: %s's kind %s is not an ev* constant", fset.Position(n.Pos()), sel.Sel.Name, id.Name)
					}
				}
				return true
			})
		}
	}
	if calls < 10 || len(evConsts) != len(vocab.EventKinds) {
		t.Errorf("%d calls, %d ev* constants, %d vocab.EventKinds: want every vocab kind as an ev* constant", calls, len(evConsts), len(vocab.EventKinds))
	}
}

// The kinds that take a model are vocab's, which `models --kind` checks.
func TestModelKindsFromVocab(t *testing.T) {
	if len(modelFlag) != len(vocab.ModelKinds) {
		t.Errorf("modelFlag has %d kinds, vocab.ModelKinds %d", len(modelFlag), len(vocab.ModelKinds))
	}
	for _, k := range vocab.ModelKinds {
		if _, ok := modelFlag[k]; !ok {
			t.Errorf("vocab.ModelKinds names %s, which modelFlag does not", k)
		}
	}
}

// The hub's review note kinds are vocab's, which `todo verdict --note-kind`
// checks against.
func TestReviewKindsFromVocab(t *testing.T) {
	var keys []string
	for k := range reviewKinds {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	if want := slices.Sorted(slices.Values(vocab.ReviewNoteKinds)); !slices.Equal(keys, want) {
		t.Errorf("reviewKinds %v, vocab.ReviewNoteKinds %v", keys, want)
	}
}

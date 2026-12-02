package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
)

// docLookupMethods are the inputdoc.Document knob readers
// TestDaemonOnlyKnobs_MatchesDocLookupSites matches on any receiver.
var docLookupMethods = map[string]bool{
	"Resolve":         true,
	"ResolveOptional": true,
	"Lookup":          true,
}

// TestDaemonOnlyKnobs_MatchesDocLookupSites pins the schema's launcherIgnores
// set (inputdoc.IsDaemonOnly) to the keys the daemon still reads through
// inputdoc.Document's ambient-wins Lookup path: a knob added via doc.Resolve
// without being in that set, or moved to childKnob but left in it, would make
// warnStrippedChildEnv's wording lie.
func TestDaemonOnlyKnobs_MatchesDocLookupSites(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]bool)
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || !docLookupMethods[sel.Sel.Name] {
				return true
			}
			if lit, ok := call.Args[0].(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if key, err := strconv.Unquote(lit.Value); err == nil {
					got[key] = true
				}
			}
			return true
		})
	}
	if len(got) == 0 {
		t.Fatal("scan found no doc.Resolve/ResolveOptional/Lookup sites — a rename likely broke the walk")
	}
	for k := range got {
		if !inputdoc.IsDaemonOnly(k) {
			t.Errorf("%s is read via doc.Resolve/ResolveOptional/Lookup but not in the daemon-only set (inputdoc.IsDaemonOnly)", k)
		}
	}
	for _, k := range inputdoc.DaemonOnlyKnobs() {
		if !got[k] {
			t.Errorf("the daemon-only set (inputdoc.IsDaemonOnly) lists %s, but no doc.Resolve/ResolveOptional/Lookup site reads it", k)
		}
	}
}

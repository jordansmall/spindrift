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

// butlerKnobLiterals returns the string literals in src that name a BUTLER_*
// knob of the env schema. A BUTLER_-prefixed string that is no schema knob is
// not a knob name and passes.
func butlerKnobLiterals(fset *token.FileSet, filename string, src any) ([]string, error) {
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		return nil, err
	}
	var found []string
	ast.Inspect(file, func(n ast.Node) bool {
		lit, ok := n.(*ast.BasicLit)
		if !ok || lit.Kind != token.STRING {
			return true
		}
		s, err := strconv.Unquote(lit.Value)
		if err != nil || !strings.HasPrefix(s, "BUTLER_") {
			return true
		}
		if _, isKnob := inputdoc.SchemaFlag(s); isKnob {
			found = append(found, fset.Position(lit.Pos()).String()+": "+lit.Value)
		}
		return true
	})
	return found, nil
}

// TestDaemon_NamesNoButlerKnobLiteral pins the Daemon's enablement gate and
// demand code to the dispatchkind row's knob names: a BUTLER_* knob name as a
// string literal in non-test source means a kind's knob is named here instead
// of read from the row.
func TestDaemon_NamesNoButlerKnobLiteral(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		found, err := butlerKnobLiterals(fset, f, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, lit := range found {
			t.Errorf("%s names a Butler knob; read it from the kind row's Knobs", lit)
		}
	}
}

// TestButlerKnobLiterals_Scanner proves the guard can fail: each rejected
// snippet must be flagged and each accepted one must pass.
func TestButlerKnobLiterals_Scanner(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want int
	}{
		{"rejects a plain literal", `package p; var x = "BUTLER_CHORES"`, 1},
		{"rejects a raw literal", "package p; var x = `BUTLER_EVERY`", 1},
		{"rejects a literal in a call", `package p; func f() { g("BUTLER_MAX_PATCHES_PER_DAY") }`, 1},
		{"counts each literal", `package p; var x, y = "BUTLER_CHORES", "BUTLER_EVERY"`, 2},
		{"accepts a non-knob BUTLER_ literal", `package p; var x = "BUTLER_NOT_A_KNOB"`, 0},
		{"accepts a non-BUTLER literal", `package p; var x = "MAX_PARALLEL"`, 0},
		{"accepts a knob inside a longer string", `package p; var x = "set BUTLER_CHORES first"`, 0},
		{"accepts a comment", "package p\n// BUTLER_CHORES enables a Chore\nvar x = 1", 0},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := butlerKnobLiterals(token.NewFileSet(), "src.go", tt.src)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != tt.want {
				t.Errorf("flagged %v, want %d", got, tt.want)
			}
		})
	}
}

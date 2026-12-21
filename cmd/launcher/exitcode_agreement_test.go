package main

import (
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/waves"
)

// dispatchProducers gives, per dispatch exit code, the launcher-side result
// that must produce it. A new exitcode.DispatchTable row fails
// TestDispatchExitCodes_AgreeWithTable until it gets an entry here.
var dispatchProducers = map[exitcode.Dispatch]func() int{
	exitcode.Dispatched:       func() int { return exitCodeFor(nil) },
	exitcode.Failed:           func() int { return exitCodeFor(errors.New("boom")) },
	exitcode.QueueEmpty:       func() int { return exitCodeFor(fmt.Errorf("drain: %w", errQueueEmpty)) },
	exitcode.NoneDispatchable: func() int { return exitCodeFor(fmt.Errorf("drain: %w", waves.ErrOpenNoneDispatchable)) },
	exitcode.ImageStale:       func() int { return exitCodeFor(fmt.Errorf("drain: %w", waves.ErrImageStale)) },
	exitcode.HostTainted:      func() int { return exitCodeFor(fmt.Errorf("drain: %w", errImageHostTainted)) },
	exitcode.ConfigInvalid: func() int {
		return bootstrapExitCode(fmt.Errorf("%w: %w", errConfigInvalid, errors.New("REPO_SLUG is required")))
	},
	exitcode.SignalledStop: func() int { return exitCodeFor(fmt.Errorf("drain: %w", waves.ErrSignalledStop)) },
	exitcode.BoxAbsent:     func() int { return bootstrapExitCode(fmt.Errorf("--no-build: %w", errBoxAbsent)) },
}

// haltClassFor is the daemon halt class each exitcode.Halt must surface as.
var haltClassFor = map[exitcode.Halt]daemon.HaltClass{
	exitcode.NoHalt:            daemon.HaltNone,
	exitcode.HaltHostTainted:   daemon.HaltChildHostTainted,
	exitcode.HaltConfigInvalid: daemon.HaltChildConfigInvalid,
	exitcode.HaltSignalled:     daemon.HaltChildSignalled,
}

// The launcher's error-to-exit mappers and the daemon's Interpret must agree
// on every row of exitcode.DispatchTable.
func TestDispatchExitCodes_AgreeWithTable(t *testing.T) {
	for _, row := range exitcode.DispatchTable {
		t.Run(row.Name, func(t *testing.T) {
			produce, ok := dispatchProducers[row.Code]
			if !ok {
				t.Fatalf("no launcher-side producer for %s; add one to dispatchProducers", row.Name)
			}
			code := produce()
			if code != int(row.Code) {
				t.Fatalf("launcher mapping for %s = %d, want %d", row.Name, code, row.Code)
			}

			for _, stopClosed := range []bool{true, false} {
				outcome, action, halt := daemon.Interpret(code, stopClosed)
				wantAction, wantHalt := row.Verdict(stopClosed)
				if outcome != row.Outcome || action != wantAction {
					t.Errorf("Interpret(%d, %v) = (%q, %v), want (%q, %v)", code, stopClosed, outcome, action, row.Outcome, wantAction)
				}
				if want := haltClassFor[wantHalt]; halt != want {
					t.Errorf("Interpret(%d, %v) halt = %v, want %v (row halt %v)", code, stopClosed, halt, want, wantHalt)
				}
			}
		})
	}
}

// doctorProducers gives, per doctor exit code, the (configErr, runErr) pair
// that must produce it.
var doctorProducers = map[exitcode.Doctor]struct{ configErr, runErr error }{
	exitcode.DoctorHealthy:               {nil, nil},
	exitcode.DoctorUnclassified:          {nil, errors.New("boom")},
	exitcode.DoctorConfigInvalid:         {errors.New("bad config"), nil},
	exitcode.DoctorConnectivity:          {nil, fmt.Errorf("%w: boom", doctor.ErrConnectivity)},
	exitcode.DoctorRequiredLabelsMissing: {nil, fmt.Errorf("%w: boom", doctor.ErrRequiredLabelsMissing)},
}

// doctorExitCodeFor and the daemon's ClassifyPreflight must agree on every row
// of exitcode.DoctorTable.
func TestDoctorExitCodes_AgreeWithTable(t *testing.T) {
	for _, row := range exitcode.DoctorTable {
		t.Run(row.Name, func(t *testing.T) {
			p, ok := doctorProducers[row.Code]
			if !ok {
				t.Fatalf("no launcher-side producer for %s; add one to doctorProducers", row.Name)
			}
			code := doctorExitCodeFor(p.configErr, p.runErr)
			if code != int(row.Code) {
				t.Fatalf("doctorExitCodeFor for %s = %d, want %d", row.Name, code, row.Code)
			}
			v := daemon.ClassifyPreflight(code)
			if v.Outcome != row.Outcome || v.Healthy != row.Healthy || v.Detail != row.Detail || v.Remedy != row.Remedy {
				t.Errorf("ClassifyPreflight(%d) = %+v, want row %+v", code, v, row)
			}
		})
	}
}

// exitRow is one exit-code table row in the shape both the Go tables and
// docs/reference.md are projected into.
type exitRow struct {
	code                 int
	constant, eventLabel string
}

// rowsOf turns a Go exit-code table into exitRows.
func rowsOf[R any](table []R, f func(R) exitRow) func() []exitRow {
	return func() []exitRow {
		var rows []exitRow
		for _, r := range table {
			rows = append(rows, f(r))
		}
		return rows
	}
}

// exitTableDocs registers every exit-code table by its Go var name: the
// docs heading that introduces it and its rows projected from the Go table.
var exitTableDocs = map[string]struct {
	heading string
	rows    func() []exitRow
}{
	"DispatchTable": {"## Dispatch exit codes", rowsOf(exitcode.DispatchTable, func(r exitcode.DispatchRow) exitRow {
		return exitRow{int(r.Code), "exitcode." + r.Name, r.Outcome}
	})},
	"DoctorTable": {"### `spindrift doctor` exit codes", rowsOf(exitcode.DoctorTable, func(r exitcode.DoctorRow) exitRow {
		return exitRow{int(r.Code), "exitcode." + r.Name, r.Outcome}
	})},
	"DemandTable": {"### `spindrift demand` exit codes", rowsOf(exitcode.DemandTable, func(r exitcode.DemandRow) exitRow {
		return exitRow{int(r.Code), "exitcode." + r.Name, r.Outcome}
	})},
}

// headingLevel is the number of leading `#` of a markdown heading line.
func headingLevel(line string) int {
	return len(line) - len(strings.TrimLeft(line, "#"))
}

// parseExitTable reads the `| exit | constant | event label | meaning |` rows
// from heading to the next heading of the same or higher level; deeper
// subheadings and `#` lines inside fenced blocks do not end the section.
// Numeric codes overlap between the dispatch and doctor tables, so a table is
// only ever read within its own section, and only its first pipe table: the
// table ends at the first non-`|` line after its header. Any row of that
// table other than the header and separator that does not parse is an error,
// never skipped.
func parseExitTable(doc, heading string) ([]exitRow, error) {
	level := headingLevel(heading)
	var rows []exitRow
	in, fenced, started := false, false, false
	for n, line := range strings.Split(doc, "\n") {
		if strings.HasPrefix(line, "```") {
			fenced = !fenced
			continue
		}
		if fenced {
			continue
		}
		switch {
		case line == heading:
			in = true
			continue
		case in && strings.HasPrefix(line, "#") && headingLevel(line) <= level:
			return rows, nil
		case !in:
			continue
		case !strings.HasPrefix(line, "|"):
			if started {
				return rows, nil // the exit table ended; later pipe tables are not ours
			}
			continue
		}
		started = true
		cells := strings.Split(strings.Trim(line, "| "), "|")
		cell := func(i int) string { return strings.Trim(strings.TrimSpace(cells[i]), "`") }
		if len(cells) < 3 {
			return nil, fmt.Errorf("line %d: %q has fewer than 3 cells", n+1, line)
		}
		if first := cell(0); first == "exit" || first != "" && strings.Trim(first, "-: ") == "" {
			continue // header and separator rows
		}
		code, err := strconv.Atoi(strings.TrimSpace(cells[0]))
		if err != nil {
			return nil, fmt.Errorf("line %d: exit cell %q is not a bare integer", n+1, strings.TrimSpace(cells[0]))
		}
		rows = append(rows, exitRow{code: code, constant: cell(1), eventLabel: cell(2)})
	}
	if !in {
		return nil, fmt.Errorf("no %q heading", heading)
	}
	return rows, nil
}

// Rows under a deeper subheading or after a fenced `# comment` still belong
// to the section, so a bad row there must be reported; a bad row after a
// same-or-higher-level heading is outside the section and must not be.
func TestParseExitTable_RejectsMalformedDocs(t *testing.T) {
	for name, tc := range map[string]struct {
		doc     string
		wantErr string // substring; empty means the doc must parse
	}{
		"fewer than 3 cells":              {"## T\n| 8 | x |\n", "fewer than 3 cells"},
		"decorated exit cell":             {"## T\n| `8` | `exitcode.X` | out | m |\n", "not a bare integer"},
		"missing heading":                 {"## Other\n| 8 | a | b |\n", `no "## T" heading`},
		"bad row under subheading":        {"## T\n### Sub\n| `8` | a | b |\n", "not a bare integer"},
		"bad row after fenced #":          {"## T\n```\n# c\n```\n| `8` | a | b |\n", "not a bare integer"},
		"bad row after same level":        {"## T\n| exit | constant | event |\n|---|---|---|\n| 8 | a | b |\n## U\n| `9` | a | b |\n", ""},
		"bad row after higher level":      {"## T\n# Top\n| `9` | a | b |\n", ""},
		"second table in section ignored": {"## T\n| exit | constant | event |\n|---|---|---|\n| 8 | a | b |\n\n| k | v | w |\n|---|---|---|\n| `x` | y | z |\n", ""},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseExitTable(tc.doc, "## T")
			switch {
			case tc.wantErr == "" && err != nil:
				t.Fatalf("parseExitTable = %v, want no error", err)
			case tc.wantErr != "" && (err == nil || !strings.Contains(err.Error(), tc.wantErr)):
				t.Fatalf("parseExitTable error = %v, want one containing %q", err, tc.wantErr)
			}
		})
	}
}

// docs/reference.md documents each exit-code table; a row added, renamed or
// reclassified in Go must change the docs in the same commit. "meaning" is
// compared through the event-label column (the row's Outcome); the docs
// meaning prose and DoctorRow.Detail are free text and not compared.
func TestExitCodeDocs_AgreeWithTables(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "docs", "reference.md"))
	if err != nil {
		t.Fatalf("read docs/reference.md: %v", err)
	}
	for table, reg := range exitTableDocs {
		t.Run(table, func(t *testing.T) {
			parsed, err := parseExitTable(string(raw), reg.heading)
			if err != nil {
				t.Fatalf("docs/reference.md: %v", err)
			}
			docRows := map[int]exitRow{}
			for _, d := range parsed {
				if _, dup := docRows[d.code]; dup {
					t.Errorf("%s: docs list exit %d twice", table, d.code)
				}
				docRows[d.code] = d
			}
			goRows := map[int]exitRow{}
			for _, g := range reg.rows() {
				goRows[g.code] = g
				d, ok := docRows[g.code]
				if !ok {
					t.Errorf("%s: exit %d (%s) is missing from docs/reference.md under %q", table, g.code, g.constant, reg.heading)
				} else if d != g {
					t.Errorf("%s: exit %d docs say %s / %s, Go says %s / %s", table, g.code, d.constant, d.eventLabel, g.constant, g.eventLabel)
				}
			}
			for code := range docRows {
				if _, ok := goRows[code]; !ok {
					t.Errorf("%s: docs list exit %d, which the Go table lacks", table, code)
				}
			}
		})
	}
}

// rowTables names the package-level vars in files that are exit-code tables:
// any var whose type is a slice or array (of values or pointers) of a struct
// with a `Code` field, whatever the var or the struct is named. Go cannot
// enumerate a package's vars at runtime, so it reads the source.
func rowTables(files []*ast.File) map[string]bool {
	type candidate struct {
		name string
		typ  ast.Expr
	}
	rowTypes := map[string]bool{}
	var vars []candidate
	for _, file := range files {
		for _, decl := range file.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok {
				continue
			}
			for _, spec := range gd.Specs {
				switch gd.Tok {
				case token.TYPE:
					ts := spec.(*ast.TypeSpec)
					st, ok := ts.Type.(*ast.StructType)
					if !ok {
						continue
					}
					for _, field := range st.Fields.List {
						for _, name := range field.Names {
							if name.Name == "Code" {
								rowTypes[ts.Name.Name] = true
							}
						}
					}
				case token.VAR:
					vs := spec.(*ast.ValueSpec)
					for i, name := range vs.Names {
						typ := vs.Type
						if typ == nil && i < len(vs.Values) {
							if lit, ok := vs.Values[i].(*ast.CompositeLit); ok {
								typ = lit.Type
							}
						}
						if typ != nil {
							vars = append(vars, candidate{name.Name, typ})
						}
					}
				}
			}
		}
	}
	tables := map[string]bool{}
	for _, v := range vars {
		arr, ok := v.typ.(*ast.ArrayType)
		if !ok {
			continue
		}
		elt := arr.Elt
		if star, ok := elt.(*ast.StarExpr); ok {
			elt = star.X
		}
		if id, ok := elt.(*ast.Ident); ok && rowTypes[id.Name] {
			tables[v.name] = true
		}
	}
	return tables
}

// rowTables is a check helper, so its detection is proven once here: each
// source declares X, which is reported only when want is set.
func TestRowTables_DetectsTables(t *testing.T) {
	for name, tc := range map[string]struct {
		src  string
		want bool // whether X is reported as a table
	}{
		"slice literal":     {"type R struct{ Code int }\nvar X = []R{}", true},
		"typed slice":       {"type R struct{ Code int }\nvar X []R", true},
		"pointer elements":  {"type R struct{ Code int }\nvar X = []*R{{}}", true},
		"array":             {"type R struct{ Code int }\nvar X = [2]R{}", true},
		"row not named Row": {"type BoxAbsentEntry struct{ Code int }\nvar X = []BoxAbsentEntry{}", true},
		"no Code field":     {"type R struct{ Num int }\nvar X = []R{}", false},
		"non-slice var":     {"type R struct{ Code int }\nvar X R", false},
	} {
		t.Run(name, func(t *testing.T) {
			file, err := parser.ParseFile(token.NewFileSet(), "x.go", "package p\n"+tc.src, 0)
			if err != nil {
				t.Fatal(err)
			}
			want := map[string]bool{}
			if tc.want {
				want["X"] = true
			}
			if got := rowTables([]*ast.File{file}); !maps.Equal(got, want) {
				t.Fatalf("rowTables = %v, want %v", got, want)
			}
		})
	}
}

// TestExitCodeTables_AllRegistered fails when the exitcode package declares a
// table that exitTableDocs does not register, or the registry names one the
// package no longer declares.
func TestExitCodeTables_AllRegistered(t *testing.T) {
	paths, err := filepath.Glob(filepath.Join("internal", "exitcode", "*.go"))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	declared := rowTables(files)
	for name := range declared {
		if _, ok := exitTableDocs[name]; !ok {
			t.Errorf("exitcode.%s has no docs: document it in docs/reference.md and register it in exitTableDocs", name)
		}
	}
	for name := range exitTableDocs {
		if !declared[name] {
			t.Errorf("exitTableDocs registers %s, which internal/exitcode no longer declares", name)
		}
	}
}

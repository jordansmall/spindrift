package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
)

const dispatchkindDir = "internal/dispatchkind"

// kindAxisConsts maps every tag axis of dispatchkind.Descriptor (each field
// of an exported, package-declared integer type) to that type's exported
// constants in dir's non-test files. A constant is typed by its spec
// (`C Keying = ...`), a conversion (`C = Keying(3)`), or an iota run
// inheriting either. Both halves are derived, so a new axis or value needs no
// edit here; an axis with no constants is an error, as the scanner would have
// nothing of that axis to look for.
func kindAxisConsts(dir string) (map[string][]string, error) {
	desc := reflect.TypeOf(dispatchkind.Descriptor{})
	axes := map[string][]string{}
	for i := 0; i < desc.NumField(); i++ {
		ft := desc.Field(i).Type
		if k := ft.Kind(); k >= reflect.Int && k <= reflect.Uint64 && ft.PkgPath() == desc.PkgPath() && ast.IsExported(ft.Name()) {
			axes[ft.Name()] = nil
		}
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	fset := token.NewFileSet()
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".go") || strings.HasSuffix(e.Name(), "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, e.Name()), nil, 0)
		if err != nil {
			return nil, err
		}
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			// A spec with neither type nor values repeats the previous spec's
			// type and expression, which is how an iota block is written.
			typ := ""
			for _, spec := range gd.Specs {
				vs := spec.(*ast.ValueSpec)
				if vs.Type != nil || len(vs.Values) > 0 {
					typ = specTypeName(vs)
				}
				if _, isAxis := axes[typ]; !isAxis {
					continue
				}
				for _, n := range vs.Names {
					if n.IsExported() {
						axes[typ] = append(axes[typ], n.Name)
					}
				}
			}
		}
	}
	for name, consts := range axes {
		if len(consts) == 0 {
			return nil, fmt.Errorf("tag axis %s has no exported constants in %s", name, dir)
		}
	}
	return axes, nil
}

// specTypeName is the type a constant spec declares, either explicitly or
// through a conversion value; "" when it names neither.
func specTypeName(vs *ast.ValueSpec) string {
	if id, ok := vs.Type.(*ast.Ident); ok {
		return id.Name
	}
	if vs.Type == nil && len(vs.Values) == 1 {
		if call, ok := vs.Values[0].(*ast.CallExpr); ok {
			if id, ok := call.Fun.(*ast.Ident); ok {
				return id.Name
			}
		}
	}
	return ""
}

// kindAxes is kindAxisConsts over the real package, read on first use rather
// than at package init: the seam tests re-exec this test binary as a runtime
// fake from another working directory, where dispatchkindDir does not resolve.
var kindAxes = sync.OnceValue(func() map[string][]string {
	axes, err := kindAxisConsts(dispatchkindDir)
	if err != nil {
		panic("kindaxes guard: " + err.Error())
	}
	return axes
})

func allKindAxisConsts() []string {
	var all []string
	for _, consts := range kindAxes() {
		all = append(all, consts...)
	}
	slices.Sort(all)
	return all
}

// wireCaseWhy explains a wire literal in a case clause.
const wireCaseWhy = "spells a DISPATCH_KEYING wire value -- use dispatchkind.<Const>.String(); in a switch on some other string, name the value as a const instead"

const tagWhy = "compares a descriptor tag -- switch on it in the package the tag selects, or add a method on the enum in dispatchkind"

const (
	bySettleWhy      = "looks a kind up by its settle strategy -- read the axis off the descriptor in hand or walk dispatchkind.All"
	promptPresentWhy = "tests prompt-file presence as a kind test -- read Tracker instead"
	promptAbsentWhy  = "tests prompt-file absence as a kind test -- read Tracker instead"
	findingLabelWhy  = "finding-label literal instead of the FindingLabel axis"
)

// keyingWireValues is every distinct Keying.String() across the registry, the
// DISPATCH_KEYING values a hand-spelled literal could duplicate. This and the
// sets below are lazy, and cached because the scanner asks per file, for the
// reason kindAxes is lazy.
var keyingWireValues = sync.OnceValue(func() []string {
	var wire []string
	for _, d := range dispatchkind.All {
		if w := d.Keying.String(); !slices.Contains(wire, w) {
			wire = append(wire, w)
		}
	}
	return wire
})

var axisConstSet = sync.OnceValue(func() map[string]bool {
	set := map[string]bool{}
	for _, c := range allKindAxisConsts() {
		set[c] = true
	}
	return set
})

var findingLabelSet = sync.OnceValue(func() map[string]bool {
	set := map[string]bool{}
	for _, d := range dispatchkind.All {
		if d.FindingLabel != "" {
			set[d.FindingLabel] = true
		}
	}
	return set
})

// kindNameWhy explains the kind-name rule's finding; Default is not a registered kind var.
const kindNameWhy = "names one kind -- read the axis from the descriptor in hand, walk dispatchkind.All, or use dispatchkind.Default for an unset kind; only an entry point selecting its own verb's kind, or a listed work-kind fact, may name it"

func kindVarName(rowName string) string {
	return strings.ToUpper(rowName[:1]) + rowName[1:]
}

const settleDir = "internal/settle/"

// TestKindAxesGuard walks the launcher module tree and fails on any use
// scanKindAxisUses flags (descriptor-tag comparisons, hand-spelled wire values,
// kind names outside the exemptions, and the like), and on an exemption whose
// declaration no longer names a kind.
func TestKindAxesGuard(t *testing.T) {
	scanned := map[string]bool{}
	settleFiles := 0
	err := walkOwnSource(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			name := d.Name()
			if path != "." && (name == "dispatchkind" || name == "testdata" || strings.HasPrefix(name, ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		raw, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		slash := filepath.ToSlash(path)
		scanned[slash] = true
		if strings.Contains(slash, settleDir) {
			settleFiles++
		}
		for _, h := range scanKindAxisUses(t, slash, raw) {
			t.Errorf("%s: %s", h.Pos, h.Why)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk .: %v", err)
	}
	if settleFiles == 0 {
		t.Fatalf("no .go files under %s: the finding-label guard is matching the wrong path", settleDir)
	}
	for _, e := range kindNameExemptions {
		if !scanned[e.file] {
			t.Errorf("exemption %s %s: file not scanned (%s)", e.file, e.decl, e.reason)
			continue
		}
		f, err := parser.ParseFile(token.NewFileSet(), filepath.FromSlash(e.file), nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		// An exemption whose declaration is gone, or no longer names a kind,
		// would otherwise linger and waive a future use.
		if !slices.ContainsFunc(topLevelUnits(f), func(u ast.Node) bool { return declName(u) == e.decl && namesAKind(u) }) {
			t.Errorf("stale exemption: %s has no declaration %s naming a kind (%s)", e.file, e.decl, e.reason)
		}
	}
}

// TestKindAxesCoverEveryTag pins that the reflection finds each tag axis the
// guard exists for; a descriptor field it dropped would leave the scanner
// nothing of that axis to look for.
func TestKindAxesCoverEveryTag(t *testing.T) {
	for _, want := range []string{"Keying", "LabelFamily", "Settle", "PromptContract", "Tracker", "DaemonPriority", "Enablement", "DemandSource"} {
		if len(kindAxes()[want]) == 0 {
			t.Errorf("axis %s missing from the derived axes %v: the reflection dropped it", want, kindAxes())
		}
	}
}

// TestKindAxisConstsSpellings plants each real axis in a temp package, in turn
// as a typed iota block, as conversions, and as a conversion-headed iota run,
// and expects every name back.
func TestKindAxisConstsSpellings(t *testing.T) {
	var src strings.Builder
	src.WriteString("package x\n")
	want := map[string][]string{}
	// Sorted, so each axis gets the same spelling on every run.
	for i, axis := range slices.Sorted(maps.Keys(kindAxes())) {
		a, b := fmt.Sprintf("A%d", i), fmt.Sprintf("B%d", i)
		switch i % 3 {
		case 0:
			fmt.Fprintf(&src, "const (\n\t%s %s = iota\n\t%s\n)\n", a, axis, b)
		case 1:
			fmt.Fprintf(&src, "const %s = %s(1)\nconst %s = %s(2)\n", a, axis, b, axis)
		default:
			fmt.Fprintf(&src, "const (\n\t%s = %s(iota)\n\t%s\n)\n", a, axis, b)
		}
		want[axis] = []string{a, b}
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "x.go"), []byte(src.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := kindAxisConsts(dir)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("kindAxisConsts = %v, want %v", got, want)
	}
}

func TestKindAxisConstsRejectsEmptyAxis(t *testing.T) {
	if _, err := kindAxisConsts(t.TempDir()); err == nil {
		t.Fatal("an empty package yielded axes with no constants without error")
	}
}

// TestKindVarNamesAreDeclared pins the name derivation the kind-name rule
// rests on: each registered kind's derived var name must be declared in
// kinds_gen.go, and Default must stay out of the kind var set.
func TestKindVarNamesAreDeclared(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join(dispatchkindDir, "kinds_gen.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	declared := map[string]bool{}
	for _, decl := range f.Decls {
		if gd, ok := decl.(*ast.GenDecl); ok && gd.Tok == token.VAR {
			for _, spec := range gd.Specs {
				for _, n := range spec.(*ast.ValueSpec).Names {
					declared[n.Name] = true
				}
			}
		}
	}
	for _, d := range dispatchkind.All {
		if name := kindVarName(d.Name); !declared[name] {
			t.Errorf("kind %q: derived var %s is not declared in kinds_gen.go", d.Name, name)
		}
	}
	if kindVarSet()["Default"] {
		t.Error("kind var set must not include Default")
	}
}

// kindAxisScanCase is one snippet for TestKindAxisScanner: src when set, else
// body wrapped in func fn of package x. want lists the whys scanKindAxisUses
// must report in source order; empty means the snippet is accepted.
type kindAxisScanCase struct {
	name, file, fn, body, src string
	want                      []string
}

func kindAxisScanCases(t *testing.T) []kindAxisScanCase {
	const (
		tuningFile = "internal/tuning/tuning.go"
		recordFile = "internal/dispatchrecord/dispatchrecord.go"
	)
	var cases []kindAxisScanCase
	// A blank file or fn means internal/x/x.go and func f.
	body := func(name, file, fn, code string, want ...string) {
		cases = append(cases, kindAxisScanCase{name: name, file: file, fn: fn, body: code, want: want})
	}
	full := func(name, file, src string, want ...string) {
		cases = append(cases, kindAxisScanCase{name: name, file: file, src: src, want: want})
	}
	tag, kindName, wireCase := []string{tagWhy}, []string{kindNameWhy}, []string{wireCaseWhy}

	// Spellings a line-by-line match misses.
	body("tag split across lines", "", "", "if d.Keying ==\n\t\tdispatchkind.ByChore {\n}", tag...)
	body("tag parenthesised", "", "", "if d.Keying == (dispatchkind.ByChore) {\n}", tag...)
	body("tag converted", "", "", "if int(dispatchkind.ByChore) == x {\n}", tag...)
	body("wire value copied to a local", "", "", "w := os.Getenv(\"DISPATCH_KEYING\")\nif w == \"chore\" {\n}", tag...)
	body("wire local from a comma-ok lookup", "", "", "w, ok := os.LookupEnv(\"DISPATCH_KEYING\")\nif ok && w == \"issue\" {\n}", tag...)
	body("wire local from var", "", "", "var w = getenv(\"DISPATCH_KEYING\")\nif \"issue\" != w {\n}", tag...)
	body("wire local assigned later", "", "", "var w string\nw = env[\"DISPATCH_KEYING\"]\nif w != x {\n}", tag...)
	body("wire local compared before its assignment", "", "", "g := func() bool { return w == x }\nw := getenv(\"DISPATCH_KEYING\")\n_ = g", tag...)
	body("wire local from a comma-ok read", "", "", "w, ok := env[\"DISPATCH_KEYING\"]\n_ = ok\nif w == x {\n}", tag...)
	body("wire getter wrapper", "", "", "if stubGetenv(\"DISPATCH_KEYING\") == x {\n}", tag...)
	body("bare DispatchKeying identifier", "", "", "if DispatchKeying == x {\n}", tag...)
	body("wire read parenthesised", "", "", "if (os.Getenv(\"DISPATCH_KEYING\")) == x {\n}", tag...)
	body("wire local compared to empty", "", "", "w := os.Getenv(\"DISPATCH_KEYING\")\nif w == \"\" {\n}")
	body("local from another env var", "", "", "w := os.Getenv(\"OTHER\")\nif w == \"chore\" {\n}")
	full("wire local does not cross functions", "", "package x\n\nfunc a() { w := getenv(\"DISPATCH_KEYING\"); _ = w }\n\nfunc b() bool { return w == x }\n")
	full("wire local in a package-level func literal", "", "package x\n\nvar h = func() bool { w := os.Getenv(\"DISPATCH_KEYING\"); return w == x }\n", tag...)
	full("wire local in a verbHandlers entry", "main.go", "package main\n\nvar verbHandlers = map[string]verbHandler{\n\t\"x\": func() int {\n\t\tw := os.Getenv(\"DISPATCH_KEYING\")\n\t\tif w == \"chore\" {\n\t\t}\n\t\treturn 0\n\t},\n}\n", tag...)

	// Membership calls take the same operands as ==, as in the backend-name guard.
	for _, b := range []string{
		"_ = slices.Contains([]string{\"chore\", \"issue\"}, os.Getenv(\"DISPATCH_KEYING\"))",
		"_ = slices.Contains(keys, dispatchkind.ByChore)",
		"_ = slices.Index([]string{\"a\", \"chore\"}, r.env.DispatchKeying)",
		"_ = slices.Index([]dispatchkind.Keying{dispatchkind.ByIssue}, k)",
		"_ = slices.Contains([]string{\"issue\"}, x)",
		"w := getenv(\"DISPATCH_KEYING\")\n_ = slices.Contains(names, w)",
	} {
		body("membership: "+b, "", "", b, tag...)
	}
	body("membership over unrelated values", "", "", "_ = slices.Contains(names, x)\n_ = slices.Index([]string{\"a\", \"b\"}, y)")
	body("membership on another package", "", "", "_ = other.Contains(keys, os.Getenv(\"DISPATCH_KEYING\"))")

	// Axis constants against anything, on either side.
	for _, b := range []string{
		"if c.kind().Settle == dispatchkind.SettleVerdict {\n}",
		"if dispatchkind.SettleVerdict == c.kind().Settle {\n}",
		"if d.Settle != dispatchkind.SettleMerge {\n}",
		"if d.Labels == dispatchkind.LabelsResearch {\n}",
		"if dispatchkind.LabelsNone != d.Labels {\n}",
		"_ = T{ResearchDispatch: c.kind().Tracker == dispatchkind.TrackerResearch}",
		"if t == dispatchkind.TrackerResearch {\n}",
		"if kindPriority(k) == dispatchkind.PriorityReserved {\n}",
		"if d.Enablement != dispatchkind.EnabledByOutboxRelay {\n}",
		"if d.Contract == dispatchkind.ContractLanding {\n}",
		"return ok && d.Keying == dispatchkind.ByChore",
		"if dispatchkind.ByIssue != d.Keying {\n}",
	} {
		body("tag: "+b, "", "", b, tag...)
	}
	body("tag twice in one literal", "", "", "_ = T{reported: src == dispatchkind.DemandChildReported && probe[k] == 0, upperBound: src == dispatchkind.DemandHostOutbox}", tagWhy, tagWhy)

	// The DISPATCH_KEYING wire value, however it is read.
	for _, b := range []string{
		"if r.env.DispatchKeying == dispatchkind.ByChore.String() {\n}",
		"if dispatchkind.ByChore.String() != r.env.DispatchKeying {\n}",
		"if getenv(\"DISPATCH_KEYING\") == \"chore\" {\n}",
		"if os.Getenv(\"DISPATCH_KEYING\") != \"issue\" {\n}",
		"if \"chore\" == getenv(\"DISPATCH_KEYING\") {\n}",
		"if d.Keying.String() == \"chore\" {\n}",
		"if c.kind().Keying.String() != x {\n}",
		"if x == d.Keying.String() {\n}",
		"if x != c.kind().Keying.String() {\n}",
		"if \"issue\" != env[\"DISPATCH_KEYING\"] {\n}",
		"if env[\"DISPATCH_KEYING\"] == \"chore\" {\n}",
	} {
		body("wire: "+b, "", "", b, tag...)
	}
	for _, b := range []string{
		"switch c.kind().Settle {\n}",
		"if r.Settle == nil {\n}",
		"if d.Labels == ownFamily {\n}",
		"switch d.Keying {\ncase dispatchkind.ByChore:\n}",
		"switch d.Keying.String() {\ncase dispatchkind.ByChore.String():\n}",
		"switch kindPriority(k) {\n}",
		"switch r.env.DispatchKeying {\n}",
		"switch getenv(\"DISPATCH_KEYING\") {\n}",
		"switch env[\"DISPATCH_KEYING\"] {\n}",
		"if e.DispatchKeying != \"\" {\n}",
		"if getenv(\"DISPATCH_KEYING\") == \"\" {\n}",
		"if \"\" != env[\"DISPATCH_KEYING\"] {\n}",
		"// if d.Keying == dispatchkind.ByChore {\n// case \"chore\":",
	} {
		body("allowed: "+b, "", "", b)
	}

	// A wire literal in a case clause, whatever the switch subject.
	body("case literal", "", "", "switch x {\ncase \"chore\":\n}", wireCase...)
	body("case literals", "", "", "switch x {\ncase \"issue\", \"chore\":\n}", wireCase...)
	body("case literal parenthesised", "", "", "switch x {\ncase (\"chore\"):\n}", wireCase...)
	body("case other literal", "", "", "switch x {\ncase \"other\":\ncase jiraIssueType:\n}")

	// Naming a kind.
	for _, b := range []string{
		"x := dispatchkind.Work.FindingLabel",
		"return dispatchkind.Recover",
		"if d == dispatchkind.Butler {\n}",
		"KindWork := dispatchkind.Work.Name",
	} {
		body("kind name: "+b, "", "", b, kindName...)
	}
	full("kind alias", "internal/daemon/x.go", "package x\n\nvar KindWork = dispatchkind.Work\n", kindName...)
	full("kind alias in main", "main.go", "package main\n\nvar KindWork = dispatchkind.Work\n", kindName...)
	body("Default is not a kind name", "", "", "d := dispatchkind.Default.Name")
	body("All is not a kind name", "", "", "for _, d := range dispatchkind.All {\n}")

	// Entry points and work-kind facts: exempt by file and declaration, for the
	// kind-name rule only.
	const bootstrapCall = "lc, err := bootstrap(stdout, true, dispatchkind.Work, false)"
	const applyCall = "rc := applyDispatchKind(lc.config, dispatchkind.Research)"
	body("bootstrap outside an entry point", "internal/daemon/x.go", "f", bootstrapCall, kindName...)
	body("apply outside an entry point", "internal/daemon/x.go", "f", applyCall, kindName...)
	body("kind in another main.go function", "main.go", "other", "kind := dispatchkind.Work", kindName...)
	const verbTable = "package %s\n\nvar %s = map[string]verbHandler{\n\t\"dispatch\": func() int {\n\t\t%s\n\t\treturn 0\n\t},\n}\n"
	full("verbHandlers entry", "main.go", fmt.Sprintf(verbTable, "main", "verbHandlers", bootstrapCall))
	full("verbHandlers entry elsewhere", "internal/daemon/x.go", fmt.Sprintf(verbTable, "x", "verbHandlers", bootstrapCall), kindName...)
	full("another main.go var", "main.go", fmt.Sprintf(verbTable, "main", "otherHandlers", bootstrapCall), kindName...)
	body("cmdDispatch is not exempt", "main.go", "cmdDispatch", bootstrapCall, kindName...)
	full("verbHandlers still compares tags", "main.go", "package main\n\nvar verbHandlers = map[string]verbHandler{\n\t\"x\": func() bool { return d.Keying == dispatchkind.ByChore },\n}\n", tag...)
	body("butlerVerbHandler bootstrap", "butler.go", "butlerVerbHandler", applyCall)
	body("butlerVerbHandler in main.go", "main.go", "butlerVerbHandler", applyCall, kindName...)
	body("cmdDispatch still compares tags", "main.go", "cmdDispatch", "if d.Keying == dispatchkind.ByChore {\n}", tag...)
	body("groupRows closure", tuningFile, "groupRows", "workOnly := func(r row) bool {\n\tk, _ := dispatchkind.ByName(r.Kind)\n\treturn k == dispatchkind.Work\n}\n_ = workOnly")
	body("groupRows is exempt at function level", tuningFile, "groupRows", "kind := dispatchkind.Research")
	full("groupRows method", tuningFile, "package x\n\nfunc (t *T) groupRows() bool { return k == dispatchkind.Work }\n")
	body("groupRows still compares tags", tuningFile, "groupRows", "if d.Keying == dispatchkind.ByChore {\n}", tag...)
	body("another tuning function", tuningFile, "other", "kind := dispatchkind.Work", kindName...)
	body("groupRows in another file", recordFile, "groupRows", "if k == dispatchkind.Work {\n}", kindName...)
	body("groupRows in a package", "internal/daemon/x.go", "groupRows", "if k == dispatchkind.Work {\n}", kindName...)
	body("parseLog announced", recordFile, "parseLog", "switch {\ncase announced != \"\" && announcedDesc != dispatchkind.Work:\n}")
	body("parseLog fallback", recordFile, "parseLog", "kind = dispatchkind.Work.Name")
	body("parseLog Research", recordFile, "parseLog", "kind = dispatchkind.Research.Name")
	body("parseLog in tuning", tuningFile, "parseLog", "kind = dispatchkind.Work.Name", kindName...)
	body("another dispatchrecord function", recordFile, "other", "kind = dispatchkind.Work.Name", kindName...)

	// A kind looked up by its settle strategy.
	body("MustBySettle", "", "", "x := dispatchkind.MustBySettle(dispatchkind.SettleLedger).FindingLabel", bySettleWhy)
	body("BySettle", "", "", "d, _ := dispatchkind.BySettle(s)", bySettleWhy)
	body("BySettle on another package", "", "", "d, _ := other.BySettle(s)")

	// SelfContainedBase is a prompt-file test, a kind test in disguise; only the
	// --self-contained capability check may read its absence.
	body("prompt file present", "", "", "if d.Prompts.SelfContainedBase != \"\" {\n}", promptPresentWhy)
	body("prompt file present, flipped", "", "", "if \"\" != d.Prompts.SelfContainedBase {\n}", promptPresentWhy)
	body("prompt file absent", "", "", "if d.Prompts.SelfContainedBase == \"\" {\n}", promptAbsentWhy)
	body("prompt file absent, flipped", "", "", "if \"\" == d.Prompts.SelfContainedBase {\n}", promptAbsentWhy)
	body("prompt file absent, negated capability", "", "", "if !c.selfContained && d.Prompts.SelfContainedBase == \"\" {\n}", promptAbsentWhy)
	body("prompt file absent, capability in an or", "", "", "if c.selfContained || d.Prompts.SelfContainedBase == \"\" {\n}", promptAbsentWhy)
	body("prompt file absent, capability in a call", "", "", "if f(c.selfContained) && d.Prompts.SelfContainedBase == \"\" {\n}", promptAbsentWhy)
	body("prompt file absent with the capability", "", "", "if c.selfContained && c.kind().Prompts.SelfContainedBase == \"\" {\n}")
	body("prompt file absent with the capability after", "", "", "if d.Prompts.SelfContainedBase == \"\" && c.selfContained {\n}", promptAbsentWhy)
	body("prompt file absent with an exported capability", "", "", "if e.SelfContained && d.Prompts.Base != \"\" && d.Prompts.SelfContainedBase == \"\" {\n}")
	body("prompt file absent with a parenthesised capability", "", "", "if (c.selfContained && x) && (d.Prompts.SelfContainedBase == \"\") {\n}")
	body("prompt file absent with a bare capability", "", "", "if selfContained && d.Prompts.SelfContainedBase == \"\" {\n}")
	body("prompt file present with the capability", "", "", "if c.selfContained && d.Prompts.SelfContainedBase != \"\" {\n}", promptPresentWhy)
	body("another prompt field", "", "", "if d.Prompts.Base != \"\" {\n}")

	// A finding-label literal in settle, against the FindingLabel axis.
	labelKinds := 0
	for _, d := range dispatchkind.All {
		if d.FindingLabel == "" {
			continue
		}
		labelKinds++
		line := "labels = append(labels, " + strconv.Quote(d.FindingLabel) + ")"
		body(d.Name+" finding label in settle", settleDir+"x.go", "", line, findingLabelWhy)
		body(d.Name+" finding label outside settle", "internal/dispatch/x.go", "", line)
		body(d.Name+" finding label in a comment", settleDir+"x.go", "", "// "+line)
	}
	// With no label the settle rule has nothing to match and the rows above plant nothing.
	if labelKinds == 0 {
		t.Fatal("no kind in dispatchkind.All has a FindingLabel: the settle guard has nothing to match")
	}
	body("finding label axis in settle", settleDir+"x.go", "", "labels = append(labels, d.FindingLabel)")
	body("other literal in settle", settleDir+"x.go", "", "labels = append(labels, \"\", \"other\")")

	return cases
}

// TestNamesAKind is the negative control for the stale-exemption check: a
// declaration that names no kind must not satisfy it.
func TestNamesAKind(t *testing.T) {
	kind := "dispatchkind." + kindVarName(dispatchkind.All[0].Name)
	for _, tc := range []struct {
		name, decl string
		want       bool
	}{
		{"names a kind", "var x = " + kind, true},
		{"names no kind", "var x = dispatchkind.All", false},
		{"names Default, not a kind", "var x = dispatchkind.Default", false},
	} {
		f, err := parser.ParseFile(token.NewFileSet(), "x.go", "package x\n\n"+tc.decl+"\n", 0)
		if err != nil {
			t.Fatal(err)
		}
		if got := namesAKind(f.Decls[0]); got != tc.want {
			t.Errorf("%s: namesAKind = %v, want %v", tc.name, got, tc.want)
		}
	}
}

// TestKindAxisScanner is the negative control for scanKindAxisUses: each
// rejected snippet must be flagged and each accepted one must pass, so a scanner
// that matched nothing cannot pass the real tree.
func TestKindAxisScanner(t *testing.T) {
	for _, tc := range kindAxisScanCases(t) {
		t.Run(tc.name, func(t *testing.T) {
			file, fn := tc.file, tc.fn
			if file == "" {
				file = "internal/x/x.go"
			}
			if fn == "" {
				fn = "f"
			}
			src := tc.src
			if src == "" {
				src = "package x\n\nfunc " + fn + "() {\n" + tc.body + "\n}\n"
			}
			var got []string
			for _, h := range scanKindAxisUses(t, file, src) {
				got = append(got, h.Why)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("%s: flagged %q, want %q", file, got, tc.want)
			}
		})
	}
}

type kindAxisHit struct {
	Pos string
	Why string
}

// kindNameExemption lets one top-level declaration name a kind: file is
// slash-relative to cmd/launcher, decl a top-level func (or method) or a
// package-level var or const name. Only the kind-name rule is waived there;
// tag comparisons stay forbidden.
type kindNameExemption struct{ file, decl, reason string }

var kindNameExemptions = []kindNameExemption{
	{"internal/tuning/tuning.go", "groupRows", "a fact about the work kind (only work Dispatches land code), not an unset kind; re-pointing Default must not move it (issue #5729)"},
	{"internal/dispatchrecord/dispatchrecord.go", "parseLog", "frozen old-log shapes (the pre-#734 implementing verb) are work's; same #5729 reason"},
	{"main.go", "verbHandlers", "the verb table's entry points select their own verb's kind for bootstrap"},
	{"butler.go", "butlerVerbHandler", "entry point selecting its own verb's kind for bootstrap"},
}

func kindNameExempt(file, decl string) bool {
	return slices.ContainsFunc(kindNameExemptions, func(e kindNameExemption) bool { return e.file == file && e.decl == decl })
}

const wireEnvKey = "DISPATCH_KEYING"

func stringLitValue(e ast.Expr) (string, bool) {
	lit, ok := e.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return "", false
	}
	v, err := strconv.Unquote(lit.Value)
	return v, err == nil
}

func isStringLit(e ast.Expr, want string) bool {
	v, ok := stringLitValue(e)
	return ok && v == want
}

func unparen(e ast.Expr) ast.Expr {
	for {
		p, ok := e.(*ast.ParenExpr)
		if !ok {
			return e
		}
		e = p.X
	}
}

// isEnvGetter also takes wrappers such as stubGetenv, and os.LookupEnv.
func isEnvGetter(name string) bool {
	return slices.ContainsFunc([]string{"getenv", "Getenv", "LookupEnv", "lookupEnv"}, func(s string) bool { return strings.HasSuffix(name, s) })
}

// isAxisConstRef reports whether e is dispatchkind.<axis constant>, seen
// through parentheses, a zero-arg .String(), and a one-arg conversion call.
func isAxisConstRef(e ast.Expr, axisConsts map[string]bool) bool {
	for {
		switch x := e.(type) {
		case *ast.ParenExpr:
			e = x.X
		case *ast.CallExpr:
			switch f := x.Fun.(type) {
			case *ast.SelectorExpr:
				if len(x.Args) != 0 || f.Sel.Name != "String" {
					return false
				}
				e = f.X
			case *ast.Ident:
				if len(x.Args) != 1 {
					return false
				}
				e = x.Args[0]
			default:
				return false
			}
		case *ast.SelectorExpr:
			name, ok := dispatchkindSel(x)
			return ok && axisConsts[name]
		default:
			return false
		}
	}
}

// isWireRead reports whether e reads the DISPATCH_KEYING wire value, however
// the env is reached; locals are names in the enclosing function assigned from
// such a read.
func isWireRead(e ast.Expr, locals map[string]bool) bool {
	switch x := unparen(e).(type) {
	case *ast.Ident:
		return locals[x.Name] || x.Name == "DispatchKeying"
	case *ast.SelectorExpr:
		return x.Sel.Name == "DispatchKeying"
	case *ast.IndexExpr:
		return isStringLit(x.Index, wireEnvKey)
	case *ast.CallExpr:
		var name string
		switch f := x.Fun.(type) {
		case *ast.Ident:
			name = f.Name
		case *ast.SelectorExpr:
			if inner, ok := f.X.(*ast.SelectorExpr); ok && f.Sel.Name == "String" && len(x.Args) == 0 {
				return inner.Sel.Name == "Keying"
			}
			name = f.Sel.Name
		}
		return isEnvGetter(name) && len(x.Args) == 1 && isStringLit(x.Args[0], wireEnvKey)
	}
	return false
}

// wireLocals collects, before any comparison is checked so source order does
// not matter, the names in unit assigned or declared from a wire read. Names are
// tracked per top-level declaration, not per scope.
func wireLocals(unit ast.Node) map[string]bool {
	locals := map[string]bool{}
	mark := func(names []ast.Expr, values []ast.Expr) {
		// A comma-ok copy (w, ok := env[k]) carries the wire value in its first name.
		if len(names) == 2 && len(values) == 1 {
			names = names[:1]
		}
		if len(names) != len(values) {
			return
		}
		for i, n := range names {
			if id, ok := n.(*ast.Ident); ok && isWireRead(values[i], locals) {
				locals[id.Name] = true
			}
		}
	}
	ast.Inspect(unit, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.AssignStmt:
			mark(n.Lhs, n.Rhs)
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(n.Names))
			for i, id := range n.Names {
				names[i] = id
			}
			mark(names, n.Values)
		}
		return true
	})
	return locals
}

// declName is the name an exemption can address a top-level declaration by: a
// func or method, or the first name of a var or const spec; "" for the rest.
func declName(n ast.Node) string {
	switch n := n.(type) {
	case *ast.FuncDecl:
		return n.Name.Name
	case *ast.ValueSpec:
		return n.Names[0].Name
	}
	return ""
}

// topLevelUnits splits a file into the nodes an exemption addresses: each func
// declaration and each spec of a general declaration.
func topLevelUnits(file *ast.File) []ast.Node {
	var units []ast.Node
	for _, decl := range file.Decls {
		if gd, ok := decl.(*ast.GenDecl); ok {
			for _, spec := range gd.Specs {
				units = append(units, spec)
			}
			continue
		}
		units = append(units, decl)
	}
	return units
}

var kindVarSet = sync.OnceValue(func() map[string]bool {
	vars := map[string]bool{}
	for _, d := range dispatchkind.All {
		vars[kindVarName(d.Name)] = true
	}
	return vars
})

// dispatchkindSel returns the name selected when n is dispatchkind.<name>.
func dispatchkindSel(n ast.Node) (string, bool) {
	sel, ok := n.(*ast.SelectorExpr)
	if !ok {
		return "", false
	}
	id, ok := sel.X.(*ast.Ident)
	if !ok || id.Name != "dispatchkind" {
		return "", false
	}
	return sel.Sel.Name, true
}

// isKindVarRef reports whether n is dispatchkind.<kind var>.
func isKindVarRef(n ast.Node, vars map[string]bool) bool {
	name, ok := dispatchkindSel(n)
	return ok && vars[name]
}

// namesAKind reports whether n holds a dispatchkind.<kind var> reference.
func namesAKind(n ast.Node) bool {
	vars, found := kindVarSet(), false
	ast.Inspect(n, func(n ast.Node) bool {
		found = found || isKindVarRef(n, vars)
		return !found
	})
	return found
}

// conjuncts flattens an && chain, through parentheses.
func conjuncts(e ast.Expr) []ast.Expr {
	if be, ok := unparen(e).(*ast.BinaryExpr); ok && be.Op == token.LAND {
		return append(conjuncts(be.X), conjuncts(be.Y)...)
	}
	return []ast.Expr{unparen(e)}
}

// isSelfContainedFlag reports whether e is the non-negated --self-contained
// capability: an identifier or selector named selfContained or SelfContained.
func isSelfContainedFlag(e ast.Expr) bool {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name == "selfContained" || x.Name == "SelfContained"
	case *ast.SelectorExpr:
		return x.Sel.Name == "selfContained" || x.Sel.Name == "SelfContained"
	}
	return false
}

// promptFileTest classifies a comparison of SelfContainedBase against "":
// the operator, or token.ILLEGAL when be is no such comparison.
func promptFileTest(be *ast.BinaryExpr) token.Token {
	if be.Op != token.EQL && be.Op != token.NEQ {
		return token.ILLEGAL
	}
	field := func(e ast.Expr) bool {
		sel, ok := unparen(e).(*ast.SelectorExpr)
		return ok && sel.Sel.Name == "SelfContainedBase"
	}
	if field(be.X) && isStringLit(unparen(be.Y), "") || field(be.Y) && isStringLit(unparen(be.X), "") {
		return be.Op
	}
	return token.ILLEGAL
}

// scanKindAxisUses reports each place src, read as filename (slash form,
// relative to cmd/launcher), compares a descriptor tag, spells a wire value in
// a case clause, hands a tag or wire value to slices.Contains or slices.Index,
// looks a kind up by settle strategy, tests SelfContainedBase as a kind test,
// writes a finding-label literal in settle, or names one kind outside the
// kindNameExemptions.
//
// It reads the syntax tree, so line breaks, parentheses, conversions and a wire
// value copied to a local do not hide a comparison. It is a tripwire against
// the spellings the tree has used, not a proof: a tag compared through a type
// alias, or a wire value passed through a struct field or a call, escapes it.
func scanKindAxisUses(t *testing.T, filename string, src any) []kindAxisHit {
	t.Helper()
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, filename, src, 0)
	if err != nil {
		t.Fatalf("ParseFile(%s): %v", filename, err)
	}
	axisConsts, findingLabels := axisConstSet(), findingLabelSet()
	inSettle := strings.Contains(filename, settleDir)
	kindVars := kindVarSet()
	var hits []kindAxisHit
	add := func(pos token.Pos, why string) {
		hits = append(hits, kindAxisHit{Pos: fset.Position(pos).String(), Why: why})
	}
	for _, unit := range topLevelUnits(file) {
		locals := wireLocals(unit)
		// A membership operand is a wire read, an axis constant, or a literal
		// list holding one or a Keying wire literal.
		membershipOperand := func(e ast.Expr) bool {
			if isWireRead(e, locals) || isAxisConstRef(e, axisConsts) {
				return true
			}
			lit, ok := unparen(e).(*ast.CompositeLit)
			return ok && slices.ContainsFunc(lit.Elts, func(el ast.Expr) bool {
				if isAxisConstRef(el, axisConsts) {
					return true
				}
				v, ok := stringLitValue(unparen(el))
				return ok && slices.Contains(keyingWireValues(), v)
			})
		}
		exempt := kindNameExempt(filename, declName(unit))
		// A prompt-file absence check after the capability flag in an && chain is
		// the --self-contained check; the chain is visited before its operands.
		capabilityChecks := map[*ast.BinaryExpr]bool{}
		ast.Inspect(unit, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				if isKindVarRef(n, kindVars) && !exempt {
					add(n.Pos(), kindNameWhy)
				}
			case *ast.CallExpr:
				sel, ok := n.Fun.(*ast.SelectorExpr)
				if !ok {
					break
				}
				id, _ := sel.X.(*ast.Ident)
				switch fn, _ := dispatchkindSel(sel); {
				case fn == "BySettle" || fn == "MustBySettle":
					add(n.Pos(), bySettleWhy)
				case id != nil && id.Name == "slices" && (sel.Sel.Name == "Contains" || sel.Sel.Name == "Index") && slices.ContainsFunc(n.Args, membershipOperand):
					add(n.Pos(), tagWhy)
				}
			case *ast.BasicLit:
				if v, ok := stringLitValue(n); inSettle && ok && findingLabels[v] {
					add(n.Pos(), findingLabelWhy)
				}
			case *ast.BinaryExpr:
				if n.Op == token.LAND {
					chain := conjuncts(n)
					if i := slices.IndexFunc(chain, isSelfContainedFlag); i >= 0 {
						for _, c := range chain[i+1:] {
							if be, ok := c.(*ast.BinaryExpr); ok {
								capabilityChecks[be] = true
							}
						}
					}
				}
				if n.Op != token.EQL && n.Op != token.NEQ {
					break
				}
				wire := func(e, other ast.Expr) bool { return isWireRead(e, locals) && !isStringLit(unparen(other), "") }
				if isAxisConstRef(n.X, axisConsts) || isAxisConstRef(n.Y, axisConsts) || wire(n.X, n.Y) || wire(n.Y, n.X) {
					add(n.OpPos, tagWhy)
				}
				switch promptFileTest(n) {
				case token.NEQ:
					add(n.OpPos, promptPresentWhy)
				case token.EQL:
					if !capabilityChecks[n] {
						add(n.OpPos, promptAbsentWhy)
					}
				}
			case *ast.CaseClause:
				for _, e := range n.List {
					if v, ok := stringLitValue(unparen(e)); ok && slices.Contains(keyingWireValues(), v) {
						add(unparen(e).Pos(), wireCaseWhy)
						break
					}
				}
			}
			return true
		})
	}
	return hits
}

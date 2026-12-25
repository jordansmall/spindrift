package daemon

// ADR 0085: a Source guard that holds the Go emit sites equal to
// documentedEvents (the reference table's rows, generated into
// eventrows_gen_test.go) and to report.Events(), reading Go with go/parser.
//
// Known limit: a field set by assignment after the literal (`ev := Event{...};
// ev.Revision = r`) is not seen; set it in the literal.

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/report"
)

const (
	daemonImport = "spindrift.dev/launcher/internal/daemon"
	reportPath   = "internal/report/report.go"
)

// emitDirs are the only directories (top level, relative to cmd/launcher)
// where an Event literal may be built; a subpackage of these is "elsewhere".
var emitDirs = []string{"internal/daemon", "daemon"}

// goSource is one non-test Go file; path is slash-separated, relative to
// cmd/launcher.
type goSource struct{ path, text string }

type emitSite struct {
	file, event string
	fields      []string
}

// eventWireKeys maps each exported Event field to its wire key. Key is
// json:"-" and reads as keyToken; any other json:"-" or untagged field has no
// mapping the rows could be compared against.
func eventWireKeys(t reflect.Type) (map[string]string, []string) {
	keys := map[string]string{}
	var problems []string
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		tag, _ := f.Tag.Lookup("json")
		name, _, _ := strings.Cut(tag, ",")
		switch {
		case name == "-" && f.Name == "Key":
			keys[f.Name] = keyToken
		case name == "-":
			problems = append(problems, fmt.Sprintf("Event.%s is tagged json:\"-\" -- only Key (projected onto issue/chore by MarshalJSON) is mapped; teach this guard about %s", f.Name, f.Name))
		case name == "":
			problems = append(problems, fmt.Sprintf("Event.%s has no json key to compare the rows against", f.Name))
		default:
			keys[f.Name] = name
		}
	}
	return keys, problems
}

// reportConsts maps each string constant of report.go to its value.
func reportConsts(src string) (map[string]string, []string) {
	consts := map[string]string{}
	f, err := parser.ParseFile(token.NewFileSet(), reportPath, src, 0)
	if err != nil {
		return consts, []string{fmt.Sprintf("%s: cannot parse: %v", reportPath, err)}
	}
	for _, d := range f.Decls {
		gd, ok := d.(*ast.GenDecl)
		if !ok || gd.Tok != token.CONST {
			continue
		}
		for _, s := range gd.Specs {
			vs := s.(*ast.ValueSpec)
			for i, n := range vs.Names {
				if i >= len(vs.Values) {
					continue
				}
				if lit, ok := vs.Values[i].(*ast.BasicLit); ok && lit.Kind == token.STRING {
					consts[n.Name], _ = strconv.Unquote(lit.Value)
				}
			}
		}
	}
	return consts, nil
}

// eventTypeMatcher reports whether an expression names the daemon Event type:
// the bare `Event` inside package daemon, or `<alias>.Event` for whatever name
// the file gives the daemon import.
func eventTypeMatcher(f *ast.File, local bool) func(ast.Expr) bool {
	alias := ""
	for _, imp := range f.Imports {
		if p, _ := strconv.Unquote(imp.Path.Value); p != daemonImport {
			continue
		}
		alias = "daemon"
		if imp.Name != nil {
			alias = imp.Name.Name
		}
	}
	return func(e ast.Expr) bool {
		switch e := e.(type) {
		case *ast.Ident:
			return local && e.Name == "Event"
		case *ast.SelectorExpr:
			x, ok := e.X.(*ast.Ident)
			return ok && alias != "" && x.Name == alias && e.Sel.Name == "Event"
		}
		return false
	}
}

// eventLiterals returns every Event composite literal of f, including the
// elided elements of `[]Event{{...}}`.
func eventLiterals(f *ast.File, isEvent func(ast.Expr) bool) []*ast.CompositeLit {
	var out []*ast.CompositeLit
	ast.Inspect(f, func(n ast.Node) bool {
		lit, ok := n.(*ast.CompositeLit)
		if !ok {
			return true
		}
		if isEvent(lit.Type) {
			out = append(out, lit)
			return true
		}
		if at, ok := lit.Type.(*ast.ArrayType); ok {
			elt := at.Elt
			if star, ok := elt.(*ast.StarExpr); ok {
				elt = star.X
			}
			if isEvent(elt) {
				for _, e := range lit.Elts {
					if el, ok := e.(*ast.CompositeLit); ok && el.Type == nil {
						out = append(out, el)
					}
				}
			}
		}
		return true
	})
	return out
}

func setOf(xs []string) []string {
	s := slices.Clone(xs)
	sort.Strings(s)
	return slices.Compact(s)
}

func quoted(xs []string) string {
	q := make([]string, len(xs))
	for i, x := range xs {
		q[i] = "`" + x + "`"
	}
	return strings.Join(q, ", ")
}

func pronoun(xs []string) string {
	if len(xs) == 1 {
		return "it"
	}
	return "them"
}

// isEventKey reports whether a literal key is the identifier `Event`.
func isEventKey(key ast.Expr) bool {
	id, ok := key.(*ast.Ident)
	return ok && id.Name == "Event"
}

// hasEventKey reports whether lit has an `Event:` key, whatever its type.
func hasEventKey(lit *ast.CompositeLit) bool {
	for _, el := range lit.Elts {
		if kv, ok := el.(*ast.KeyValueExpr); ok && isEventKey(kv.Key) {
			return true
		}
	}
	return false
}

// siteOf reads one emit literal: its report.<Const> name and its fields ("time"
// is stamped by Emitter.Emit, never in a literal, so every event has it).
func siteOf(file string, fset *token.FileSet, lit *ast.CompositeLit, fields, consts map[string]string) (emitSite, []string) {
	at := fset.Position(lit.Pos()).String()
	site := emitSite{file: file, fields: []string{"time"}}
	var problems []string
	named := false
	for _, el := range lit.Elts {
		kv, ok := el.(*ast.KeyValueExpr)
		if !ok {
			problems = append(problems, at+": unkeyed Event field; key every field so this guard can read it")
			continue
		}
		key, _ := kv.Key.(*ast.Ident)
		if key == nil {
			problems = append(problems, at+": Event literal has a non-identifier key")
			continue
		}
		if !isEventKey(key) {
			wire, ok := fields[key.Name]
			if !ok {
				problems = append(problems, fmt.Sprintf("%s: unknown Event field `%s` -- is it missing from the Event struct?", at, key.Name))
				continue
			}
			site.fields = append(site.fields, wire)
			continue
		}
		named = true
		switch v := kv.Value.(type) {
		case *ast.BasicLit:
			problems = append(problems, fmt.Sprintf("%s: event name %s is a string literal; use a report.Event* constant", at, v.Value))
		case *ast.SelectorExpr:
			x, _ := v.X.(*ast.Ident)
			name, resolved := consts[v.Sel.Name]
			if x == nil || x.Name != "report" || !resolved {
				problems = append(problems, fmt.Sprintf("%s: cannot resolve the event name `%s` to a report.go constant", at, v.Sel.Name))
				break
			}
			site.event = name
		default:
			problems = append(problems, at+": cannot resolve the event name; use a report.Event* constant")
		}
	}
	if !named {
		problems = append(problems, at+": Event literal has no `Event:` key, so this guard cannot name the event")
	}
	return site, problems
}

// eventStreamDrift is pure -- sources and tables in, violation messages out --
// so the rejection table can feed it doctored copies of a small fixture.
func eventStreamDrift(srcs []goSource, fields, consts map[string]string, rows []documentedEvent, listed []string) []string {
	var problems []string
	var sites []emitSite
	for _, s := range srcs {
		dir := path.Dir(s.path)
		inEmitDir := slices.Contains(emitDirs, dir)
		// Only daemon files can hold an Event literal; skip parsing the rest of
		// the tree unless it mentions one.
		if !inEmitDir && !strings.Contains(s.text, "Event{") {
			continue
		}
		fset := token.NewFileSet()
		f, err := parser.ParseFile(fset, s.path, s.text, 0)
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s: cannot parse: %v", s.path, err))
			continue
		}
		lits := eventLiterals(f, eventTypeMatcher(f, inEmitDir && f.Name.Name == "daemon"))
		if !inEmitDir {
			for _, lit := range lits {
				problems = append(problems, fmt.Sprintf("%s: builds an Event literal outside the daemon packages -- this guard only reads emit literals in %s; move the emit there or extend the guard", fset.Position(lit.Pos()), strings.Join(emitDirs, " and ")))
			}
			continue
		}
		sited := map[*ast.CompositeLit]bool{}
		for _, lit := range lits {
			sited[lit] = true
			site, bad := siteOf(s.path, fset, lit, fields, consts)
			problems = append(problems, bad...)
			if site.event != "" {
				sites = append(sites, site)
			}
		}
		// Purely syntactic, since types are not resolved: in these packages a
		// literal keyed `Event:` of any type that siteOf never read is flagged,
		// as is any `x.Event = ...` (a Record's too); none exists today.
		ast.Inspect(f, func(n ast.Node) bool {
			if lit, ok := n.(*ast.CompositeLit); ok && !sited[lit] && hasEventKey(lit) {
				problems = append(problems, fmt.Sprintf("%s: Event-keyed literal the guard cannot read as an emit site -- write it as Event{Event: report.X, ...} or []Event{{...}} so its fields are checked", fset.Position(lit.Pos())))
			}
			as, ok := n.(*ast.AssignStmt)
			if !ok {
				return true
			}
			for _, lhs := range as.Lhs {
				if sel, ok := lhs.(*ast.SelectorExpr); ok && sel.Sel.Name == "Event" {
					problems = append(problems, fmt.Sprintf("%s: assigns an Event's name after construction -- Event.Event is a plain string, so name the event in the Event{Event: report.X, ...} literal", fset.Position(as.Pos())))
				}
			}
			return true
		})
	}

	var names []string
	for _, r := range rows {
		names = append(names, r.Event)
	}
	var emitted []string
	for _, s := range sites {
		emitted = append(emitted, s.event)
	}
	emittedSet := setOf(emitted)
	for _, name := range setOf(append(slices.Clone(names), emitted...)) {
		var docRows []documentedEvent
		for _, r := range rows {
			if r.Event == name {
				docRows = append(docRows, r)
			}
		}
		var goFields, files []string
		for _, s := range sites {
			if s.event == name {
				goFields = append(goFields, s.fields...)
				files = append(files, s.file)
			}
		}
		where := strings.Join(setOf(files), ", ")
		if len(docRows) > 1 {
			problems = append(problems, fmt.Sprintf("event `%s` has %d rows in the event table -- keep one", name, len(docRows)))
		}
		switch {
		case len(docRows) == 0:
			problems = append(problems, fmt.Sprintf("event `%s` is emitted (%s) but has no row in the event table -- add one", name, where))
		case len(files) == 0:
			problems = append(problems, fmt.Sprintf("the event table lists event `%s` but no emit site builds it in the daemon packages -- remove the row or restore the emit site", name))
		default:
			docFields := setOf(docRows[0].Fields)
			goFields = setOf(goFields)
			onlyGo := slices.DeleteFunc(slices.Clone(goFields), func(f string) bool { return slices.Contains(docFields, f) })
			onlyDocs := slices.DeleteFunc(slices.Clone(docFields), func(f string) bool { return slices.Contains(goFields, f) })
			if len(onlyGo) > 0 {
				problems = append(problems, fmt.Sprintf("event `%s`: Go emit sites (%s) set %s but the row does not list %s -- add to lib/daemon-events.nix, or drop from the emit literal", name, where, quoted(onlyGo), pronoun(onlyGo)))
			}
			if len(onlyDocs) > 0 {
				problems = append(problems, fmt.Sprintf("event `%s`: the row lists %s but no Go emit site (%s) sets %s -- drop from the row, or restore in the emit literal", name, quoted(onlyDocs), where, pronoun(onlyDocs)))
			}
		}
	}

	listedSet := setOf(listed)
	for _, n := range listedSet {
		if slices.Contains(listed[slices.Index(listed, n)+1:], n) {
			problems = append(problems, fmt.Sprintf("report.Events() lists event `%s` more than once -- list each name once", n))
		}
		if !slices.Contains(emittedSet, n) {
			problems = append(problems, fmt.Sprintf("report.Events() lists event `%s` but no emit site builds it -- drop it from Events() or restore the emit site", n))
		}
	}
	for _, n := range emittedSet {
		if !slices.Contains(listedSet, n) {
			problems = append(problems, fmt.Sprintf("event `%s` is emitted but report.Events() does not list it -- add it", n))
		}
	}
	return problems
}

// streamInputs is everything the guard reads; the real-tree case and the
// fixture are both built from it.
type streamInputs struct {
	event  reflect.Type
	srcs   []goSource // includes reportPath, where the event-name consts live
	rows   []documentedEvent
	listed []string
}

func (in streamInputs) drift() []string {
	fields, problems := eventWireKeys(in.event)
	var reportSrc string
	for _, s := range in.srcs {
		if s.path == reportPath {
			reportSrc = s.text
		}
	}
	consts, bad := reportConsts(reportSrc)
	problems = append(problems, bad...)
	return append(problems, eventStreamDrift(in.srcs, fields, consts, in.rows, in.listed)...)
}

// edit rewrites one source's text; an edit that matches nothing leaves the
// inputs unchanged, which TestEventStreamGuard reports as a stale case.
func (in *streamInputs) edit(file, from, to string) {
	for i := range in.srcs {
		if in.srcs[i].path == file {
			in.srcs[i].text = strings.ReplaceAll(in.srcs[i].text, from, to)
		}
	}
}

func (in *streamInputs) setRow(event string, fields ...string) {
	for i := range in.rows {
		if in.rows[i].Event == event {
			in.rows[i].Fields = fields
		}
	}
}

func (in *streamInputs) dropRow(event string) {
	in.rows = slices.DeleteFunc(in.rows, func(r documentedEvent) bool { return r.Event == event })
}

// fixtureEvent is Event's tag shape, trimmed to the fields the fixture uses.
type fixtureEvent struct {
	V        int       `json:"v"`
	Time     string    `json:"time"`
	Event    string    `json:"event"`
	Kind     string    `json:"kind,omitempty"`
	Key      [2]string `json:"-"`
	Phase    string    `json:"phase,omitempty"`
	Revision string    `json:"revision,omitempty"`
	PassLog  string    `json:"pass_log,omitempty"`
	RecordID string    `json:"record_id,omitempty"`
	Slot     *int      `json:"slot,omitempty"`
	Exit     *int      `json:"exit,omitempty"`
	Outcome  string    `json:"outcome,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Wait     string    `json:"wait,omitempty"`
}

// fixtureStruct rebuilds fixtureEvent's type with edit applied to its fields.
func fixtureStruct(edit func([]reflect.StructField) []reflect.StructField) reflect.Type {
	t := reflect.TypeOf(fixtureEvent{})
	var fs []reflect.StructField
	for i := range t.NumField() {
		fs = append(fs, t.Field(i))
	}
	return reflect.StructOf(edit(fs))
}

const (
	fixturePool   = "internal/daemon/pool.go"
	fixtureMain   = "daemon/main.go"
	fixtureStatus = "status.go"
)

// newFixture is a clean, small excerpt of the real sources, one shape per
// emit-site form: one-line and multi-line literals, `[]Event{{...}}` elements,
// a qualified `daemon.Event`, and a file elsewhere that only names the type.
func newFixture() streamInputs {
	return streamInputs{
		event: reflect.TypeOf(fixtureEvent{}),
		srcs: []goSource{
			{reportPath, `package report

const (
	EventBox     = "box"
	EventSettled = "settled"
	EventNotDue  = "not_due"
)

const (
	EventAwakeClose = "awake_close"
	EventAwakeOpen  = "awake_open"
	EventIdle       = "idle"
	EventJam        = "jam"
	EventPreflight  = "preflight"
)

func Events() []string {
	return []string{
		EventBox, EventAwakeClose, EventAwakeOpen, EventIdle,
		EventJam, EventPreflight,
	}
}
`},
			{fixturePool, `package daemon

import "spindrift.dev/launcher/internal/report"

func f() {
	_ = []Event{{Event: report.EventJam, Kind: kind, Revision: revision, Slot: intPtr(slot), Wait: wait.String(), Reason: "no work, Kind: x }"}}
	_ = []Event{{Event: report.EventIdle, Kind: kind, Wait: wait.String(), Slot: intPtr(slot)}}
	_ = []Event{{Event: report.EventAwakeClose, Slot: intPtr(slot), Wait: wait.String(), Reason: reason}}
	_ = []*Event{{Event: report.EventAwakeOpen, Slot: intPtr(slot), Reason: "reopened"}}
	_ = Event{
		Event:    report.EventBox,
		Kind:     sf.kind,
		Revision: sf.revision,
		Key:      rec.Key,
		Phase:    rec.Phase,
		PassLog:  rec.PassLog,
		RecordID: rec.RecordID,
		Slot:     slot,
	}
}
`},
			{fixtureMain, `package main

import (
	"spindrift.dev/launcher/internal/daemon"
	"spindrift.dev/launcher/internal/report"
)

func g() {
	em.Emit(daemon.Event{Event: report.EventPreflight, Revision: revision, Exit: &exit, Outcome: v.Outcome})
	em.Emit(daemon.Event{Event: report.EventPreflight, Revision: revision, Outcome: outcome, Reason: h.String()})
}
`},
			{fixtureStatus, `package main

import "spindrift.dev/launcher/internal/daemon"

func h(evs []daemon.Event) daemon.Event { return evs[0] }
`},
		},
		rows: []documentedEvent{
			{"awake_close", []string{"time", "slot", "wait", "reason"}},
			{"awake_open", []string{"time", "slot", "reason"}},
			{"preflight", []string{"time", "revision", "exit", "outcome", "reason"}},
			{"box", []string{"time", "kind", keyToken, "phase", "pass_log", "record_id", "revision", "slot"}},
			{"idle", []string{"time", "kind", "wait", "slot"}},
			{"jam", []string{"time", "kind", "revision", "slot", "wait", "reason"}},
		},
		listed: []string{"box", "awake_close", "awake_open", "idle", "jam", "preflight"},
	}
}

// realInputs reads every non-test Go file under cmd/launcher, so a new emit
// file or package is picked up. testdata fixtures are never built, and the Nix
// check sandbox copies vendored modules into the module root, which are
// third-party code outside the guard's scope.
func realInputs(t *testing.T) streamInputs {
	t.Helper()
	root := filepath.Join("..", "..")
	var srcs []goSource
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, p)
		if d.IsDir() {
			if d.Name() == "testdata" || rel == "vendor" {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		srcs = append(srcs, goSource{filepath.ToSlash(rel), string(b)})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return streamInputs{event: reflect.TypeOf(Event{}), srcs: srcs, rows: documentedEvents, listed: report.Events()}
}

// TestEventStreamGuard is the one table of inputs the event-stream guard
// accepts or rejects; the accepted rows keep a guard that read nothing from
// passing, and each rejected row's edit must change the fixture, so a case a
// fixture rewording made stale fails loudly instead of passing vacuously.
func TestEventStreamGuard(t *testing.T) {
	cases := []struct {
		name string
		edit func(*streamInputs) // nil: the inputs are accepted as they stand
		want []string            // substrings, each in some violation
	}{
		{name: "fixture is clean (multi-line, elided, qualified and pointer-element literals)"},
		{
			name: "struct has a json dash field besides Key",
			edit: func(in *streamInputs) {
				in.event = fixtureStruct(func(fs []reflect.StructField) []reflect.StructField {
					return append(fs, reflect.StructField{Name: "Hidden", Type: reflect.TypeOf(""), Tag: `json:"-"`})
				})
			},
			want: []string{"Event.Hidden is tagged json:\"-\""},
		},
		{
			name: "struct field without a json tag",
			edit: func(in *streamInputs) {
				in.event = fixtureStruct(func(fs []reflect.StructField) []reflect.StructField {
					return append(fs, reflect.StructField{Name: "Bare", Type: reflect.TypeOf("")})
				})
			},
			want: []string{"Event.Bare has no json key"},
		},
		{
			name: "struct tag renamed under an emit literal",
			edit: func(in *streamInputs) {
				in.event = fixtureStruct(func(fs []reflect.StructField) []reflect.StructField {
					for i := range fs {
						if fs[i].Name == "Kind" {
							fs[i].Tag = `json:"type,omitempty"`
						}
					}
					return fs
				})
			},
			want: []string{"`idle`", "set `type`", "row lists `kind`"},
		},
		{
			name: "Go gains a field the row lacks",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "Event: report.EventAwakeClose, ", "Event: report.EventAwakeClose, Kind: kind, ")
			},
			want: []string{"`awake_close`", "set `kind`"},
		},
		{
			name: "Go loses a field the row lists",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "Kind: kind, Wait: wait.String(), Slot", "Kind: kind, Slot")
			},
			want: []string{"`idle`", "row lists `wait`"},
		},
		{
			name: "multi-line literal loses a field the row lists",
			edit: func(in *streamInputs) { in.edit(fixturePool, "\t\tPhase:    rec.Phase,\n", "") },
			want: []string{"`box`", "row lists `phase`"},
		},
		{
			name: "qualified literal gains a field the row lacks",
			edit: func(in *streamInputs) {
				in.edit(fixtureMain, "Revision: revision, Exit", "Revision: revision, Kind: k, Exit")
			},
			want: []string{"`preflight`", "set `kind`"},
		},
		{
			name: "aliased daemon import is still read",
			edit: func(in *streamInputs) {
				in.edit(fixtureMain, `"spindrift.dev/launcher/internal/daemon"`, `dm "spindrift.dev/launcher/internal/daemon"`)
				in.edit(fixtureMain, "daemon.Event{Event: report.EventPreflight, Revision: revision, Exit", "dm.Event{Event: report.EventPreflight, Kind: k, Revision: revision, Exit")
			},
			want: []string{"`preflight`", "set `kind`"},
		},
		{
			name: "row gains a field no Go site sets",
			edit: func(in *streamInputs) { in.setRow("awake_open", "time", "kind", "slot", "reason") },
			want: []string{"`awake_open`", "row lists `kind`"},
		},
		{
			name: "row loses a field Go sets",
			edit: func(in *streamInputs) {
				in.setRow("box", "time", "kind", keyToken, "pass_log", "record_id", "revision", "slot")
			},
			want: []string{"`box`", "set `phase`"},
		},
		{
			name: "row for the Dispatch key loses its issue-or-chore token",
			edit: func(in *streamInputs) {
				in.setRow("box", "time", "kind", "phase", "pass_log", "record_id", "revision", "slot")
			},
			want: []string{"`box`", "set `" + keyToken + "`"},
		},
		{
			name: "duplicate row",
			edit: func(in *streamInputs) {
				in.rows = append(in.rows, documentedEvent{"jam", []string{"time"}})
			},
			want: []string{"event `jam` has 2 rows"},
		},
		{
			name: "emitted event has no row",
			edit: func(in *streamInputs) { in.dropRow("jam") },
			want: []string{"event `jam` is emitted", "no row"},
		},
		{
			name: "row has no emit site",
			edit: func(in *streamInputs) {
				in.rows = append(in.rows, documentedEvent{"not_due", []string{"time"}})
			},
			want: []string{"lists event `not_due` but no emit site"},
		},
		{
			name: "emit site renamed (the name lives in report.go's const)",
			edit: func(in *streamInputs) { in.edit(reportPath, `= "awake_open"`, `= "awake_opened"`) },
			want: []string{"event `awake_opened` is emitted", "lists event `awake_open` but no emit site"},
		},
		{
			name: "event name is a string literal",
			edit: func(in *streamInputs) { in.edit(fixturePool, "Event: report.EventJam, ", `Event: "jam", `) },
			want: []string{"event name \"jam\" is a string literal"},
		},
		{
			name: "event name is not a report constant",
			edit: func(in *streamInputs) { in.edit(fixturePool, "Event: report.EventJam, ", "Event: ev.Event, ") },
			want: []string{"cannot resolve the event name `Event`"},
		},
		{
			name: "event name constant is not in report.go",
			edit: func(in *streamInputs) { in.edit(fixturePool, "report.EventJam", "report.EventNope") },
			want: []string{"cannot resolve the event name `EventNope`"},
		},
		{
			name: "literal has no Event key",
			edit: func(in *streamInputs) { in.edit(fixturePool, "Event{{Event: report.EventIdle, ", "Event{{") },
			want: []string{"no `Event:` key"},
		},
		{
			name: "literal has an unknown field",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "Event: report.EventIdle, ", "Event: report.EventIdle, Bogus: 1, ")
			},
			want: []string{"unknown Event field `Bogus`"},
		},
		{
			name: "literal has an unkeyed field",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "Event{{Event: report.EventIdle, ", "Event{{report.EventIdle, ")
			},
			want: []string{"unkeyed Event field"},
		},
		{
			name: "event name assigned after construction",
			edit: func(in *streamInputs) { in.edit(fixturePool, "func f() {", `func f() { evs[0].Event = "jam"`) },
			want: []string{"assigns an Event's name after construction"},
		},
		{
			name: "untyped map value holds an Event literal",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "func f() {", `func f() { _ = map[string]Event{"a": {Event: report.EventJam, Phase: p}}`)
			},
			want: []string{"Event-keyed literal the guard cannot read"},
		},
		{
			name: "local alias builds an Event literal",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "func f() {", "type ev = Event\nfunc f() { _ = ev{Event: report.EventJam, Phase: p}")
			},
			want: []string{"Event-keyed literal the guard cannot read"},
		},
		{
			name: "nested slice holds an Event literal",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "func f() {", "func f() { _ = [][]Event{{{Event: report.EventJam, Phase: p}}}")
			},
			want: []string{"Event-keyed literal the guard cannot read"},
		},
		{
			name: "string event name in an untyped map value",
			edit: func(in *streamInputs) {
				in.edit(fixturePool, "func f() {", `func f() { _ = map[int]Event{1: {Event: "jam"}}`)
			},
			want: []string{"Event-keyed literal the guard cannot read"},
		},
		{
			name: "daemon-package source does not parse",
			edit: func(in *streamInputs) { in.edit(fixturePool, "func f() {", "func f( {") },
			want: []string{fixturePool + ": cannot parse"},
		},
		{
			name: "Event literal outside the daemon packages",
			edit: func(in *streamInputs) {
				in.edit(fixtureStatus, "return evs[0]", "return daemon.Event{Event: report.EventJam}")
			},
			want: []string{"status.go:", "builds an Event literal outside the daemon packages"},
		},
		{
			name: "aliased Event literal outside the daemon packages",
			edit: func(in *streamInputs) {
				in.edit(fixtureStatus, `"spindrift.dev/launcher/internal/daemon"`, `d "spindrift.dev/launcher/internal/daemon"`)
				in.edit(fixtureStatus, "daemon.Event {", "d.Event {")
				in.edit(fixtureStatus, "[]daemon.Event", "[]d.Event")
				in.edit(fixtureStatus, "return evs[0]", "return d.Event{Event: report.EventJam, Outcome: x}")
			},
			want: []string{"status.go:", "builds an Event literal outside the daemon packages"},
		},
		{
			name: "elided Event element outside the daemon packages",
			edit: func(in *streamInputs) {
				in.edit(fixtureStatus, "return evs[0]", "return []daemon.Event{{Event: report.EventJam}}[0]")
			},
			want: []string{"status.go:", "builds an Event literal outside the daemon packages"},
		},
		{
			name: "Events omits an emitted name",
			edit: func(in *streamInputs) {
				in.listed = slices.DeleteFunc(in.listed, func(n string) bool { return n == "jam" })
			},
			want: []string{"event `jam` is emitted", "report.Events() does not list it"},
		},
		{
			name: "Events lists an unemitted name",
			edit: func(in *streamInputs) { in.listed = append(in.listed, "not_due") },
			want: []string{"report.Events() lists event `not_due` but no emit site"},
		},
		{
			name: "Events lists a name twice",
			edit: func(in *streamInputs) { in.listed = append(in.listed, "jam") },
			want: []string{"report.Events() lists event `jam` more than once"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := newFixture()
			if c.edit != nil {
				c.edit(&in)
				if reflect.DeepEqual(in, newFixture()) {
					t.Fatal("stale case: the edit changed nothing in the fixture; update it")
				}
			}
			got := strings.Join(in.drift(), "\n")
			if c.want == nil && got != "" {
				t.Fatalf("clean inputs rejected:\n%s", got)
			}
			if c.want != nil && got == "" {
				t.Fatalf("rejected input accepted; want violations containing %q", c.want)
			}
			for _, w := range c.want {
				if !strings.Contains(got, w) {
					t.Errorf("no violation contains %q; got:\n%s", w, got)
				}
			}
		})
	}

	t.Run("the real tree is clean", func(t *testing.T) {
		// The core go test cuts package main's daemon/ out of its source, so
		// the emit sites are only all present in launcher-binaries-go-test,
		// which sets the variable and requires this subtest to pass.
		if os.Getenv("SPINDRIFT_EVENT_STREAM_GUARD_FULL_TREE") == "" {
			if _, err := os.Stat(filepath.Join("..", "..", "daemon")); err != nil {
				t.Skip("daemon/ is not in this source tree; launcher-binaries-go-test runs the guard on the full tree")
			}
		}
		if got := realInputs(t).drift(); len(got) > 0 {
			t.Fatalf("event stream drifts from the reference table (issue #8569):\n  - %s", strings.Join(got, "\n  - "))
		}
	})
}

package report

import (
	"bytes"
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchkey"
	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/golden"
)

// reportPipeFixture is the committed sample of the report pipe's wire (ADR
// 0084), one record per line. It sits beside, not inside, the dashboard's
// contract fixture, whose file-set guard rejects any added file.
const reportPipeFixture = "../../../../dashboard/testdata/report-pipe/records.jsonl"

// daemonIgnoredFixture holds the writer's records the Daemon's reader drops
// (limit_wait), so the Daemon's own fixture test, which needs every line of
// reportPipeFixture to parse, stays whole.
const daemonIgnoredFixture = "../../../../dashboard/testdata/report-pipe/daemon-ignored.jsonl"

// TestReportPipeFixture is the producer-written fixture for the report pipe's
// Published surface (ADR 0084): the real Reporter writes one of every record
// type over a real pipe and the bytes are held equal to the committed files.
// `nix run .#regen-goldens` rewrites them.
func TestReportPipeFixture(t *testing.T) {
	for _, f := range []struct {
		path     string
		produced []byte
	}{
		{reportPipeFixture, renderReportPipeFixture(t)},
		{daemonIgnoredFixture, renderDaemonIgnoredFixture(t)},
	} {
		if golden.Update() {
			if err := os.MkdirAll(filepath.Dir(f.path), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		if err := golden.CompareOrUpdateText(f.path, f.produced, golden.Update()); err != nil {
			t.Fatalf("%v (UPDATE_GOLDENS=1 regenerates)", err)
		}
	}
}

// TestReportPipeFixture_CoversWriterRecordTypes holds the committed fixtures'
// event set equal to the one the writer's source emits (writerRecordEvents), so
// a record type added to the writer without a fixture line, or a stale fixture
// line, fails here; the Daemon's reader drops unknown events silently, so
// nothing else would.
func TestReportPipeFixture_CoversWriterRecordTypes(t *testing.T) {
	seen := map[string]bool{}
	for _, path := range []string{reportPipeFixture, daemonIgnoredFixture} {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("%v (UPDATE_GOLDENS=1 regenerates)", err)
		}
		for i, line := range slices.Collect(strings.Lines(string(data))) {
			if len(line) > MaxLine {
				t.Errorf("%s line %d is %d bytes, want at most MaxLine %d, newline included", path, i+1, len(line), MaxLine)
			}
			var f struct {
				V     *int   `json:"v"`
				Event string `json:"event"`
			}
			if err := json.Unmarshal([]byte(line), &f); err != nil {
				t.Fatalf("%s line %d: %v", path, i+1, err)
			}
			if f.V == nil || *f.V != 1 {
				t.Errorf(`%s line %d: "v" = %v, want 1`, path, i+1, f.V)
			}
			seen[f.Event] = true
		}
	}
	var got []string
	for ev := range seen {
		got = append(got, ev)
	}
	slices.Sort(got)
	if want := writerRecordEvents(t); !slices.Equal(got, want) {
		t.Errorf("fixture events = %v, writer emits %v", got, want)
	}
}

// writerRecordEvents parses the package's non-test source and returns the
// sorted, de-duplicated Event value of every emit(Record{Event: EventX, ...})
// call. An emit call of any other shape fails the test, so no record type
// escapes the guard.
func writerRecordEvents(t *testing.T) []string {
	t.Helper()
	fset := token.NewFileSet()
	pkgs, err := parser.ParseDir(fset, ".", func(fi fs.FileInfo) bool {
		return !strings.HasSuffix(fi.Name(), "_test.go")
	}, 0)
	if err != nil {
		t.Fatal(err)
	}
	consts := map[string]string{}
	var events []string
	for _, pkg := range pkgs {
		for _, f := range pkg.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.GenDecl:
					if n.Tok != token.CONST {
						break
					}
					for _, spec := range n.Specs {
						vs := spec.(*ast.ValueSpec)
						for i, v := range vs.Values {
							if lit, ok := v.(*ast.BasicLit); ok && lit.Kind == token.STRING && i < len(vs.Names) {
								consts[vs.Names[i].Name], _ = strconv.Unquote(lit.Value)
							}
						}
					}
				case *ast.CallExpr:
					if sel, ok := n.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "emit" {
						events = append(events, emitEventName(t, fset.Position(n.Pos()), n))
					}
				}
				return true
			})
		}
	}
	for i, name := range events {
		ev, ok := consts[name]
		if !ok {
			t.Fatalf("emit's Event %q is not a string constant in the package", name)
		}
		events[i] = ev
	}
	slices.Sort(events)
	return slices.Compact(events)
}

// emitEventName returns the identifier in call's Record{Event: <ident>}
// argument, failing the test when the call is not of that shape.
func emitEventName(t *testing.T, pos token.Position, call *ast.CallExpr) string {
	t.Helper()
	if len(call.Args) == 1 {
		if lit, ok := call.Args[0].(*ast.CompositeLit); ok {
			for _, el := range lit.Elts {
				kv, ok := el.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if k, ok := kv.Key.(*ast.Ident); ok && k.Name == "Event" {
					if id, ok := kv.Value.(*ast.Ident); ok {
						return id.Name
					}
				}
			}
		}
	}
	t.Fatalf("%s: emit must take one Record{Event: <constant>, ...} literal so the fixture guard sees its record type", pos)
	return ""
}

func renderReportPipeFixture(t *testing.T) []byte {
	t.Helper()
	return renderOverPipe(t, writeFixtureRecords)
}

// renderDaemonIgnoredFixture is the records the writer emits that the Daemon's
// reader drops, written by the real Reporter over a real pipe.
func renderDaemonIgnoredFixture(t *testing.T) []byte {
	t.Helper()
	return renderOverPipe(t, func(rep *Reporter) {
		rep.LimitWait(time.Date(2026, 3, 14, 14, 30, 0, 0, time.FixedZone("UTC+2", 2*60*60)))
		rep.LimitWait(time.Time{})
	})
}

// renderOverPipe returns the bytes write sends through a Reporter on a real
// pipe.
func renderOverPipe(t *testing.T, write func(*Reporter)) []byte {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	t.Cleanup(func() { w.Close() })
	var stderr bytes.Buffer
	rep := FromEnv(getenvFor(map[string]string{"SPINDRIFT_REPORT_FD": fmt.Sprint(int(w.Fd()))}), &stderr)
	if rep == nil {
		t.Fatalf("FromEnv returned nil: %s", stderr.String())
	}
	write(rep)
	w.Close()

	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func writeFixtureRecords(rep *Reporter) {
	issue := dispatchkey.Issue("4242")
	const rid = "work:4242@2026-03-14T09:26:53.000Z"
	const pr = "https://github.com/example/repo/pull/77"
	rep.Box(issue, PhaseInitial, ".spindrift/logs/issue-4242.log", rid)
	rep.Box(issue, PhaseFixPass(1), ".spindrift/logs/issue-4242-fix-1.log", rid)
	rep.Box(issue, PhaseConflictResolve, ".spindrift/logs/issue-4242-conflict.log", rid)
	rep.Box(dispatchkey.Issue("4243"), PhaseRecover, "", "")
	rep.Model(issue, "claude-sonnet-5-5", "main")
	rep.CIWait(issue, pr, "")
	rep.CIWait(issue, pr, "https://github.com/example/repo/actions/runs/9001")
	rep.Settled(issue, "complete", "merged", "merged after one fix pass", pr, rid)
	rep.RecoverSettled(dispatchkey.Issue("4244"), OutcomeReleased, "dispatchable", "released", "released: no PR and no fix to salvage", "", "")
	rep.ImageBuild(ImageBuildStarted)
	rep.ImageBuild(ImageBuildFinished)

	butler := dispatchkey.Chore("tidy")
	rep.Box(butler, PhaseInitial, ".spindrift/logs/chore-tidy.log", "butler:tidy@2026-03-14T09:30:00.000Z")
	rep.NotDue(butler, NextDue{At: time.Date(2026, 3, 14, 12, 0, 0, 1, time.UTC)})
	rep.NotDue(butler, NextDue{OnTipMove: true})
	rep.Settled(dispatchkey.LedgerChore(dispatchkind.Security, "audit"), "failed", "chore-failed", "audit found no actionable class", "", "")
}

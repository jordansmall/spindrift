package driverrows_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorsandbox"
	"spindrift.dev/launcher/internal/connectorsandbox/connectorsandboxtest"
	"spindrift.dev/launcher/internal/driver"
	"spindrift.dev/launcher/internal/driver/driverkit"
	"spindrift.dev/launcher/internal/driver/driverrows"
)

const fixturesEnv = "SPINDRIFT_CONNECTOR_FIXTURES_DIR"

// fixtureWasm returns the path of a compiled fixture Connector, skipping the
// test when the fixtures dir is not provided.
func fixtureWasm(t *testing.T, name string) string {
	t.Helper()
	dir := os.Getenv(fixturesEnv)
	if dir == "" {
		t.Skipf("%s is unset; it names the dir holding the fixture Connector .wasm files", fixturesEnv)
	}
	return filepath.Join(dir, name)
}

func rows(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// generated is the Descriptor the generated table holds for name.
func generated(t *testing.T, name string) driver.Descriptor {
	t.Helper()
	d, ok := driver.NewSet().DescriptorFor(name)
	if !ok {
		t.Fatalf("%s has no generated Descriptor", name)
	}
	return d
}

// inProcess is the Launcher's sandbox seam backed by the in-process engine.
var inProcess driverrows.Loader = connectorsandboxtest.InProcess().Load

// hosted is the Launcher's Set for raw, Connectors loaded
// through the in-process engine.
func hosted(t *testing.T, raw json.RawMessage) *driver.Set {
	t.Helper()
	return hostedVia(t, raw, inProcess)
}

// hostedVia is hosted with load as the sandbox seam.
func hostedVia(t *testing.T, raw json.RawMessage, load driverrows.Loader) *driver.Set {
	t.Helper()
	r, err := driverrows.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return r.Hosted(load)
}

// parseFile reads raw back through the Box's row file.
func parseFile(t *testing.T, raw json.RawMessage) (driverrows.Rows, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "rows.json")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	return driverrows.ReadFile(path)
}

// box is the Box's Set for raw: read from a row file, which gates on the
// first-party mark.
func box(t *testing.T, raw json.RawMessage) *driver.Set {
	t.Helper()
	r, err := parseFile(t, raw)
	if err != nil {
		t.Fatal(err)
	}
	return r.InProcess()
}

func TestNoRowsChangeNothing(t *testing.T) {
	t.Parallel()
	base := driver.NewSet()
	r, err := driverrows.ReadFile("")
	if err != nil {
		t.Fatal(err)
	}
	sets := map[string]*driver.Set{"file": r.InProcess()}
	for name, raw := range map[string]json.RawMessage{"nil": nil, "empty": {}} {
		r, err := driverrows.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		sets[name] = r.Hosted(nil)
	}
	for name, s := range sets {
		if got, want := s.Names(), base.Names(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: Names() = %v, want %v", name, got, want)
		}
		got, _ := s.CredentialRules("opencode")
		if want, _ := base.CredentialRules("opencode"); !reflect.DeepEqual(got, want) {
			t.Errorf("%s: opencode CredentialRules = %v, want %v", name, got, want)
		}
	}
}

func TestHostedLoadsConnectorDriverLazily(t *testing.T) {
	t.Parallel()
	wasm := fixtureWasm(t, "driver.wasm")
	s := hosted(t, rows(t, []map[string]any{{
		"name":   "fixture",
		"module": wasm,
		"credentials": []map[string]any{
			{"env": []string{"FIXTURE_KEY"}, "modelPrefix": "fx/", "remedy": "set FIXTURE_KEY"},
		},
	}}))
	d, err := s.New("fixture")
	if err != nil {
		t.Fatal(err)
	}
	ev, err := d.ResultEvent("hi")
	if err != nil {
		t.Fatal(err)
	}
	if want := "result hi\n"; string(ev) != want {
		t.Errorf("ResultEvent = %q, want %q", ev, want)
	}
	rules, ok := s.CredentialRules("fixture")
	want := []driver.CredentialRule{{Env: []string{"FIXTURE_KEY"}, ModelPrefix: "fx/", Remedy: "set FIXTURE_KEY"}}
	if !ok || !reflect.DeepEqual(rules, want) {
		t.Errorf("CredentialRules(fixture) = %v, %v; want %v", rules, ok, want)
	}
}

func TestReadFileReadsDocument(t *testing.T) {
	t.Parallel()
	wasm := fixtureWasm(t, "driver.wasm")
	doc := rows(t, []map[string]any{{"name": "filefixture", "module": wasm, "firstParty": true}})
	if !box(t, doc).Has("filefixture") {
		t.Fatal("the Box's Set registered no Driver")
	}
	if _, err := driverrows.ReadFile(filepath.Join(t.TempDir(), "absent.json")); err == nil {
		t.Error("ReadFile of a missing file succeeded")
	}
}

func TestNameMismatchFailsOnNew(t *testing.T) {
	t.Parallel()
	wasm := fixtureWasm(t, "driver.wasm")
	s := hosted(t, rows(t, []map[string]any{{"name": "other", "module": wasm}}))
	_, err := s.New("other")
	if err == nil || !strings.Contains(err.Error(), "other") {
		t.Errorf("New(other) = %v, want an error naming the Driver", err)
	}
}

func TestParseRejectsUnknownKey(t *testing.T) {
	t.Parallel()
	if _, err := driverrows.Parse(json.RawMessage(`[{"name":"x","bogus":1}]`)); err == nil {
		t.Error("an unknown key was accepted")
	}
}

func TestParseRejectsModulelessUnknownDriver(t *testing.T) {
	t.Parallel()
	_, err := driverrows.Parse(json.RawMessage(`[{"name":"nomodule"}]`))
	if err == nil || !strings.Contains(err.Error(), "nomodule") {
		t.Errorf("Parse = %v, want an error naming nomodule", err)
	}
}

func TestParseValidatesWholeBeforeAnyRowApplies(t *testing.T) {
	t.Parallel()
	r, err := driverrows.Parse(json.RawMessage(`[{"name":"early","module":"/x.wasm"},{"name":"nomodule"}]`))
	if err == nil {
		t.Fatal("Parse succeeded")
	}
	if r.Hosted(nil).Has("early") {
		t.Error("a row registered before the bad row was reached")
	}
}

func TestParseRejectsDuplicateRowNames(t *testing.T) {
	t.Parallel()
	_, err := driverrows.Parse(json.RawMessage(`[{"name":"dup","module":"/a.wasm"},{"name":"dup","module":"/b.wasm"}]`))
	if err == nil || !strings.Contains(err.Error(), "dup") {
		t.Errorf("Parse = %v, want a duplicate-row error naming dup", err)
	}
}

func TestBoxRefusesToLoadConnectorDriverNotFirstParty(t *testing.T) {
	t.Parallel()
	s := box(t, rows(t, []map[string]any{{"name": "outsider", "module": "/m/outsider.wasm"}}))
	if !s.Has("outsider") {
		t.Fatal("the Box's Set registered no Driver for the unmarked row")
	}
	_, err := s.New("outsider")
	if !errors.Is(err, driverrows.ErrNotFirstParty) || !strings.Contains(err.Error(), "outsider") {
		t.Fatalf("New(outsider) = %v, want ErrNotFirstParty naming outsider", err)
	}
}

func TestBoxLoadsFirstPartyConnectorDriver(t *testing.T) {
	t.Parallel()
	wasm := fixtureWasm(t, "driver.wasm")
	s := box(t, rows(t, []map[string]any{{"name": "fixture", "module": wasm, "firstParty": true}}))
	d, err := s.New("fixture")
	if err != nil {
		t.Fatal(err)
	}
	if ev, err := d.ResultEvent("hi"); err != nil || string(ev) != "result hi\n" {
		t.Errorf("ResultEvent = %q, %v", ev, err)
	}
}

func TestHostedAcceptsConnectorDriverNotFirstParty(t *testing.T) {
	t.Parallel()
	s := hosted(t, rows(t, []map[string]any{{"name": "outsider", "module": "/m/outsider.wasm"}}))
	if !s.Has("outsider") {
		t.Error("Hosted registered no Driver, want the Launcher to carry no first-party gate")
	}
}

// claude, opencode and pi are all Connector-hosted, so a Connector that cannot
// load fails the run with a named error and nothing falls back.
func TestHostedConnectorLoadFailureFailsNewWithoutFallback(t *testing.T) {
	t.Parallel()
	for _, driverName := range []string{"claude", "opencode", "pi"} {
		desc := generated(t, driverName)
		notWasm := filepath.Join(t.TempDir(), driverName+".wasm")
		if err := os.WriteFile(notWasm, []byte("not wasm"), 0o600); err != nil {
			t.Fatal(err)
		}
		for name, module := range map[string]string{
			"missing module":   filepath.Join(t.TempDir(), "absent.wasm"),
			"module not valid": notWasm,
		} {
			raw := rows(t, []driverrows.Row{{Descriptor: desc, Module: module, FirstParty: true}})
			for path, build := range map[string]func() *driver.Set{
				"host": func() *driver.Set { return hosted(t, raw) },
				"box":  func() *driver.Set { return box(t, raw) },
			} {
				t.Run(driverName+"/"+name+"/"+path, func(t *testing.T) {
					t.Parallel()
					s := build()
					d, err := s.New(driverName)
					if err == nil || !strings.Contains(err.Error(), `DRIVER "`+driverName+`"`) {
						t.Fatalf("New(%s) = %v, %v, want the load failure naming DRIVER %q", driverName, d, err, driverName)
					}
				})
			}
		}
	}
}

// The module is read but never compiled: the Launcher refuses before any
// in-process load, so a row it cannot sandbox fails closed rather than loading
// in its own address space.
func TestHostedLoadFailsClosedWithNoSandbox(t *testing.T) {
	t.Parallel()
	module := filepath.Join(t.TempDir(), "outsider.wasm")
	if err := os.WriteFile(module, []byte("not wasm"), 0o600); err != nil {
		t.Fatal(err)
	}
	r, err := driverrows.Parse(rows(t, []map[string]any{{"name": "outsider", "module": module, "firstParty": true}}))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.Hosted(nil).New("outsider"); !errors.Is(err, connectorsandbox.ErrNoConnectorSandbox) {
		t.Fatalf("New(outsider) = %v, want ErrNoConnectorSandbox", err)
	}
}

// A first-party row's load reaches the in-process engine, which rejects the
// module, not the sandbox seam, which the Box has none of.
func TestBoxFirstPartyLoadBypassesTheSandbox(t *testing.T) {
	t.Parallel()
	module := filepath.Join(t.TempDir(), "first.wasm")
	if err := os.WriteFile(module, []byte("not wasm"), 0o600); err != nil {
		t.Fatal(err)
	}
	s := box(t, rows(t, []map[string]any{{"name": "first", "module": module, "firstParty": true}}))
	_, err := s.New("first")
	if err == nil || errors.Is(err, connectorsandbox.ErrNoConnectorSandbox) || !strings.Contains(err.Error(), "load module") {
		t.Fatalf("New(first) = %v, want the in-process engine's rejection of the module", err)
	}
}

// A previous-minor Driver is refused at the handshake, and the error names the
// Driver row so an operator knows which one to rebuild.
func TestFirstPartyPreviousMinorDriverIsRefusedByName(t *testing.T) {
	t.Parallel()
	module := fixtureWasm(t, "previous-driver.wasm")
	s := box(t, rows(t, []map[string]any{{"name": "stale", "module": module, "firstParty": true}}))
	_, err := s.New("stale")
	if !errors.Is(err, connectorhost.ErrProtocolUnsupported) || !strings.Contains(err.Error(), `driver "stale"`) {
		t.Fatalf("New(stale) = %v, want ErrProtocolUnsupported naming the driver", err)
	}
}

// A Driver Connector's decode failure warns once on stderr, naming the row's
// Driver. It swaps os.Stderr, which the loader reads, so it is not parallel.
func TestDecodeFailureWarnsOnStderrNamingTheDriver(t *testing.T) {
	module := fixtureWasm(t, "driver.wasm")
	var conn *connectorhost.Connector
	s := hostedVia(t, rows(t, []map[string]any{{"name": "fixture", "module": module}}),
		func(ctx context.Context, wasm []byte) (*connectorhost.Connector, error) {
			c, err := inProcess(ctx, wasm)
			conn = c
			return c, err
		})

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pr.Close(); _ = pw.Close() }) // pw is closed once already on success
	stderr := os.Stderr
	os.Stderr = pw
	t.Cleanup(func() { os.Stderr = stderr })
	d, err := s.New("fixture")
	os.Stderr = stderr
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(t.Context()); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "log")
	if err := os.WriteFile(log, []byte("a\nb\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := d.RenderTranscript(log, driverkit.RenderOptions{}); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	out, err := io.ReadAll(pr)
	if err != nil {
		t.Fatal(err)
	}
	var warnings []string
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "WARNING:") {
			warnings = append(warnings, l)
		}
	}
	if len(warnings) != 1 || !strings.Contains(warnings[0], `driver "fixture"`) {
		t.Errorf("stderr = %q, want exactly one WARNING naming driver \"fixture\"", out)
	}
}

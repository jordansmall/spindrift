package main

import (
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/inputdoc"
	"spindrift.dev/launcher/internal/promptassembly"
)

// TestEnvReadGuard is the one table of inputs the env-read guard
// accepts or rejects; without the accepted rows a scanner that found no reads
// would pass. A `'` in a source stands for a backquote.
func TestEnvReadGuard(t *testing.T) {
	const reason = "why"
	// The root package is dir "."; its keys read "main.<Func>".
	root := func(files ...string) map[string]map[string]string {
		m := map[string]string{}
		for i, f := range files {
			m[string(rune('a'+i))+".go"] = f
		}
		return map[string]map[string]string{".": m}
	}
	const pkgK = `package k
const Name = "KPKG"
`
	cases := []struct {
		name  string
		pkgs  map[string]map[string]string
		known []string
		allow map[string]string
		dyn   map[string]string
		want  []string // substrings, one per expected problem
	}{
		{
			name: "every constant form resolves to its value",
			pkgs: map[string]map[string]string{
				".": {
					"a.go": `package main
import (
	"os"
	"spindrift.dev/launcher/internal/k"
	kk "spindrift.dev/launcher/internal/k"
)
const sameFile = "SAME"
func f(getenv func(string) string, r *T) {
	os.Getenv("LIT")
	os.Getenv('RAW')
	os.LookupEnv(sameFile)
	os.Getenv(otherFile)
	os.Getenv(k.Name)
	os.Getenv(kk.Name + "_" + sameFile)
	getenv("GOT")
	r.getenv(row)
}`,
					"b.go": `package main
const otherFile = "OTHER"
`,
				},
				"internal/k": {"k.go": pkgK},
			},
			allow: map[string]string{
				"LIT": reason, "RAW": reason, "SAME": reason, "OTHER": reason,
				"KPKG": reason, "KPKG_SAME": reason, "GOT": reason,
			},
		},
		{
			name: "aliased os import still reads",
			pkgs: root(`package main
import o "os"
func f() { o.Getenv("X") }`),
			want: []string{`"X" is neither a known name`},
		},
		{
			name: "unregistered constant name",
			pkgs: root(`package main
import "os"
const c = "NEW_KNOB"
func f() { os.Getenv(c) }`),
			want: []string{`a.go:4:12: env read of "NEW_KNOB" is neither a known name`},
		},
		{
			name: "non-constant name outside a listed function",
			pkgs: root(`package main
import "os"
func f(name string) { os.Getenv(name) }`),
			want: []string{"a.go:3:23: dynamic env read in main.f"},
		},
		{
			name: "local var shadows a package constant",
			pkgs: root(`package main
import "os"
func f(x string) { N := x; os.Getenv(N) }`, `package main
const N = "N"
`),
			known: []string{"N"},
			want:  []string{"main.f"},
		},
		{
			name: "call result and field are not constants",
			pkgs: root(`package main
import "os"
func f(r T) { os.Getenv(r.name); os.Getenv(g()) }`),
			want: []string{"main.f", "main.f"},
		},
		{
			name: "os.Getenv passed as a value outside a listed function",
			pkgs: root(`package main
import "os"
func f() { bound(os.Getenv, "X") }`),
			known: []string{"X"},
			want:  []string{"main.f"},
		},
		{
			name: "listed functions cover value, func literal, method and var",
			pkgs: root(`package main
import "os"
func f() { bound(os.Getenv) }
func g() { h := func(n string) string { return os.Getenv(n) }; _ = h }
func (t *T) M(n string) { os.LookupEnv(n) }
var v = os.Getenv
`),
			dyn: map[string]string{"main.f": reason, "main.g": reason, "main.T.M": reason, "main.v": reason},
		},
		{
			name: "generic receiver keys by its type name",
			pkgs: root(`package main
import "os"
func (s *S[T]) M(n string) { os.Getenv(n) }
func (s S[K, V]) N(n string) { os.Getenv(n) }`),
			dyn: map[string]string{"main.S.M": reason, "main.S.N": reason},
		},
		{
			name: "var block keys each read to its own spec",
			pkgs: root(`package main
import "os"
var (
	first  = 1
	second = os.Getenv
	a, b   = 1, os.Getenv
)`),
			dyn: map[string]string{"main.second": reason, "main.b": reason},
		},
		{
			name: "subdirectory key carries its path",
			pkgs: map[string]map[string]string{"internal/x": {"x.go": `package x
import "os"
func f(n string) { os.Getenv(n) }`}},
			want: []string{"internal/x.f"},
		},
		{
			name:  "allow-list entry nothing reads",
			pkgs:  root(`package main`),
			allow: map[string]string{"DEAD": reason},
			want:  []string{`allow-list entry "DEAD"`},
		},
		{
			name: "dynamic site with no dynamic read",
			pkgs: root(`package main
import "os"
func f() { os.Getenv("X") }`),
			known: []string{"X"},
			dyn:   map[string]string{"main.f": reason},
			want:  []string{`dynamic site "main.f"`},
		},
		{
			name: "dynamic site without a reason",
			pkgs: root(`package main
import "os"
func f(n string) { os.Getenv(n) }`),
			dyn:  map[string]string{"main.f": ""},
			want: []string{`dynamic site "main.f": empty reason`},
		},
		{
			name: "allow-list entry without a reason",
			pkgs: root(`package main
import "os"
func f() { os.Getenv("X") }`),
			allow: map[string]string{"X": ""},
			want:  []string{`allow-list entry "X": empty reason`},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			for _, files := range tc.pkgs {
				for n, src := range files {
					files[n] = strings.ReplaceAll(src, "'", "`")
				}
			}
			known := map[string]bool{}
			for _, k := range tc.known {
				known[k] = true
			}
			reads, err := scanEnvReads(tc.pkgs)
			if err != nil {
				t.Fatal(err)
			}
			got := envReadProblems(reads, known, tc.allow, tc.dyn)
			if len(got) != len(tc.want) {
				t.Fatalf("problems %q, want one matching each of %q", got, tc.want)
			}
			for _, w := range tc.want {
				found := false
				for _, g := range got {
					found = found || strings.Contains(g, w)
				}
				if !found {
					t.Errorf("no problem contains %q in %q", w, got)
				}
			}
		})
	}
}

// TestLauncherEnvReadsAreKnown is the Source guard over the real tree: every
// env read in non-test cmd/launcher source names a schema knob, a secret knob,
// a Box env name, or an allow-listed non-knob, and every read whose name is
// not a constant sits in a function listed with where its names come from.
func TestLauncherEnvReadsAreKnown(t *testing.T) {
	known := map[string]bool{}
	for _, f := range inputdoc.SchemaFlags {
		known[f.Env] = true
	}
	for _, k := range inputdoc.SecretKnobs {
		known[k.Env] = true
	}
	for _, n := range promptassembly.BoxEnvVarNames {
		known[n] = true
	}
	reads, err := scanEnvTree(".")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range envReadProblems(reads, known, nonKnobEnvNames, dynamicEnvReadSites) {
		t.Error(p)
	}
}

// nonKnobEnvNames are names the launcher reads that are not operator-facing
// schema knobs, Box env names or secret knobs, each with why it is read.
var nonKnobEnvNames = map[string]string{
	"HOME":    "ambient process environment",
	"PATH":    "ambient process environment",
	"GH_HOST": "gh CLI host override",

	"GITHUB_OUTPUT": "GitHub Actions step-output file (issue #6611)",
	"GOMAXPROCS":    "a user value outranks the Box programs' own bound (issue #7944)",

	"GOPRIVATE":   "Go ecosystem proxy setting forwarded as-is",
	"GONOPROXY":   "Go ecosystem proxy setting forwarded as-is",
	"GONOSUMDB":   "Go ecosystem proxy setting forwarded as-is",
	"GOSUMDB":     "Go ecosystem proxy setting forwarded as-is",
	"GOTOOLCHAIN": "Go ecosystem proxy setting forwarded as-is",

	"YARN_UNSAFE_HTTP_WHITELIST": "an operator's yarn berry whitelist, extended by the yarn Strategy (issue #6408)",

	"SPINDRIFT_SKIP_LATE_MERGE_SWEEP": "operator-set \"1\" skips a dispatch run's end-of-run late-merge sweep; not a schema knob, as the resolver rejects any non-secret schema row's env name set in the environment (issue #8455)",

	"SPINDRIFT_REPORT_FD":                  "launcher-internal: report FD handed to a child",
	"SPINDRIFT_DAEMON_PROGRAM":             "launcher-internal: daemon wrapper's own program path",
	"SPINDRIFT_DRIVER_WARNED":              "launcher-internal: daemon-set marker on children (issue #5050)",
	"SPINDRIFT_DAEMON_POOL_CHILD":          "launcher-internal: daemon-set marker on pool children, the daemon owns the late-merge sweep (issue #7342)",
	"SPINDRIFT_BWRAP_NETNS_PROBE":          "launcher-internal: set on the launcher's own re-exec under pasta by the bwrap probe (issue #5983)",
	"SPINDRIFT_SEAM_FIXTURES_DIR":          "test-only override read by internal/seamtest (issue #4280)",
	"SPINDRIFT_CONNECTOR_FIXTURES_DIR":     "test-only override read by internal/fixturebuild (issue #6794)",
	"SPINDRIFT_CONNECTOR_HOST":             "test-only override read by internal/fixturebuild (issue #7013)",
	"SPINDRIFT_CONNECTOR_HOST_ESCAPEPROBE": "test-only override read by internal/fixturebuild (issue #7017)",
	"UPDATE_GOLDENS":                       "test-only regen switch read by internal/golden (issue #4781)",
	"SPINDRIFT_BACKEND_CONNECTOR_WASM":     "nix/quickstart.nix wrapper's baked github Connector (issue #6884)",
	"SPINDRIFT_BACKEND_CONNECTOR_ROUTES":   "nix/quickstart.nix wrapper's baked github Route table (issue #6884)",
	"SPINDRIFT_BACKEND_CONNECTOR_SCRIPT":   "test-only scripted answers read by internal/connectorconformance (issue #7419)",
	"REGISTRY_PROXY_TCP_SECRET":            "launcher-minted, read by driver-exec registry helpers",
	"SIGNAL_SOCKET_ENDPOINT":               "launcher-minted, read by driver-exec signal helper",
	"SIGNAL_SOCKET_SECRET":                 "launcher-minted, read by driver-exec signal helper",
	"CHORE_REQUIRE_METRIC":                 "launcher-forwarded per Chore, read by driver-exec signal issue-intent",
	"REGISTRY_PROXY_MANIFEST":              "launcher-minted, read by box via internal/bindregistry",

	"SECRET_CMD":         "naming-convention fallback for --secret-cmd, not a registered knob",
	"DRIVER":             "ambient fallback when no document bakes a Driver (ADR 0064)",
	"NIX_STORE_WRITABLE": "Box-side env the bwrap runner exports, read by box/configure.go",
}

// dynamicEnvReadSites lists, by "<dir>.<Func>" key, each function that reads
// an env var whose name is not a constant, and where those names come from. A
// func-value pass names where the reader goes instead.
var dynamicEnvReadSites = map[string]string{
	"box.envLookup":                  "name is the backend knob a Strategy asks for, through backendkit.Lookup",
	"box.withDirDefaults":            "name is the orDefault argument; every caller passes a literal directory knob",
	"box.checkEnvGuards":             "name is a literal handed to set/require, or the keyed name ISSUE_NUMBER or CHORE_NAME by DISPATCH_KEYING; all are Box env names",
	"box.main":                       "os.Getenv handed to bindregistry.WarnStaleLockfiles and to the Box's Getenv dependency, which reads the Box env names through it",
	"box.realRegistryDeps":           "os.Getenv handed to runtimetrust.Apply (row Var names) and bindregistry.BindHomes (row HomeEnvVar names)",
	"daemon.childEnvValue":           "key is whatever knob a registered Strategy reads through backendkit.Lookup",
	"daemon.resolveChildSharedKnobs": "names are the dispatchkind.LedgerKnobs of each kind row",
	"daemon.warnStrippedChildEnv":    "keys are the child env names the daemon stripped, passed by its caller",

	"main.parseFlags":                "knob.Env from inputdoc.SecretKnobs, plus their _CMD form",
	"main.applySecretCmdFallback":    "knob.Env from inputdoc.SecretKnobs",
	"main.secretRequiredThisRun":     "os.Getenv handed to a secret rule's Satisfied, which reads the credential names the rule lists",
	"main.launcherKnobSource.Secret": "env is a secret knob name from inputdoc.SecretKnobs",
	"main.mainRun":                   "os.Getenv handed to report.FromEnv, which reads SPINDRIFT_REPORT_FD",
	"main.removedKnobsCheck":         "k.env ranges over the removedKnobs table",
	"main.sourceHolds":               "env is the removed-knob name sourceHolds is asked about",

	"internal/backend/backendrows.Row.Authorizer": "row.CredentialEnv and row.IdentityEnv of the backend row (lib/backend-rows)",
	"internal/backend/backendrows.Load":           "os.Getenv is the default getenv, which Row.Authorizer reads the row's credential names through",

	"internal/bindregistry.resolveHomeConfigPath":           "hc.HomeEnvVar of the ecosystem row's home config",
	"internal/bindregistry.applyRepoAwareHomeConfigs":       "os.Getenv handed to resolveHomeConfigPath, which reads the row's HomeEnvVar",
	"internal/bindregistry.envRefPlaceholderExportsForRows": "os.LookupEnv handed to envRefPlaceholders, which reads the env names the row's lockfile refs name",

	"internal/connectorforge/connectorforgetest.useGitEnv": "k ranges over the fixed git identity and GIT_CONFIG_GLOBAL set it saves and restores",
	"internal/credresolver.execCredentialEnv":              "k ranges over execCredentialEnvAllowlist, the names a credential helper may inherit",
	"internal/credresolver.envResolver.Peek":               "r.name is the registry proxy credential env var a row names",
	"internal/credsource.env.Value":                        "the env type is a credential env var name carried by a row",
	"internal/dispatch.buildBoxEnv":                        "default ResolveEnv reads whichever BoxEnvVars name the Box env builder asks for",
	"internal/dispatch.Dispatch.UsageReport":               "default ResolveEnv reads whichever BoxEnvVars name the usage report asks for",
	"internal/fixturebuild.HostedConnectorWasm":            "envVar is SPINDRIFT_<NAME>_CONNECTOR_WASM, formatted from the Driver name",
	"internal/forge/github.Host":                           "os.Getenv handed to HostFrom, which reads GH_HOST",
	"internal/gomaxprocs.Bound":                            "os.Getenv handed to bound, which reads GOMAXPROCS",
	"internal/homelayout.WriteEnvFiles":                    "f.Env of the env-file rows to write",
	"internal/inputdoc.Document.Lookup":                    "envVar is the daemon knob a caller looks up",
	"internal/rowcredential.Resolution.lookup":             "env is the credential env name of a backend row",
	"internal/runtimetrust.Apply":                          "a.Var of each runtimetrust.Table artifact",
	"internal/seamtest.loadConfig":                         "env is the per-tool config env var configEnv derives from the tool name",
	"internal/seamtest.recordEnv":                          "k ranges over PodmanConfig.EnvKeys, the keys a test asked to record",

	"quickstart.main":                      "os.Getenv handed to decodeBakedGithubRow, which reads SPINDRIFT_BACKEND_CONNECTOR_WASM and _ROUTES",
	"quickstart.hostEnvironment.LookupEnv": "key is whatever env name the quickstart flow asks the host for",
	"quickstart.hostEnvironment.Getenv":    "key is whatever env name the quickstart flow asks the host for",
}

const launcherModule = "spindrift.dev/launcher"

// envRead is one env read found in source. Func is the enclosing top-level
// declaration, keyed "<dir>.<Func>", "<dir>.<Recv>.<Method>" or, for a
// package-level var, "<dir>.<var>"; dir is relative to cmd/launcher ("main"
// for the root package). Name is meaningful only when Dynamic is false.
type envRead struct {
	Pos     string
	Func    string
	Name    string
	Dynamic bool
}

// envFile is one parsed file's import names, so a const's value expression
// resolves in the file that declares it.
type envFile struct {
	imports map[string]string // import name -> dir under cmd/launcher
	osName  string
}

type envConst struct {
	expr ast.Expr
	file *envFile
}

// envScanner resolves names parse-only: go/parser binds identifiers per file,
// so a package const declared in a sibling file needs the per-dir pkgConsts map.
type envScanner struct {
	pkgConsts map[string]map[string]envConst
}

// resolve returns the string value of e when it is a compile-time constant.
func (s *envScanner) resolve(e ast.Expr, dir string, f *envFile, depth int) (string, bool) {
	if depth > 20 {
		return "", false
	}
	switch e := e.(type) {
	case *ast.BasicLit:
		if e.Kind != token.STRING {
			return "", false
		}
		v, err := strconv.Unquote(e.Value)
		return v, err == nil
	case *ast.ParenExpr:
		return s.resolve(e.X, dir, f, depth+1)
	case *ast.BinaryExpr:
		if e.Op != token.ADD {
			return "", false
		}
		x, ok := s.resolve(e.X, dir, f, depth+1)
		if !ok {
			return "", false
		}
		y, ok := s.resolve(e.Y, dir, f, depth+1)
		return x + y, ok
	case *ast.Ident:
		if e.Obj != nil {
			spec, ok := e.Obj.Decl.(*ast.ValueSpec)
			if e.Obj.Kind != ast.Con || !ok {
				return "", false
			}
			i := slices.IndexFunc(spec.Names, func(n *ast.Ident) bool { return n.Name == e.Name })
			if i < 0 || i >= len(spec.Values) {
				return "", false
			}
			return s.resolve(spec.Values[i], dir, f, depth+1)
		}
		c, ok := s.pkgConsts[dir][e.Name]
		if !ok {
			return "", false
		}
		return s.resolve(c.expr, dir, c.file, depth+1)
	case *ast.SelectorExpr:
		id, ok := e.X.(*ast.Ident)
		if !ok || id.Obj != nil {
			return "", false
		}
		target, ok := f.imports[id.Name]
		if !ok {
			return "", false
		}
		c, ok := s.pkgConsts[target][e.Sel.Name]
		if !ok {
			return "", false
		}
		return s.resolve(c.expr, target, c.file, depth+1)
	}
	return "", false
}

// scanEnvReads finds every env read in pkgs (dir -> file name -> source). A
// read is os.Getenv or os.LookupEnv called, or a call of a bare identifier
// named getenv (a func-typed parameter); os.Getenv or os.LookupEnv used as a
// value is a dynamic read. An os.Environ snapshot, which mostly hands the whole
// environment to a child, is not an env read here.
func scanEnvReads(pkgs map[string]map[string]string) ([]envRead, error) {
	type parsed struct {
		dir  string
		file *ast.File
		info *envFile
	}
	fset := token.NewFileSet()
	s := &envScanner{pkgConsts: map[string]map[string]envConst{}}
	var all []parsed
	for _, dir := range slices.Sorted(maps.Keys(pkgs)) {
		s.pkgConsts[dir] = map[string]envConst{}
		for _, name := range slices.Sorted(maps.Keys(pkgs[dir])) {
			file, err := parser.ParseFile(fset, path.Join(dir, name), pkgs[dir][name], 0)
			if err != nil {
				return nil, err
			}
			info := &envFile{imports: map[string]string{}}
			for _, imp := range file.Imports {
				p, _ := strconv.Unquote(imp.Path.Value)
				local := path.Base(p)
				if imp.Name != nil {
					local = imp.Name.Name
				}
				if p == "os" {
					info.osName = local
				}
				if rel, ok := strings.CutPrefix(p, launcherModule+"/"); ok {
					info.imports[local] = rel
				}
			}
			for _, d := range file.Decls {
				gd, ok := d.(*ast.GenDecl)
				if !ok || gd.Tok != token.CONST {
					continue
				}
				for _, sp := range gd.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, n := range vs.Names {
						if i < len(vs.Values) {
							s.pkgConsts[dir][n.Name] = envConst{vs.Values[i], info}
						}
					}
				}
			}
			all = append(all, parsed{dir, file, info})
		}
	}

	var reads []envRead
	for _, p := range all {
		dirKey := p.dir
		if dirKey == "." {
			dirKey = "main"
		}
		isOS := func(e ast.Expr) bool {
			sel, ok := e.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "Getenv" && sel.Sel.Name != "LookupEnv") {
				return false
			}
			id, ok := sel.X.(*ast.Ident)
			return ok && p.info.osName != "" && id.Name == p.info.osName
		}
		// unit is one keyed region of source: a function, or one var value.
		type unit struct {
			key  string
			node ast.Node
		}
		var units []unit
		for _, d := range p.file.Decls {
			switch d := d.(type) {
			case *ast.FuncDecl:
				key := dirKey + "." + d.Name.Name
				if d.Recv != nil && len(d.Recv.List) == 1 {
					rt := d.Recv.List[0].Type
					if st, ok := rt.(*ast.StarExpr); ok {
						rt = st.X
					}
					switch x := rt.(type) {
					case *ast.IndexExpr:
						rt = x.X
					case *ast.IndexListExpr:
						rt = x.X
					}
					if id, ok := rt.(*ast.Ident); ok {
						key = dirKey + "." + id.Name + "." + d.Name.Name
					}
				}
				units = append(units, unit{key, d})
			case *ast.GenDecl:
				if d.Tok != token.VAR {
					continue
				}
				for _, sp := range d.Specs {
					vs := sp.(*ast.ValueSpec)
					for i, v := range vs.Values {
						// A lone multi-value call keys to the spec's first name.
						name := vs.Names[0]
						if len(vs.Values) == len(vs.Names) {
							name = vs.Names[i]
						}
						units = append(units, unit{dirKey + "." + name.Name, v})
					}
				}
			}
		}
		for _, u := range units {
			key := u.key
			callees := map[ast.Expr]bool{}
			ast.Inspect(u.node, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					callees[n.Fun] = true
					if id, ok := n.Fun.(*ast.Ident); (!isOS(n.Fun) && !(ok && id.Name == "getenv")) || len(n.Args) == 0 {
						return true
					}
					name, isConst := s.resolve(n.Args[0], p.dir, p.info, 0)
					reads = append(reads, envRead{Pos: fset.Position(n.Pos()).String(), Func: key, Name: name, Dynamic: !isConst})
				case *ast.SelectorExpr:
					if isOS(n) && !callees[n] {
						reads = append(reads, envRead{Pos: fset.Position(n.Pos()).String(), Func: key, Dynamic: true})
					}
				}
				return true
			})
		}
	}
	return reads, nil
}

// scanEnvTree reads every non-test Go file under root, skipping testdata and
// dot dirs. Generated files stay in: boxenv_gen.go reads known Box names, and
// skipping generated code would leave a hole in a total rule.
func scanEnvTree(root string) ([]envRead, error) {
	pkgs := map[string]map[string]string{}
	err := walkOwnSource(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (d.Name() == "testdata" || strings.HasPrefix(d.Name(), ".")) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		raw, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, filepath.Dir(p))
		if err != nil {
			return err
		}
		dir := filepath.ToSlash(rel)
		if pkgs[dir] == nil {
			pkgs[dir] = map[string]string{}
		}
		pkgs[dir][d.Name()] = string(raw)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return scanEnvReads(pkgs)
}

// envReadProblems applies the total rule: every read names a known or
// allow-listed constant, or sits in a function listed in dyn. allow maps a
// non-knob name to why it is read; dyn maps a dynamic read site's key to why.
// Entries nothing reads, and entries without a reason, are problems too.
func envReadProblems(reads []envRead, known map[string]bool, allow, dyn map[string]string) []string {
	var out []string
	named := map[string]bool{}
	dynamicIn := map[string]bool{}
	for _, r := range reads {
		if r.Dynamic {
			dynamicIn[r.Func] = true
			if _, ok := dyn[r.Func]; !ok {
				out = append(out, fmt.Sprintf("%s: dynamic env read in %s, which is not a listed dynamic read site", r.Pos, r.Func))
			}
			continue
		}
		named[r.Name] = true
		if _, ok := allow[r.Name]; !known[r.Name] && !ok {
			out = append(out, fmt.Sprintf("%s: env read of %q is neither a known name nor in the allow-list", r.Pos, r.Name))
		}
	}
	for name, why := range allow {
		if !named[name] {
			out = append(out, fmt.Sprintf("allow-list entry %q: no env read names it", name))
		}
		if why == "" {
			out = append(out, fmt.Sprintf("allow-list entry %q: empty reason", name))
		}
	}
	for key, why := range dyn {
		if !dynamicIn[key] {
			out = append(out, fmt.Sprintf("dynamic site %q: no dynamic env read in it", key))
		}
		if why == "" {
			out = append(out, fmt.Sprintf("dynamic site %q: empty reason", key))
		}
	}
	slices.Sort(out)
	return out
}

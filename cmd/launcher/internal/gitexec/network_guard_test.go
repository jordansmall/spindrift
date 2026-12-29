package gitexec

import (
	"cmp"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// networkVerbs are the git subcommands that reach a remote.
var networkVerbs = []string{"clone", "fetch", "push", "ls-remote"}

// networkAllow is the one allow-list: sites that build a network verb but only
// ever against a local path. A site is "<file>:<enclosing func>:<verb>", so a
// different network verb in an exempt function is still flagged; a directory
// entry ending in "/" covers a test-support package. An entry matching no
// source fails the test, so a deleted or renamed site cannot leave a stale
// exemption behind.
var networkAllow = []allowEntry{
	{"internal/forge/bundlerelay/bundlerelay.go:PushBranch:fetch", "fetches the Box's local source dir into the scratch clone"},
	{"internal/forge/bundlerelay/bundlerelay.go:prepareBundleFetch:fetch", "fetches a bundle file from the outbox, a local path"},
	{"internal/forge/local/bundle.go:relayBundle:fetch", "fetches a bundle file from the outbox into the local repoPath"},
	{"internal/forge/local/bundle.go:rebaseLand:clone", "clones the local repoPath into a scratch dir"},
	{"internal/forge/local/bundle.go:rebaseLand:fetch", "fetches from a scratch dir into the local repoPath"},
	{"internal/forge/local/coderepo.go:SeedAccumulationRepo:push", "pushes into the local repoPath"},
	{"internal/forge/local/surface.go:SurfaceIntegrationBranch:fetch", "fetches from the local repoPath into the host checkout"},
	{"internal/boxclone/boxclone.go:Clone:clone", "clones the repo mounted into the Box, a local path"},
	{"internal/boxclone/boxclone.go:Clone:fetch", "fetches origin, the repo mounted into the Box, a local path"},
	{"internal/forge/forgetest/", "test-support fixtures over local bare repos"},
	{"internal/testutil/", "test-support fixtures over local bare repos"},
	{"internal/gitexec/gitexectest/", "test-support fixture seeding local bare repos it then serves"},
}

type allowEntry struct{ site, reason string }

type gitSite struct {
	rel, fn, verb string
	line          int
}

func (s gitSite) key() string { return s.rel + ":" + s.fn + ":" + s.verb }

func (s gitSite) String() string {
	return fmt.Sprintf("%s:%d: git %s built outside internal/gitexec; run it through gitexec.Remote, which bounds it and kills its process group", s.rel, s.line, s.verb)
}

// modulePath is the launcher module's import path; an import under it maps to
// a module-relative directory, the unit wrapper status is keyed by.
const modulePath = "spindrift.dev/launcher"

// bindings maps a local name to the expressions assigned to it.
type bindings map[string][]ast.Expr

// bindingsOf collects what each name is assigned within n: := and = (so an
// accumulating x = append(x, ...) too), var specs, a range loop's value
// variable, which stands for the ranged expression's elements, and a struct
// field, by its field name, when assigned (c.git = ...) or set in a literal
// (C{git: ...}). A multi-value assignment from one call binds its first name
// to that call. It is flow-insensitive: every assignment to a name counts.
func bindingsOf(n ast.Node) bindings {
	b := bindings{}
	bind := func(id ast.Expr, e ast.Expr) {
		switch id := id.(type) {
		case *ast.Ident:
			b[id.Name] = append(b[id.Name], e)
		case *ast.SelectorExpr:
			b[id.Sel.Name] = append(b[id.Sel.Name], e)
		}
	}
	bindAll := func(lhs, rhs []ast.Expr) {
		switch {
		case len(lhs) == len(rhs):
			for i, l := range lhs {
				bind(l, rhs[i])
			}
		case len(rhs) == 1:
			bind(lhs[0], rhs[0])
		}
	}
	ast.Inspect(n, func(n ast.Node) bool {
		switch d := n.(type) {
		case *ast.AssignStmt:
			bindAll(d.Lhs, d.Rhs)
		case *ast.ValueSpec:
			names := make([]ast.Expr, len(d.Names))
			for i, id := range d.Names {
				names[i] = id
			}
			if len(d.Values) > 0 {
				bindAll(names, d.Values)
			}
		case *ast.KeyValueExpr:
			bind(d.Key, d.Value)
		case *ast.RangeStmt:
			if d.Value != nil {
				bind(d.Value, d.X)
			}
		}
		return true
	})
	return b
}

// flatten collects the string literals a git command's args spell out: bare
// literals, []string literal elements, the args of nested append calls and of
// exec.LookPath, and whatever a name was bound to, looked up in env's scopes
// in order. Other calls contribute nothing, so gitexec.NoAutoMaintenance("-c")
// is invisible rather than misread.
func flatten(args []ast.Expr, env ...bindings) []string {
	seen := map[string]bool{}
	var walk func([]ast.Expr) []string
	walk = func(args []ast.Expr) []string {
		var out []string
		for _, a := range args {
			switch e := a.(type) {
			case *ast.BasicLit:
				if s, err := strconv.Unquote(e.Value); err == nil && e.Kind == token.STRING {
					out = append(out, s)
				}
			case *ast.CompositeLit:
				out = append(out, walk(e.Elts)...)
			case *ast.CallExpr:
				if q, n := calleeName(e); (q == "" && n == "append") || n == "LookPath" {
					out = append(out, walk(e.Args)...)
				}
			case *ast.Ident:
				// seen also ends a binding cycle (a := b; b := a).
				if seen[e.Name] {
					break
				}
				seen[e.Name] = true
				for _, scope := range env {
					if es, ok := scope[e.Name]; ok {
						out = append(out, walk(es)...)
						break
					}
				}
			}
		}
		return out
	}
	return walk(args)
}

// calleeName is the bare name of a call's callee, and its qualifier when it is
// a selector. A selector chain (h.c.run) has no single base to type, so it
// qualifies as ".", which no import or parameter is named.
func calleeName(c *ast.CallExpr) (qual, name string) {
	switch f := c.Fun.(type) {
	case *ast.Ident:
		return "", f.Name
	case *ast.SelectorExpr:
		if id, ok := f.X.(*ast.Ident); ok {
			return id.Name, f.Sel.Name
		}
		return ".", f.Sel.Name
	}
	return "", ""
}

// verbIn is the first network verb among lits, or "".
func verbIn(lits []string) string {
	for _, l := range lits {
		if slices.Contains(networkVerbs, l) {
			return l
		}
	}
	return ""
}

// typeName spells a type expression's name, without pointer or type arguments.
func typeName(e ast.Expr) string {
	switch t := e.(type) {
	case *ast.Ident:
		return t.Name
	case *ast.StarExpr:
		return typeName(t.X)
	case *ast.IndexExpr:
		return typeName(t.X)
	case *ast.IndexListExpr:
		return typeName(t.X)
	case *ast.SelectorExpr:
		return typeName(t.X) + "." + t.Sel.Name
	}
	return ""
}

// recvOf is the receiver type name of a method, and "" for a function.
func recvOf(fd *ast.FuncDecl) string {
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return ""
	}
	return typeName(fd.Recv.List[0].Type)
}

// declName is the name a site or an allow-list entry knows fd by: a method
// carries its receiver type, so same-named methods on two types stay apart.
func declName(fd *ast.FuncDecl) string {
	if r := recvOf(fd); r != "" {
		return r + "." + fd.Name.Name
	}
	return fd.Name.Name
}

// typesOf maps the receiver and parameter names of fd to their type names.
func typesOf(fd *ast.FuncDecl) map[string]string {
	out := map[string]string{}
	for _, l := range []*ast.FieldList{fd.Recv, fd.Type.Params} {
		if l == nil {
			continue
		}
		for _, f := range l.List {
			for _, n := range f.Names {
				out[n.Name] = typeName(f.Type)
			}
		}
	}
	return out
}

// wrapKey names a wrapper or factory: a function or a closure bound to a name
// or struct field has no recv, a method has its receiver type.
type wrapKey struct{ dir, recv, name string }

// fileScope is what a call in one file resolves its callee against.
type fileScope struct {
	dir                   string
	execName, gitexecName string            // the file's local names for os/exec and gitexec
	imports               map[string]string // local import name -> module-relative dir
	pkg                   bindings          // the package-level bindings of dir
}

func newFileScope(rel string, f *ast.File, pkg bindings) *fileScope {
	s := &fileScope{dir: path.Dir(rel), execName: "exec", gitexecName: "gitexec", imports: map[string]string{}, pkg: pkg}
	for _, im := range f.Imports {
		p, _ := strconv.Unquote(im.Path.Value)
		local := path.Base(p)
		if im.Name != nil {
			local = im.Name.Name
		}
		switch p {
		case "os/exec":
			s.execName = local
		case modulePath + "/internal/gitexec":
			s.gitexecName = local
		}
		if d, ok := strings.CutPrefix(p, modulePath+"/"); ok {
			s.imports[local] = d
		}
	}
	return s
}

func (s *fileScope) isGitexecBuilder(c *ast.CallExpr) bool {
	q, n := calleeName(c)
	return q == s.gitexecName && (n == "Cmd" || n == "GuardedArgs")
}

// isBuilder reports whether c builds a git command: exec.Command(Context) with
// a "git" literal, or the package's own gitexec.Cmd / gitexec.GuardedArgs.
func (s *fileScope) isBuilder(c *ast.CallExpr, env bindings) bool {
	if s.isGitexecBuilder(c) {
		return true
	}
	q, n := calleeName(c)
	return q == s.execName && (n == "Command" || n == "CommandContext") && slices.ContainsFunc(flatten(c.Args, env, s.pkg), isGitProgram)
}

// isGitProgram reports whether a command-line literal names the git binary,
// bare or by path.
func isGitProgram(l string) bool { return path.Base(l) == "git" }

// callsInto reports whether c calls something in set. Syntax alone cannot type
// a receiver, so a method call matches its receiver's type when that is a
// parameter or receiver of the enclosing function (types), and any type's
// otherwise; an untyped receiver also matches an exported method wrapper of
// any package, which a local variable of that type may call.
func (s *fileScope) callsInto(set map[wrapKey]bool, c *ast.CallExpr, types map[string]string) bool {
	q, n := calleeName(c)
	if dir, ok := s.imports[q]; ok {
		return set[wrapKey{dir, "", n}]
	}
	if q == "" {
		return set[wrapKey{s.dir, "", n}]
	}
	for k := range set {
		if k.name != n {
			continue
		}
		if k.dir == s.dir && (k.recv == "" || types[q] == "" || k.recv == types[q]) {
			return true
		}
		if types[q] == "" && k.recv != "" && ast.IsExported(n) {
			return true
		}
	}
	return false
}

// anyNode reports whether pred holds for any node under n.
func anyNode(n ast.Node, pred func(ast.Node) bool) bool {
	found := false
	ast.Inspect(n, func(n ast.Node) bool {
		if n != nil && pred(n) {
			found = true
		}
		return !found
	})
	return found
}

// mentions reports whether any of es names an identifier in names.
func mentions(es []ast.Expr, names map[string]bool) bool {
	for _, e := range es {
		if anyNode(e, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			return ok && names[id.Name]
		}) {
			return true
		}
	}
	return false
}

// funcParams names the parameters of ft that are functions.
func funcParams(ft *ast.FuncType) map[string]bool {
	out := map[string]bool{}
	for _, p := range ft.Params.List {
		if _, ok := p.Type.(*ast.FuncType); ok {
			for _, n := range p.Names {
				out[n.Name] = true
			}
		}
	}
	return out
}

// argsParam reports whether t can carry a command line: a variadic or a
// []string.
func argsParam(t ast.Expr) bool {
	switch t := t.(type) {
	case *ast.Ellipsis:
		return true
	case *ast.ArrayType:
		id, ok := t.Elt.(*ast.Ident)
		return t.Len == nil && ok && id.Name == "string"
	}
	return false
}

// isWrapper reports whether a function is a git wrapper: a function whose last
// parameter is a variadic or []string and whose body feeds that parameter, or
// a local copy of it, to a builder, to a call that known says is a wrapper (a
// wrapper of a wrapper), or to one of its own function parameters, which its
// caller supplies as the builder.
func isWrapper(ft *ast.FuncType, body *ast.BlockStmt, s *fileScope, known func(*ast.CallExpr) bool) bool {
	if body == nil || ft.Params == nil || len(ft.Params.List) == 0 {
		return false
	}
	last := ft.Params.List[len(ft.Params.List)-1]
	if !argsParam(last.Type) || len(last.Names) == 0 {
		return false
	}
	env := bindingsOf(body)
	alias := map[string]bool{last.Names[0].Name: true}
	for grew := true; grew; {
		grew = false
		for name, es := range env {
			if !alias[name] && mentions(es, alias) {
				alias[name], grew = true, true
			}
		}
	}
	fparams := funcParams(ft)
	return anyNode(body, func(n ast.Node) bool {
		c, ok := n.(*ast.CallExpr)
		if !ok {
			return false
		}
		q, name := calleeName(c)
		return (s.isBuilder(c, env) || known(c) || (q == "" && fparams[name])) && mentions(c.Args, alias)
	})
}

// returnsWrapper reports whether fd is a factory: it returns a wrapper closure.
func returnsWrapper(fd *ast.FuncDecl, s *fileScope, known func(*ast.CallExpr) bool) bool {
	if fd.Body == nil {
		return false
	}
	return anyNode(fd.Body, func(n ast.Node) bool {
		r, ok := n.(*ast.ReturnStmt)
		if !ok {
			return false
		}
		for _, e := range r.Results {
			if l, ok := e.(*ast.FuncLit); ok && isWrapper(l.Type, l.Body, s, known) {
				return true
			}
		}
		return false
	})
}

// scanGitNetwork returns every network-verb git command built in the given
// non-test sources (rel path -> source), outside internal/gitexec itself.
func scanGitNetwork(t *testing.T, srcs map[string]string) []gitSite {
	t.Helper()
	fset := token.NewFileSet()
	files := map[string]*ast.File{}
	for rel, src := range srcs {
		f, err := parser.ParseFile(fset, rel, src, parser.SkipObjectResolution)
		if err != nil {
			t.Fatalf("parse %s: %v", rel, err)
		}
		files[rel] = f
	}
	pkgEnv := map[string]bindings{}
	for rel, f := range files {
		dir := path.Dir(rel)
		if pkgEnv[dir] == nil {
			pkgEnv[dir] = bindings{}
		}
		for _, decl := range f.Decls {
			if g, ok := decl.(*ast.GenDecl); ok {
				for name, es := range bindingsOf(g) {
					pkgEnv[dir][name] = append(pkgEnv[dir][name], es...)
				}
			}
		}
	}
	scopes := map[string]*fileScope{}
	for rel, f := range files {
		scopes[rel] = newFileScope(rel, f, pkgEnv[path.Dir(rel)])
	}
	wrappers := map[wrapKey]bool{}
	factories := map[wrapKey]bool{}
	// A wrapper may wrap another wrapper, and a closure may be bound to a
	// factory's result, so grow both sets until a pass finds nothing new.
	for changed := true; changed; {
		changed = false
		add := func(set map[wrapKey]bool, k wrapKey) {
			if !set[k] {
				set[k], changed = true, true
			}
		}
		for rel, f := range files {
			s := scopes[rel]
			known := func(types map[string]string) func(*ast.CallExpr) bool {
				return func(c *ast.CallExpr) bool { return s.callsInto(wrappers, c, types) }
			}
			for _, decl := range f.Decls {
				d, ok := decl.(*ast.FuncDecl)
				if !ok {
					continue
				}
				k := wrapKey{s.dir, recvOf(d), d.Name.Name}
				if isWrapper(d.Type, d.Body, s, known(typesOf(d))) {
					add(wrappers, k)
				}
				if returnsWrapper(d, s, known(typesOf(d))) {
					add(factories, k)
				}
			}
			// A closure bound to a name or field is a wrapper, and so is a name
			// bound to a factory's result or to a wrapper's method value.
			for name, es := range bindingsOf(f) {
				for _, e := range es {
					switch e := e.(type) {
					case *ast.FuncLit:
						if isWrapper(e.Type, e.Body, s, known(nil)) {
							add(wrappers, wrapKey{s.dir, "", name})
						}
					case *ast.CallExpr:
						if s.callsInto(factories, e, nil) {
							add(wrappers, wrapKey{s.dir, "", name})
						}
					case *ast.SelectorExpr:
						// A method value or function value naming a wrapper.
						if s.callsInto(wrappers, &ast.CallExpr{Fun: e}, nil) {
							add(wrappers, wrapKey{s.dir, "", name})
						}
					}
				}
			}
		}
	}
	var out []gitSite
	for rel, f := range files {
		s := scopes[rel]
		if s.dir == "internal/gitexec" {
			continue
		}
		for _, decl := range f.Decls {
			fn, types := "", map[string]string(nil)
			if d, ok := decl.(*ast.FuncDecl); ok {
				fn, types = declName(d), typesOf(d)
			}
			env := bindingsOf(decl)
			ast.Inspect(decl, func(n ast.Node) bool {
				c, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				lits := flatten(c.Args, env, s.pkg)
				verb := ""
				switch {
				case s.isGitexecBuilder(c), s.callsInto(wrappers, c, types):
					verb = verbIn(lits)
				default:
					// Any call spelling "git" then a verb: exec.Command, or a
					// helper that takes the whole command line.
					if i := slices.IndexFunc(lits, isGitProgram); i >= 0 {
						verb = verbIn(lits[i+1:])
					}
				}
				if verb != "" {
					out = append(out, gitSite{rel, fn, verb, fset.Position(c.Pos()).Line})
				}
				return true
			})
		}
	}
	slices.SortFunc(out, func(a, b gitSite) int {
		return cmp.Or(strings.Compare(a.rel, b.rel), cmp.Compare(a.line, b.line))
	})
	return out
}

// networkProblems lists the sites not covered by allow, plus the allow entries
// that are reasonless or match no site.
func networkProblems(sites []gitSite, allow []allowEntry) []string {
	used := make([]bool, len(allow))
	var problems []string
	for _, s := range sites {
		covered := false
		for i, a := range allow {
			if a.site == s.key() || (strings.HasSuffix(a.site, "/") && strings.HasPrefix(s.rel, a.site)) {
				used[i], covered = true, true
			}
		}
		if !covered {
			problems = append(problems, s.String())
		}
	}
	for i, a := range allow {
		if strings.TrimSpace(a.reason) == "" {
			problems = append(problems, fmt.Sprintf("allow-list entry %q has no reason", a.site))
		}
		if !used[i] {
			problems = append(problems, fmt.Sprintf("allow-list entry %q matches no source; remove it", a.site))
		}
	}
	return problems
}

// TestNetworkGitDetector is the one table of inputs the guard rejects or
// accepts: the rejected rows catch a scanner that finds nothing, the accepted
// rows one that flags everything.
func TestNetworkGitDetector(t *testing.T) {
	const reason = "local path"
	cases := []struct {
		name  string
		srcs  map[string]string
		allow []allowEntry
		want  []string // substrings, one per expected problem; nil means clean
	}{
		{
			name: "literal subcommand",
			srcs: map[string]string{"internal/x/x.go": `package x
import "os/exec"
func f() { exec.Command("git", "clone", "u", "d") }`},
			want: []string{"internal/x/x.go:3: git clone built outside internal/gitexec; run it through gitexec.Remote"},
		},
		{
			name: "subcommand after leading options",
			srcs: map[string]string{"internal/x/x.go": `package x
import "os/exec"
func f(dir string) { exec.Command("git", "-C", dir, "fetch", "origin") }`},
			want: []string{"git fetch built outside"},
		},
		{
			name: "a forge-shaped context command",
			srcs: map[string]string{"internal/forge/github/push.go": `package github
import "os/exec"
func (f *Forge) publish(ctx context.Context) { exec.CommandContext(ctx, "git", "push", "origin", "b") }`},
			want: []string{"internal/forge/github/push.go:3: git push built outside internal/gitexec; run it through gitexec.Remote"},
		},
		{
			name: "ls-remote",
			srcs: map[string]string{"internal/x/x.go": `package x
import "os/exec"
func f() { exec.Command("git", "ls-remote", "u") }`},
			want: []string{"git ls-remote built"},
		},
		{
			name: "through gitexec.Cmd",
			srcs: map[string]string{"internal/x/x.go": `package x
import "spindrift.dev/launcher/internal/gitexec"
func f() { gitexec.Cmd(nil, "push", "u") }`},
			want: []string{"git push built"},
		},
		{
			name: "through gitexec.GuardedArgs inside an append",
			srcs: map[string]string{"internal/x/x.go": `package x
func f(d string) { gitexec.GuardedArgs(d, append([]string{"fetch"}, "o")...) }`},
			want: []string{"git fetch built"},
		},
		{
			name: "through a same-package wrapper function",
			srcs: map[string]string{
				"internal/x/w.go": `package x
func gitAt(p string, args ...string) *exec.Cmd { return exec.Command("git", gitexec.GuardedArgs(p, args...)...) }`,
				"internal/x/x.go": `package x
func f() { gitAt("/r", "fetch", "o") }`,
			},
			want: []string{"internal/x/x.go:2: git fetch built"},
		},
		{
			name: "through a wrapper closure and a wrapper method",
			srcs: map[string]string{
				"internal/x/x.go": `package x
func f() {
	gitIn := func(args ...string) *exec.Cmd { return exec.Command("git", args...) }
	gitIn("push", "o")
}
func (g *G) run(dir string, args ...string) { exec.Command("git", append([]string{"-C", dir}, args...)...) }
func (g *G) setup() { g.run("", "clone", "a") }`,
			},
			want: []string{"x.go:4: git push built", "x.go:7: git clone built"},
		},
		{
			name: "through an args slice bound to a variable",
			srcs: map[string]string{"internal/forge/github/push.go": `package github
func f(ctx context.Context, url string) {
	args := []string{"fetch", url}
	exec.CommandContext(ctx, "git", args...)
}`},
			want: []string{"internal/forge/github/push.go:4: git fetch built"},
		},
		{
			name: "through an args slice declared with var and appended to",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() {
	var args []string
	args = append(args, "push")
	exec.Command("git", args...)
}`},
			want: []string{"git push built"},
		},
		{
			name: "through a range over a slice of arg slices",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() {
	for _, args := range [][]string{{"config", "k"}, {"fetch", "origin"}} {
		run("", "git", args...)
	}
}`},
			want: []string{"internal/x/x.go:4: git fetch built"},
		},
		{
			name: "a self-referential binding terminates",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() {
	a := b
	b := a
	exec.Command("git", a...)
}`},
		},
		{
			name: "through a wrapper that copies its variadic first",
			srcs: map[string]string{"internal/x/x.go": `package x
func runGit(dir string, args ...string) {
	full := args
	if dir != "" {
		full = append([]string{"-C", dir}, args...)
	}
	exec.Command("git", full...)
}
func f() { runGit("", "push", "o") }`},
			want: []string{"internal/x/x.go:9: git push built"},
		},
		{
			name: "through a closure returned by a factory",
			srcs: map[string]string{
				"internal/x/w.go": `package x
func realGit(repo string) func(args ...string) error {
	return func(args ...string) error { return exec.Command("git", append([]string{"-C", repo}, args...)...).Run() }
}`,
				"internal/x/x.go": `package x
func f(repo string) {
	git := realGit(repo)
	git("fetch", "o")
}`,
			},
			want: []string{"internal/x/x.go:4: git fetch built"},
		},
		{
			name: "through a wrapper of a wrapper",
			srcs: map[string]string{
				"internal/x/w.go": `package x
func gitAt(p string, args ...string) *exec.Cmd { return exec.Command("git", gitexec.GuardedArgs(p, args...)...) }
func gitTop(args ...string) *exec.Cmd { return gitAt("/r", args...) }`,
				"internal/x/x.go": `package x
func f() { gitTop("push", "o") }`,
			},
			want: []string{"internal/x/x.go:2: git push built"},
		},
		{
			name: "through a local closure over a wrapper",
			srcs: map[string]string{
				"internal/x/w.go": `package x
func gitAt(p string, args ...string) *exec.Cmd { return exec.Command("git", gitexec.GuardedArgs(p, args...)...) }`,
				"internal/x/x.go": `package x
func f(dir string) {
	gitIn := func(args ...string) *exec.Cmd { return gitAt(dir, args...) }
	_ = gitIn("push", "https://example.com/r.git", "HEAD").Run()
}`,
			},
			want: []string{"internal/x/x.go:4: git push built"},
		},
		{
			name: "through a wrapper that runs a builder passed in as a function",
			srcs: map[string]string{
				"internal/x/x.go": `package x
func (g *G) runGit(gitIn func(ctx context.Context, args ...string) *exec.Cmd, args ...string) error {
	return run(func(ctx context.Context) *exec.Cmd { return gitIn(ctx, args...) })
}
func (g *G) f(gitIn func(ctx context.Context, args ...string) *exec.Cmd) { g.runGit(gitIn, "push", "o") }`,
			},
			want: []string{"internal/x/x.go:5: git push built"},
		},
		{
			name: "through an exported wrapper called from another package",
			srcs: map[string]string{
				"internal/tu/tu.go": `package tu
func GitRun(t *testing.T, dir string, args ...string) { exec.Command("git", args...) }`,
				"internal/x/x.go": `package x
import "spindrift.dev/launcher/internal/tu"
func f(t *testing.T) { tu.GitRun(t, "", "push", "o") }`,
			},
			want: []string{"internal/x/x.go:3: git push built"},
		},
		{
			name: "an exported wrapper called with no network verb is clean",
			srcs: map[string]string{
				"internal/tu/tu.go": `package tu
func GitRun(t *testing.T, dir string, args ...string) { exec.Command("git", args...) }`,
				"internal/x/x.go": `package x
import "spindrift.dev/launcher/internal/tu"
func f(t *testing.T) { tu.GitRun(t, "", "status") }`,
			},
		},
		{
			name: "through a package-level const binary",
			srcs: map[string]string{
				"internal/x/c.go": `package x
const gitBin = "git"`,
				"internal/x/x.go": `package x
func f(u string) { exec.Command(gitBin, "fetch", u) }`,
			},
			want: []string{"internal/x/x.go:2: git fetch built"},
		},
		{
			name: "through a package-level const verb",
			srcs: map[string]string{
				"internal/x/c.go": `package x
const verbFetch = "fetch"`,
				"internal/x/x.go": `package x
func f(u string) { exec.Command("git", verbFetch, u) }`,
			},
			want: []string{"internal/x/x.go:2: git fetch built"},
		},
		{
			name: "a local binding shadows a package-level one",
			srcs: map[string]string{
				"internal/x/c.go": `package x
const verb = "fetch"`,
				"internal/x/x.go": `package x
func f() {
	verb := "status"
	exec.Command("git", verb)
}`,
			},
		},
		{
			name: "through a binary from exec.LookPath",
			srcs: map[string]string{"internal/x/x.go": `package x
func f(u string) {
	bin, err := exec.LookPath("git")
	exec.Command(bin, "fetch", u)
}`},
			want: []string{"internal/x/x.go:4: git fetch built"},
		},
		{
			name: "through a wrapper closure stored in a struct field",
			srcs: map[string]string{"internal/x/x.go": `package x
func (c *C) setup() {
	c.git = func(args ...string) *exec.Cmd { return exec.Command("git", args...) }
	c.git("push", "o")
}`},
			want: []string{"internal/x/x.go:4: git push built"},
		},
		{
			name: "through a wrapper closure set in a struct literal",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() {
	c := &C{git: func(args ...string) *exec.Cmd { return exec.Command("git", args...) }}
	c.git("push", "o")
}`},
			want: []string{"internal/x/x.go:4: git push built"},
		},
		{
			name: "through a wrapper taking a slice rather than a variadic",
			srcs: map[string]string{"internal/x/x.go": `package x
func runGit(args []string) { exec.Command("git", args...) }
func f() {
	runGit([]string{"push", "o"})
	a := []string{"fetch"}
	runGit(a)
}`},
			want: []string{"x.go:4: git push built", "x.go:6: git fetch built"},
		},
		{
			name: "through an aliased gitexec import",
			srcs: map[string]string{"internal/x/x.go": `package x
import ge "spindrift.dev/launcher/internal/gitexec"
func f() { ge.Cmd(nil, "push", "o") }`},
			want: []string{"internal/x/x.go:3: git push built"},
		},
		{
			name: "through an aliased os/exec import",
			srcs: map[string]string{"internal/x/x.go": `package x
import osexec "os/exec"
func gitIn(args ...string) { osexec.Command("git", args...) }
func f() { gitIn("fetch") }`},
			want: []string{"internal/x/x.go:4: git fetch built"},
		},
		{
			name: "a same-named package's non-wrapper does not inherit wrapper status",
			srcs: map[string]string{
				"internal/a/tu/tu.go": `package tu
func GitRun(args ...string) { exec.Command("git", args...) }`,
				"internal/b/tu/tu.go": `package tu
func GitRun(args ...string) {}`,
				"internal/x/x.go": `package x
import "spindrift.dev/launcher/internal/b/tu"
func f() { tu.GitRun("push", "o") }`,
			},
		},
		{
			name: "an import path picks the wrapper of the package it names",
			srcs: map[string]string{
				"internal/a/tu/tu.go": `package tu
func GitRun(args ...string) { exec.Command("git", args...) }`,
				"internal/b/tu/tu.go": `package tu
func GitRun(args ...string) {}`,
				"internal/x/x.go": `package x
import "spindrift.dev/launcher/internal/a/tu"
func f() { tu.GitRun("push", "o") }`,
			},
			want: []string{"internal/x/x.go:3: git push built"},
		},
		{
			name: "through a wrapper method reached by a field chain",
			srcs: map[string]string{"internal/x/x.go": `package x
func (g *G) runGit(dir string, args ...string) { exec.Command("git", args...) }
func (h *H) f() { h.c.runGit("", "push", "o") }`},
			want: []string{"internal/x/x.go:3: git push built"},
		},
		{
			name: "through a method value bound to a name",
			srcs: map[string]string{"internal/x/x.go": `package x
func (g *G) runGit(dir string, args ...string) { exec.Command("git", args...) }
func (g *G) f() {
	run := g.runGit
	run("", "push", "o")
}`},
			want: []string{"internal/x/x.go:5: git push built"},
		},
		{
			name: "through an exported method wrapper in another package",
			srcs: map[string]string{
				"internal/y/y.go": `package y
func (g *G) Run(dir string, args ...string) { exec.Command("git", args...) }`,
				"internal/x/x.go": `package x
func f() {
	g := y.New()
	g.Run("", "push", "o")
}`,
			},
			want: []string{"internal/x/x.go:4: git push built"},
		},
		{
			name: "through a git binary given by absolute path",
			srcs: map[string]string{"internal/x/x.go": `package x
func f(u string) { exec.Command("/usr/bin/git", "fetch", u) }`},
			want: []string{"internal/x/x.go:2: git fetch built"},
		},
		{
			name: "same-named methods on different types do not share wrapper status",
			srcs: map[string]string{"internal/x/x.go": `package x
func (a *A) run(args ...string) { exec.Command("git", args...) }
func (b *B) run(args ...string) {}
func (a *A) f()                 { a.run("push", "o") }
func (b *B) f()                 { b.run("push", "o") }`},
			want: []string{"internal/x/x.go:4: git push built"},
		},
		{
			name: "an allow-list entry names a method by its receiver type",
			srcs: map[string]string{"internal/x/x.go": `package x
func (g *G) f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/x/x.go:G.f:clone", reason}},
		},
		{
			name: "an allow-list entry for another type's method does not cover it",
			srcs: map[string]string{"internal/x/x.go": `package x
func (g *G) f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/x/x.go:H.f:clone", reason}},
			want:  []string{"git clone built", `"internal/x/x.go:H.f:clone" matches no source`},
		},
		{
			name: "an allow-list entry covers its site",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/x/x.go:f:clone", reason}},
		},
		{
			name: "a directory entry covers a test-support package",
			srcs: map[string]string{"internal/tu/tu.go": `package tu
func f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/tu/", reason}},
		},
		{
			name: "an allow-list entry for another function does not cover it",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/x/x.go:g:clone", reason}},
			want:  []string{"git clone built", `"internal/x/x.go:g:clone" matches no source`},
		},
		{
			name: "an allow-list entry for the same function but another verb does not cover it",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() {
	exec.Command("git", "clone", "u")
	exec.Command("git", "push", "u")
}`},
			allow: []allowEntry{{"internal/x/x.go:f:clone", reason}},
			want:  []string{"internal/x/x.go:4: git push built"},
		},
		{
			name:  "an allow-list entry matching no source fails",
			srcs:  map[string]string{"internal/x/x.go": "package x\n"},
			allow: []allowEntry{{"internal/x/x.go:f:clone", reason}},
			want:  []string{"matches no source"},
		},
		{
			name: "an allow-list entry without a reason fails",
			srcs: map[string]string{"internal/x/x.go": `package x
func f() { exec.Command("git", "clone", "u") }`},
			allow: []allowEntry{{"internal/x/x.go:f:clone", " "}},
			want:  []string{"has no reason"},
		},
		{
			name: "local git commands are clean",
			srcs: map[string]string{"internal/x/x.go": `package x
func f(d string) {
	exec.Command("git", "-C", d, "status")
	exec.Command("git", append(gitexec.NoAutoMaintenance("-c"), "commit")...)
	gitexec.Cmd(nil, "-C", d, "apply", "-")
	exec.Command("echo", "fetch")
	exec.Command("fetch", "git")
}`},
		},
		{
			name: "a verb passed to a non-git function is clean",
			srcs: map[string]string{"internal/x/x.go": `package x
func f(r *R) { r.gitRemote("fetch", "") }`},
		},
		{
			name: "internal/gitexec is exempt but its subpackages are not",
			srcs: map[string]string{
				"internal/gitexec/remote.go":                  `package gitexec` + "\n" + `func f() { exec.Command("git", "fetch") }`,
				"internal/gitexec/gitexectest/gitexectest.go": `package gitexectest` + "\n" + `func f() { exec.Command("git", "push") }`,
				"internal/gitexec/foo/foo.go":                 `package foo` + "\n" + `func f() { exec.Command("git", "clone") }`,
			},
			want: []string{"internal/gitexec/gitexectest/gitexectest.go:2: git push built", "internal/gitexec/foo/foo.go:2: git clone built"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := networkProblems(scanGitNetwork(t, c.srcs), c.allow)
			if len(got) != len(c.want) {
				t.Fatalf("got %d problems, want %d:\n%s", len(got), len(c.want), strings.Join(got, "\n"))
			}
			joined := strings.Join(got, "\n")
			for _, w := range c.want {
				if !strings.Contains(joined, w) {
					t.Errorf("no problem contains %q; got:\n%s", w, joined)
				}
			}
		})
	}
}

// TestNoNetworkGitOutsideGitexec is a Source guard (ADR 0085). It fails when a
// launcher non-test source builds a clone, fetch, push or ls-remote git command
// outside internal/gitexec (issue #8652): such a call has no deadline and no
// process-group kill, so a stalled remote hangs the caller. launcher-go-test
// copies a core tree without the bundled forges; launcher-binaries-go-test
// copies the whole tree and sets SPINDRIFT_NETWORK_GIT_GUARD_FULL_TREE, where
// the walk must reach them.
func TestNoNetworkGitOutsideGitexec(t *testing.T) {
	root := filepath.Join("..", "..")
	srcs := map[string]string{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			// Prune only the module-root vendor, as walkOwnSource does (package
			// main, so not importable); testdata and dot or underscore dirs
			// are the ones the go tool itself never builds.
			n := d.Name()
			if p == filepath.Join(root, "vendor") || n == "testdata" || (p != root && (strings.HasPrefix(n, ".") || strings.HasPrefix(n, "_"))) {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") {
			return nil
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		srcs[filepath.ToSlash(rel)] = string(b)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := srcs["internal/gitexec/remote.go"]; !ok {
		t.Fatalf("walk under %s never reached internal/gitexec/remote.go; the walk is inert", root)
	}
	if os.Getenv("SPINDRIFT_NETWORK_GIT_GUARD_FULL_TREE") != "" {
		if _, ok := srcs["internal/forge/github/exec_pr.go"]; !ok {
			t.Fatalf("walk under %s never reached internal/forge/github/exec_pr.go; the full tree is not copied", root)
		}
	}
	for _, p := range networkProblems(scanGitNetwork(t, srcs), networkAllow) {
		t.Error(p)
	}
}

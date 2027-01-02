// Package ecosystem is the core of the Ecosystem Strategy registry: the
// Strategy type and its hooks, Register and its accessors, and the route keys
// registryroutes reads without importing a Strategy. Each ecosystem's own
// package under internal/ecosystem installs its Strategy through Register
// (ADR 0048).
package ecosystem

import (
	"path"
	"slices"

	"spindrift.dev/launcher/internal/registrymanifest"
	"spindrift.dev/launcher/internal/registryvocab"
)

// EnvExportRenderer renders an ecosystem's env-var exports and any warnings
// about values they override. getenv lets a renderer preserve prior values.
// The endpoint arrives as (port, prefix) so each renderer owns its
// trailing-slash shape; the npm-family renderers ignore prefix and bind their
// matched route's own. routes carries the tagged EnforcedPaths.
type EnvExportRenderer func(port int, prefix string, getenv func(string) string, routes []registrymanifest.Route) (exports []EnvExport, warnings []string)

// HomeConfigRenderer renders a home-level registry-config file for the local
// endpoint at (port, prefix). It takes no getenv: such a file rewrites
// resolution wholesale. bound is false when the file installs no redirection
// (gradle with no declared path): it is still written, but the bind summary
// must not advertise a binding.
type HomeConfigRenderer func(port int, prefix string, routes []registrymanifest.Route) (content string, bound bool)

// HomeConfig is one ecosystem's home-level (not in-tree) registry config.
// HomeRelativeDefault and ConfigPath stay separate fields because box
// resolves the home first, through HomeEnvVar or the fallback, and only then
// joins ConfigPath onto it.
type HomeConfig struct {
	HomeEnvVar          string
	HomeRelativeDefault string
	ConfigPath          string
	Render              HomeConfigRenderer
}

// RepoAwareHomeConfigRenderer re-renders a Strategy's whole HomeConfig file once
// the Target repo is on disk, keying off repoConfig, the Strategy's
// in-tree config as the clone carries it ("" if absent). It returns the
// placeholder EnvExports the rewrite needs bound, since a source-replacement
// binding still needs one. A nil field means no such notion at all.
type RepoAwareHomeConfigRenderer func(port int, prefix string, routes []registrymanifest.Route, repoConfig string) (content string, exports []EnvExport, warnings []string)

// ConfigPaths returns the in-tree config spellings discovery probes, in order.
func (s Strategy) ConfigPaths() []string {
	if s.InTreeConfigPath != "" {
		return []string{s.InTreeConfigPath}
	}
	return s.DiscoveryConfigPaths
}

// NestedConfigPaths picks, from repo-relative slash-separated candidates, the
// subdirectory configs a NestedConfigs Strategy binds: per directory the first
// DiscoveryConfigPaths spelling by exact basename (every spelling under
// EveryConfigPath), sorted by path. Root files are left out because the root
// keeps its own probe. Every lister feeds this one picker, so they pick alike.
func (s Strategy) NestedConfigPaths(candidates []string) []string {
	if !s.NestedConfigs {
		return nil
	}
	best := map[string][]int{} // directory -> indexes of the winning spellings
	for _, c := range candidates {
		dir, base := path.Split(c)
		if dir == "" {
			continue
		}
		i := slices.Index(s.DiscoveryConfigPaths, base)
		if i < 0 {
			continue
		}
		switch cur := best[dir]; {
		case s.EveryConfigPath:
			if slices.Contains(cur, i) {
				continue
			}
			best[dir] = append(cur, i)
		case len(cur) == 0 || i < cur[0]:
			best[dir] = []int{i}
		}
	}
	var out []string
	for dir, idx := range best {
		for _, i := range idx {
			out = append(out, dir+s.DiscoveryConfigPaths[i])
		}
	}
	slices.Sort(out)
	return out
}

// ConfigParser returns every registry declaration named in the content of a
// Strategy's in-tree config (one of ConfigPaths). It is pure: the walker
// stamps Declaration.Ecosystem and ConfigPath afterwards. namedAny separates
// "named nothing" from "named only unusable things". Nil for a Strategy with
// no committed config (go); a walk skips it.
type ConfigParser func(content string) (decls []Declaration, namedAny bool, err error)

// RouteDeclarationValidator validates one key of a route's
// [routes.ecosystems.<name>] block other than "path". value arrives exactly as
// go-toml decoded it, so a TOML array is []any, never []string. The error is a
// bare predicate ("must be an array of strings") the caller prefixes with the
// key's path. Nil means the caller must reject every key beyond "path".
type RouteDeclarationValidator func(key string, value any) error

// InTreeRewriter is a Strategy's in-tree content edit beyond host substitution
// (see Strategy.InTreeRewrite).
type InTreeRewriter func(content string, localURLs []string) (string, error)

// InertPlaceholder is the fixed, non-secret value the Box exports where a
// client demands a credential locally before the Forwarder or Registry proxy
// (which supplies the real one) is ever contacted.
const InertPlaceholder = "spindrift-registry-proxy-placeholder-not-a-secret"

// EnvRefPlaceholders names a tracked config whose env var references need a
// value for the client to start (see Strategy.EnvRefPlaceholders).
type EnvRefPlaceholders struct {
	// ConfigPath is the repo-root, tracked config file.
	ConfigPath string
	// Refs returns the env var names the config's credentials reference,
	// deduped, in a deterministic order. Only a credential may get the
	// placeholder: for any other name (a cache path, say) it would corrupt the
	// variable Box-wide.
	Refs func(content string) []string
}

// Strategy is one ecosystem's entry in the registered list. A nil hook field
// contributes nothing to a walk over Strategies.
type Strategy struct {
	Name          string
	LockfileNames []string

	// Runtime names the runtimetrust row for the TLS client this toolchain
	// runs on; Intercept Binding refuses a route whose ecosystem names a
	// runtime with no row. npm, yarn and pnpm share one.
	Runtime string

	// IdentityLockfile selects, by content, which LockfileNames files the
	// lockfile-identity bindings (the lockfile git filter among them) act on;
	// nil means none. It exists for names shared by incompatible lineages.
	IdentityLockfile func(content []byte) bool

	// EnvRefPlaceholders names a tracked config the client will not start
	// under without credentials: the Box exports InertPlaceholder for each
	// credential name Refs returns that its env leaves unset. A row declaring
	// IdentityLockfile applies only when a tracked match exists. Safe because
	// the Registry proxy deletes the client's Authorization header upstream.
	EnvRefPlaceholders *EnvRefPlaceholders

	// Classification is not one-to-one with Name: npm, yarn and pnpm are
	// separate Strategies, but the nudge collapses all three into one
	// "npm/pnpm/yarn" family.
	Classification string

	// InTreeConfigPath is empty for an ecosystem with no in-tree config to
	// rewrite (go) or whose config has several spellings
	// (DiscoveryConfigPaths); bind-side consumers exclude a Strategy with
	// neither by ConfigPaths being empty, not a hand-maintained list.
	InTreeConfigPath string

	// DiscoveryConfigPaths lists, in probe order, the spellings of an in-tree
	// config, for a tool that reads whichever exists first. Discovery and the
	// in-tree binding both take the first that exists; revert covers every
	// spelling, since an agent may create another mid-run. A Strategy sets
	// this or InTreeConfigPath, never both.
	DiscoveryConfigPaths []string

	// NestedConfigs makes the DiscoveryConfigPaths spellings count in every
	// subdirectory too, not only at the repo root: NuGet reads the config
	// beside a solution or project and each folder above it. Only valid
	// alongside DiscoveryConfigPaths.
	NestedConfigs bool

	// EveryConfigPath makes every present DiscoveryConfigPaths spelling count,
	// not just the first, for a tool that reads all of them (gradle: a
	// settings script and every build script). Such configs are read by
	// discovery alone, never bound or reverted in-tree. Only valid alongside
	// DiscoveryConfigPaths.
	EveryConfigPath bool

	// InTreeRewrite is nil for a Strategy whose in-tree binding is host
	// substitution alone. When set, bindregistry.ApplyInTreeBinding calls it
	// with the substituted config and every rewrite's LocalURL, only when a
	// host is rewritten, which keeps a second Apply convergent. An error
	// aborts the Apply before the skip-worktree tag and any write.
	InTreeRewrite InTreeRewriter

	EnvExports EnvExportRenderer

	HomeConfig *HomeConfig

	// RepoAwareHomeConfig is nil for every Strategy but cargo's. Such a
	// Strategy keeps its InTreeConfigPath, which the renderer reads, but is
	// excluded from the in-tree rewrite, since the two do not compose. It
	// needs a non-nil HomeConfig: the only caller filters HomeConfigRows.
	RepoAwareHomeConfig RepoAwareHomeConfigRenderer

	// BindingEnvVar names the one env var the Strategy's binding lands in, the
	// same name its EnvExports renders. A file-bound Strategy (cargo, gradle)
	// leaves it empty and names its HomeConfig path. Naming a var is no
	// promise the run rendered it: confirm it against the exports (ExportValue).
	BindingEnvVar string

	// AnnounceBindingValue makes BindHomes print a dedicated "==> <Name> bound
	// to it via <BindingEnvVar>=<value>" line after the Forwarder line when the
	// export exists. It requires BindingEnvVar.
	AnnounceBindingValue bool

	// RewriteRows is empty for a row declaring no response rewrite. The
	// generated REGISTRY RESPONSE REWRITES span in docs/reference.md lists
	// every row declared today.
	RewriteRows []registryvocab.RewriteRow

	// ConfigParser reads ConfigPaths() and is nil exactly when that is empty;
	// driver/bundle's TestEveryRegisteredStrategyPairsConfigPathsWithParser
	// enforces it.
	ConfigParser ConfigParser

	RouteDeclaration RouteDeclarationValidator

	// CredentialStores names, by credresolver source key, the stores this Strategy's
	// declarations are looked up in. It is a set, not an order: search order
	// comes from credresolver's StoreKinds. A store missing here is still named
	// in an unmatched host's StoresSearched but never queried for this Strategy.
	CredentialStores []string
}

// EnvExportRows returns the Strategies of in carrying an EnvExports renderer, in
// input order, which is the rendered export file's line order. The slice is
// fresh, but its Strategy copies share their LockfileNames backing array with
// in, which callers must not write through.
func EnvExportRows(in []Strategy) []Strategy {
	rows := make([]Strategy, 0, len(in))
	for _, row := range in {
		if row.EnvExports == nil {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// HomeConfigRows returns the Strategies of in carrying a non-nil HomeConfig, in
// input order. The slice is fresh, but its Strategy copies share their
// LockfileNames backing array with in, which callers must not write through.
func HomeConfigRows(in []Strategy) []Strategy {
	rows := make([]Strategy, 0, len(in))
	for _, row := range in {
		if row.HomeConfig == nil {
			continue
		}
		rows = append(rows, row)
	}
	return rows
}

// ResponseRewriteRows returns every rewrite row declared across strategies, in
// order, so registryproxy never has to know which Strategies declare them.
func ResponseRewriteRows(strategies []Strategy) []registryvocab.RewriteRow {
	var rows []registryvocab.RewriteRow
	for _, s := range strategies {
		rows = append(rows, s.RewriteRows...)
	}
	return rows
}

// CredentialStores returns each Strategy's CredentialStores keyed by Strategy Name, so
// registrydiscover never has to know which Strategy reads which store. The slices
// are copies; callers may write through them.
func CredentialStores(rows []Strategy) map[string][]string {
	stores := make(map[string][]string, len(rows))
	for _, row := range rows {
		stores[row.Name] = append([]string(nil), row.CredentialStores...)
	}
	return stores
}

// registered holds the Strategies Register installed, in precedence order.
var registered []Strategy

// Register installs the ecosystems in precedence order; the Bundle's
// ecosystems.go makes the one call. The order is load-bearing: it is the
// first-hit lockfile precedence and the env-export file's line order, so check
// every first-match caller before reordering. It panics on a second call, a
// duplicate Name, or an empty list.
func Register(strategies ...Strategy) {
	register(&registered, strategies)
}

func register(into *[]Strategy, strategies []Strategy) {
	if len(*into) > 0 {
		panic("ecosystem: Register called twice")
	}
	if len(strategies) == 0 {
		panic("ecosystem: Register called with no Strategies")
	}
	seen := make(map[string]bool, len(strategies))
	for _, s := range strategies {
		if seen[s.Name] {
			panic("ecosystem: duplicate Strategy name " + s.Name)
		}
		seen[s.Name] = true
	}
	*into = append([]Strategy(nil), strategies...)
}

// Registered returns the Strategies Register installed, in precedence order.
// It is empty until the Bundle has registered. Treat it as read-only; a consumer
// handing Strategies further out copies them.
func Registered() []Strategy { return registered }

package ecosystemtest

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registryvocab"
)

// bindingOutput is the binding stage's golden. Parts the Strategy does not render
// are omitted.
type bindingOutput struct {
	// Binding is set only under Intercept, so a Config golden is unchanged.
	Binding string `json:"binding,omitempty"`
	// NoRoutePrefix is set instead of every other part when the manifest
	// carries no route prefix, which production binding warns about and skips.
	NoRoutePrefix bool                  `json:"noRoutePrefix,omitempty"`
	EnvExports    []ecosystem.EnvExport `json:"envExports,omitempty"`
	Warnings      []string              `json:"warnings,omitempty"`
	HomeConfig    *homeConfigOutput     `json:"homeConfig,omitempty"`
	InTree        *inTreeOutput         `json:"inTree,omitempty"`
}

type homeConfigOutput struct {
	HomeEnvVar string `json:"homeEnvVar"`
	ConfigPath string `json:"configPath"`
	Content    string `json:"content"`
}

type inTreeOutput struct {
	ConfigPath string `json:"configPath"`
	Outcome    string `json:"outcome"`
	Content    string `json:"content,omitempty"`
}

// env is the case's env.json, the prior environment EnvExports reads, and
// whether the case ships one; a case without one has an empty environment.
func (c *replay) env() (env map[string]string, shipped bool, err error) {
	raw, err := os.ReadFile(filepath.Join(c.dir, "env.json"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, err
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, false, fmt.Errorf("env.json: %w", err)
	}
	return env, true, nil
}

// binding calls the Strategy's renderers directly: the summary stage drives BindHomes
// through a ready gate, but this golden pins each rendering on its own, and
// ApplyInTree needs a Gate that only a live Forwarder and manifest env build.
// Like BindHomes, every renderer gets the first route's prefix.
func (c *replay) binding() ([]byte, error) {
	if c.intercept() {
		return c.interceptBinding()
	}
	routes, err := c.manifestRoutes()
	if err != nil {
		return nil, err
	}
	if len(routes) == 0 || routes[0].Prefix == "" {
		return json.Marshal(bindingOutput{NoRoutePrefix: true})
	}
	port, prefix := c.port, routes[0].Prefix
	rewrites, inTreeRoutes, collisionWarnings := bindregistry.InTreeRoutes(routes, port)

	out := bindingOutput{Warnings: collisionWarnings}
	env, shipped, err := c.env()
	if err != nil {
		return nil, err
	}
	if shipped && c.row.EnvExports == nil {
		return nil, fmt.Errorf("env.json is shipped but row %q has no EnvExports to read it", c.row.Name)
	}
	if c.row.EnvExports != nil {
		var warnings []string
		out.EnvExports, warnings = c.row.EnvExports(port, prefix, func(k string) string { return env[k] }, routes)
		out.Warnings = append(out.Warnings, warnings...)
	}
	if c.row.EnvRefPlaceholders != nil {
		placeholders, err := c.envRefPlaceholders(env)
		if err != nil {
			return nil, err
		}
		out.EnvExports = append(out.EnvExports, placeholders...)
	}
	if hc := c.row.HomeConfig; hc != nil {
		home := &homeConfigOutput{HomeEnvVar: hc.HomeEnvVar, ConfigPath: hc.ConfigPath}
		if c.row.RepoAwareHomeConfig != nil {
			raw, err := os.ReadFile(filepath.Join(c.repo(), c.row.InTreeConfigPath))
			if err != nil && !errors.Is(err, fs.ErrNotExist) {
				return nil, err
			}
			var exports []ecosystem.EnvExport
			var warnings []string
			home.Content, exports, warnings = c.row.RepoAwareHomeConfig(port, prefix, inTreeRoutes, string(raw))
			out.EnvExports = append(out.EnvExports, exports...)
			out.Warnings = append(out.Warnings, warnings...)
		} else {
			home.Content, _ = hc.Render(port, prefix, routes)
		}
		out.HomeConfig = home
	}
	if len(bindregistry.InTreeBindings(c.primaryRows())) > 0 {
		if out.InTree, err = c.inTreeRewrite(rewrites); err != nil {
			return nil, err
		}
	}
	return json.Marshal(out)
}

// interceptBinding is production's bindIntercept as this stage sees it: no
// renderer runs, so no home config, in-tree rewrite or re-pointing export
// exists and the tracked tree is never written; only the inert placeholders
// are exported. It needs no route prefix, unlike Config Binding.
func (c *replay) interceptBinding() ([]byte, error) {
	env, shipped, err := c.env()
	if err != nil {
		return nil, err
	}
	if shipped && c.row.EnvRefPlaceholders == nil {
		return nil, fmt.Errorf("env.json is shipped but row %q has no EnvRefPlaceholders to read it under Intercept Binding", c.row.Name)
	}
	placeholders, err := c.envRefPlaceholders(env)
	if err != nil {
		return nil, err
	}
	return json.Marshal(bindingOutput{Binding: string(registryvocab.BindingIntercept), EnvExports: placeholders})
}

// gitCopy returns a throwaway git copy of repo/ with every file committed, and
// its cleanup: bindregistry reads git-tracked paths only, and a corpus repo/
// inside spindrift's own checkout would otherwise answer from the outer repo. A
// case with no repo/ yields an empty repository.
func (c *replay) gitCopy() (_ string, _ func(), err error) {
	dir, err := os.MkdirTemp("", "ecosystemtest-repo-")
	if err != nil {
		return "", nil, err
	}
	remove := func() { os.RemoveAll(dir) }
	// Remove the local dir, not a named result: a failure return zeroes those
	// before this defer runs.
	defer func() {
		if err != nil {
			remove()
		}
	}()
	if _, serr := os.Stat(c.repo()); serr == nil {
		if err = os.CopyFS(dir, os.DirFS(c.repo())); err != nil {
			return "", nil, err
		}
	} else if !errors.Is(serr, fs.ErrNotExist) {
		return "", nil, serr
	}
	// gc.auto=0 and maintenance.auto=false keep a detached gc from racing the
	// RemoveAll in cleanup.
	for _, args := range [][]string{
		{"init", "-q"},
		{"add", "-A"},
		{"-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false", "commit", "-q", "--allow-empty", "-m", "corpus"},
	} {
		cmd := exec.Command("git", append([]string{"-C", dir, "-c", "gc.auto=0", "-c", "maintenance.auto=false"}, args...)...)
		if out, cerr := cmd.CombinedOutput(); cerr != nil {
			return "", nil, fmt.Errorf("git %v: %w: %s", args, cerr, out)
		}
	}
	return dir, remove, nil
}

// envRefPlaceholders runs bindregistry.EnvRefPlaceholderExports over a
// throwaway git copy of repo/, treating env.json as the process environment.
func (c *replay) envRefPlaceholders(env map[string]string) ([]ecosystem.EnvExport, error) {
	work, cleanup, err := c.gitCopy()
	if err != nil {
		return nil, err
	}
	defer cleanup()
	return bindregistry.EnvRefPlaceholderExports(work, c.row, func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
}

// inTreeRewrite runs ApplyInTreeBinding, the in-tree rewrite's only exported
// seam, over a throwaway git copy of repo/: it rewrites tracked files alone.
func (c *replay) inTreeRewrite(rewrites []bindregistry.HostRewrite) (*inTreeOutput, error) {
	if len(rewrites) == 0 {
		return nil, nil
	}

	work, cleanup, err := c.gitCopy()
	if err != nil {
		return nil, err
	}
	defer cleanup()

	// The replay corpus holds one config per case, so the first bound row is
	// the one under test.
	rows, err := bindregistry.BoundInTreeRows(work, c.row)
	if err != nil {
		return nil, err
	}
	row := rows[0]
	outcome, err := bindregistry.ApplyInTreeBinding(work, row, rewrites)
	if err != nil {
		return nil, err
	}
	res := &inTreeOutput{ConfigPath: row.InTreeConfigPath, Outcome: outcome.String()}
	content, err := os.ReadFile(filepath.Join(work, row.InTreeConfigPath))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	res.Content = string(content)
	return res, nil
}

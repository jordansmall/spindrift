package bindregistry

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
)

// placeholderRow is a stub Strategy: "x.lock" files starting "# v1" are
// identity lockfiles, and .cfg's ${NAME} references need placeholders.
var placeholderRow = ecosystem.Strategy{
	Name:             "stub-placeholder",
	LockfileNames:    []string{"x.lock"},
	IdentityLockfile: func(c []byte) bool { return strings.HasPrefix(string(c), "# v1") },
	EnvRefPlaceholders: &ecosystem.EnvRefPlaceholders{
		ConfigPath: ".cfg",
		Refs: func(content string) []string {
			var names []string
			for _, f := range strings.Fields(content) {
				if n, ok := strings.CutPrefix(f, "$"); ok && !slices.Contains(names, n) {
					names = append(names, n)
				}
			}
			return names
		},
	},
}

const placeholderConfig = "$STUB_PH_TOKEN $STUB_PH_OTHER\n"

func placeholderRepo(t *testing.T, lockfile, lockContent string, config string) string {
	t.Helper()
	dir := newEmptyTestRepo(t)
	if lockfile != "" {
		writeConfig(t, dir, lockfile, lockContent, true)
	}
	if config != "" {
		writeConfig(t, dir, ".cfg", config, true)
	}
	return dir
}

func placeholderNames(exports []ecosystem.EnvExport) []string {
	var names []string
	for _, e := range exports {
		if e.Value != ecosystem.InertPlaceholder {
			names = append(names, "BAD:"+e.Name)
			continue
		}
		names = append(names, e.Name)
	}
	return names
}

func applyPlaceholders(t *testing.T, dir string, rows ...ecosystem.Strategy) bindOutcome {
	t.Helper()
	mountSocketManifest(t, intreeUpstreamRoute)
	return applyReady(dir, rows)
}

func TestApplyInTree_ExportsPlaceholdersForUnsetRefs(t *testing.T) {
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)

	res := applyPlaceholders(t, dir, placeholderRow)
	if !res.ok {
		t.Fatalf("ApplyInTree = false (out=%q)", res.out)
	}
	if got, want := placeholderNames(res.exports), []string{"STUB_PH_TOKEN", "STUB_PH_OTHER"}; !slices.Equal(got, want) {
		t.Errorf("exports = %v, want %v", got, want)
	}
	for _, want := range []string{"stub-placeholder", "x.lock", ".cfg", "STUB_PH_TOKEN, STUB_PH_OTHER"} {
		if !strings.Contains(res.out, want) {
			t.Errorf("out = %q, want it to mention %q", res.out, want)
		}
	}
}

func TestApplyInTree_PlaceholderNeverOverridesSetName(t *testing.T) {
	t.Setenv("STUB_PH_TOKEN", "")
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)

	res := applyPlaceholders(t, dir, placeholderRow)
	if got, want := placeholderNames(res.exports), []string{"STUB_PH_OTHER"}; !slices.Equal(got, want) {
		t.Errorf("exports = %v, want %v (a set-but-empty name is left alone)", got, want)
	}
	if strings.Contains(res.out, "STUB_PH_TOKEN") {
		t.Errorf("out = %q, want the set name unmentioned", res.out)
	}
}

func TestApplyInTree_AllRefsSetPublishesNothing(t *testing.T) {
	t.Setenv("STUB_PH_TOKEN", "real")
	t.Setenv("STUB_PH_OTHER", "real")
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)

	res := applyPlaceholders(t, dir, placeholderRow)
	if res.published || strings.Contains(res.out, "placeholder") {
		t.Errorf("published = %v, out = %q, want nothing", res.published, res.out)
	}
}

func TestEnvRefPlaceholders_IdentityLockfiles(t *testing.T) {
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)
	writeConfig(t, dir, "packages/a/x.lock", "# v1 nested\n", true)
	writeConfig(t, dir, "packages/b/x.lock", "berry: true\n", true)
	writeConfig(t, dir, "untracked/x.lock", "# v1\n", false)

	tracked, err := trackedPaths(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, got, err := envRefPlaceholders(dir, tracked, placeholderRow, func(string) (string, bool) { return "", false })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"packages/a/x.lock", "x.lock"}; !slices.Equal(got, want) {
		t.Errorf("lockfiles = %v, want %v", got, want)
	}
}

// trackSymlink commits relPath as a symlink (git mode 120000) to target.
func trackSymlink(t *testing.T, dir, relPath, target string) {
	t.Helper()
	link := filepath.Join(dir, relPath)
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "add", relPath)
	runGit(t, dir, "commit", "-m", "track symlink "+relPath)
}

// A tracked config or lockfile that is a symlink to a non-regular file reads
// as absent: a directory errors with EISDIR and a fifo with no writer blocks
// forever (issue #2933), and a self-referencing symlink fails with ELOOP, which
// a hostile repo must not turn into a bind failure. The call runs under a timeout so a regression fails
// rather than hangs the suite.
func TestEnvRefPlaceholderExports_NonRegularTrackedFileReadsAsAbsent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("named pipes need syscall.Mkfifo, gated to linux like the other fifo tests")
	}
	cases := map[string]struct {
		linkPath string
		fifo     bool
		loop     bool
	}{
		"config symlink to directory":   {linkPath: ".cfg"},
		"config symlink to fifo":        {linkPath: ".cfg", fifo: true},
		"lockfile symlink to directory": {linkPath: "x.lock"},
		"lockfile symlink to fifo":      {linkPath: "x.lock", fifo: true},
		"config symlink loop":           {linkPath: ".cfg", loop: true},
		"lockfile symlink loop":         {linkPath: "x.lock", loop: true},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			var dir string
			if tc.linkPath == ".cfg" {
				dir = placeholderRepo(t, "x.lock", "# v1\n", "")
			} else {
				dir = placeholderRepo(t, "", "", placeholderConfig)
			}
			target := t.TempDir()
			if tc.fifo {
				target = filepath.Join(target, "some.fifo")
				if err := syscall.Mkfifo(target, 0o600); err != nil {
					t.Fatalf("Mkfifo: %v", err)
				}
			}
			if tc.loop {
				target = tc.linkPath
			}
			trackSymlink(t, dir, tc.linkPath, target)

			type result struct {
				exports []ecosystem.EnvExport
				err     error
			}
			done := make(chan result, 1)
			go func() {
				exports, err := EnvRefPlaceholderExports(dir, placeholderRow, func(string) (string, bool) { return "", false })
				done <- result{exports, err}
			}()
			select {
			case res := <-done:
				if res.err != nil {
					t.Fatalf("EnvRefPlaceholderExports: %v", res.err)
				}
				if len(res.exports) != 0 {
					t.Errorf("exports = %v, want none", placeholderNames(res.exports))
				}
			case <-time.After(5 * time.Second):
				t.Fatal("EnvRefPlaceholderExports hung -- the non-regular-file guard regressed (issue #2933)")
			}
		})
	}
}

func TestEnvRefPlaceholderExports_Gating(t *testing.T) {
	unset := func(string) (string, bool) { return "", false }
	cases := map[string]struct {
		lockfile, content, config string
		untrackedConfig           bool
		row                       ecosystem.Strategy
		want                      []string
	}{
		"matching lockfile":       {lockfile: "x.lock", content: "# v1\n", config: placeholderConfig, row: placeholderRow, want: []string{"STUB_PH_TOKEN", "STUB_PH_OTHER"}},
		"nested lockfile":         {lockfile: "packages/a/x.lock", content: "# v1\n", config: placeholderConfig, row: placeholderRow, want: []string{"STUB_PH_TOKEN", "STUB_PH_OTHER"}},
		"berry-like lockfile":     {lockfile: "x.lock", content: "__metadata:\n", config: placeholderConfig, row: placeholderRow},
		"no lockfile":             {config: placeholderConfig, row: placeholderRow},
		"no config":               {lockfile: "x.lock", content: "# v1\n", row: placeholderRow},
		"untracked config":        {lockfile: "x.lock", content: "# v1\n", config: placeholderConfig, untrackedConfig: true, row: placeholderRow},
		"row without placeholder": {lockfile: "x.lock", content: "# v1\n", config: placeholderConfig, row: func() ecosystem.Strategy { r := placeholderRow; r.EnvRefPlaceholders = nil; return r }()},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			cfg := tc.config
			if tc.untrackedConfig {
				cfg = ""
			}
			dir := placeholderRepo(t, tc.lockfile, tc.content, cfg)
			if tc.untrackedConfig {
				writeConfig(t, dir, ".cfg", tc.config, false)
			}
			exports, err := EnvRefPlaceholderExports(dir, tc.row, unset)
			if err != nil {
				t.Fatal(err)
			}
			if got := placeholderNames(exports); !slices.Equal(got, tc.want) {
				t.Errorf("exports = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestApplyInTree_UntrackedLockfileGetsNoPlaceholders(t *testing.T) {
	dir := placeholderRepo(t, "", "", placeholderConfig)
	writeConfig(t, dir, "x.lock", "# v1\n", false)

	res := applyPlaceholders(t, dir, placeholderRow)
	if res.published {
		t.Errorf("exports = %v, want none", res.exports)
	}
}

func TestApplyInTree_PlaceholdersNeedUsableGate(t *testing.T) {
	dir := placeholderRepo(t, "x.lock", "# v1\n", placeholderConfig)

	for name, gate := range map[string]Gate{"absent": {outcome: gateAbsent}, "unusable": {outcome: gateUnusable, reason: "stub"}} {
		t.Run(name, func(t *testing.T) {
			published := false
			var out strings.Builder
			if !ApplyInTree(&out, dir, []ecosystem.Strategy{placeholderRow}, gate, func([]ecosystem.EnvExport) bool { published = true; return true }) {
				t.Fatalf("ApplyInTree = false (out=%q)", out.String())
			}
			if published {
				t.Error("publish called, want no placeholders without a usable gate")
			}
		})
	}
}

func TestApplyInTree_PlaceholdersPublishOnceWithRepoAwareExports(t *testing.T) {
	dir, _ := repoAwareSetup(t, intreeRegistriesContent, intreeUpstreamRoute)
	writeConfig(t, dir, "x.lock", "# v1\n", true)
	writeConfig(t, dir, ".cfg", placeholderConfig, true)

	calls := 0
	var res bindOutcome
	var out strings.Builder
	gate := ReadyGate(registrymanifest.Manifest{Routes: []registrymanifest.Route{intreeUpstreamRoute}})
	res.ok = ApplyInTree(&out, dir, []ecosystem.Strategy{intreeRepoAwareRow, placeholderRow}, gate, func(e []ecosystem.EnvExport) bool {
		calls++
		res.exports = e
		return true
	})
	if !res.ok || calls != 1 {
		t.Fatalf("ok = %v, publish calls = %d, want true and 1 (out=%q)", res.ok, calls, out.String())
	}
	if v, ok := exportValue(res, "STUB_REPO_AWARE_R0_TOKEN"); !ok || v != "placeholder" {
		t.Errorf("exports = %v, want the repo-aware export", res.exports)
	}
	if v, ok := exportValue(res, "STUB_PH_TOKEN"); !ok || v != ecosystem.InertPlaceholder {
		t.Errorf("exports = %v, want the inert placeholder", res.exports)
	}
}

// A row with no IdentityLockfile (cargo) is not lockfile-gated: its tracked
// config alone triggers the exports.
func TestEnvRefPlaceholderExports_RowWithoutIdentityLockfile(t *testing.T) {
	unset := func(string) (string, bool) { return "", false }
	row := placeholderRow
	row.IdentityLockfile = nil

	dir := placeholderRepo(t, "", "", placeholderConfig)
	exports, err := EnvRefPlaceholderExports(dir, row, unset)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := placeholderNames(exports), []string{"STUB_PH_TOKEN", "STUB_PH_OTHER"}; !slices.Equal(got, want) {
		t.Errorf("tracked config: exports = %v, want %v", got, want)
	}

	untracked := placeholderRepo(t, "", "", "")
	writeConfig(t, untracked, ".cfg", placeholderConfig, false)
	exports, err = EnvRefPlaceholderExports(untracked, row, unset)
	if err != nil {
		t.Fatal(err)
	}
	if len(exports) != 0 {
		t.Errorf("untracked config: exports = %v, want none", exports)
	}
}

func TestApplyInTree_PlaceholderSummaryWithoutLockfile(t *testing.T) {
	row := placeholderRow
	row.IdentityLockfile = nil
	dir := placeholderRepo(t, "", "", placeholderConfig)

	res := applyPlaceholders(t, dir, row)
	if got, want := placeholderNames(res.exports), []string{"STUB_PH_TOKEN", "STUB_PH_OTHER"}; !slices.Equal(got, want) {
		t.Fatalf("exports = %v, want %v", got, want)
	}
	if strings.Contains(res.out, "lockfile") || strings.Contains(res.out, "()") {
		t.Errorf("out = %q, want no lockfile parenthetical", res.out)
	}
}

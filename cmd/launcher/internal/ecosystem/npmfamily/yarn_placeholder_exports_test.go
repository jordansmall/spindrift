package npmfamily_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/bindregistry"
	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/ecosystem/npmfamily"
)

// The .npmrc placeholder is for yarn classic only, so a repo with no
// yarn.lock, or only a berry one, exports nothing. This runs the real Yarn row
// here because core packages must not import an ecosystem package (ADR 0048).
func TestYarnRowExportsPlaceholdersOnlyForClassicLockfile(t *testing.T) {
	unset := func(string) (string, bool) { return "", false }
	cases := map[string]struct {
		lockfile string
		want     []string
	}{
		"no yarn.lock":      {},
		"berry yarn.lock":   {lockfile: "__metadata:\n  version: 6\n"},
		"classic yarn.lock": {lockfile: "# yarn lockfile v1\n", want: []string{"SOME_VAR"}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			files := map[string]string{".npmrc": "//registry.example/:_authToken=${SOME_VAR}\n"}
			if tc.lockfile != "" {
				files["yarn.lock"] = tc.lockfile
			}
			args := []string{"add"}
			for file, content := range files {
				if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o644); err != nil {
					t.Fatal(err)
				}
				args = append(args, file)
			}
			for _, a := range [][]string{{"init", "-q"}, args} {
				cmd := exec.Command("git", a...)
				cmd.Dir = dir
				if out, err := cmd.CombinedOutput(); err != nil {
					t.Fatalf("git %v: %v\n%s", a, err, out)
				}
			}

			exports, err := bindregistry.EnvRefPlaceholderExports(dir, npmfamily.Yarn, unset)
			if err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, e := range exports {
				if e.Value != ecosystem.InertPlaceholder {
					t.Errorf("export %s = %q, want the inert placeholder", e.Name, e.Value)
				}
				got = append(got, e.Name)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("exports = %v, want %v", got, tc.want)
			}
		})
	}
}

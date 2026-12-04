package bindregistry

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/ecosystem"
	"spindrift.dev/launcher/internal/registrymanifest"
)

const filterHelperEnv = "SPINDRIFT_TEST_LOCKFILE_FILTER_HELPER"

// TestMain lets the test binary stand in for driver-exec: git runs it as the
// filter command with `lockfile-filter <direction> <map>` arguments.
func TestMain(m *testing.M) {
	if os.Getenv(filterHelperEnv) == "1" {
		if len(os.Args) != 4 || os.Args[1] != "lockfile-filter" {
			os.Exit(2)
		}
		direction, err := ParseLockfileFilterDirection(os.Args[2])
		if err == nil {
			err = RunLockfileFilter(direction, os.Args[3], os.Stdin, os.Stdout)
		}
		if err != nil {
			os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

const (
	realURL = "https://registry.acme.test/"
	fwdURL  = "http://127.0.0.1:4321/registry-acme-test/"
	pubURL  = "https://registry.yarnpkg.com/"
)

var yarnV1Row = ecosystem.Strategy{
	Name:             "stub-yarn",
	LockfileNames:    []string{"yarn.lock"},
	IdentityLockfile: func(c []byte) bool { return strings.Contains(string(c), "# yarn lockfile v1") },
}

func readyFilterGate() Gate {
	return Gate{
		outcome:  gateReady,
		port:     4321,
		manifest: registrymanifest.Manifest{Routes: filterRoutes()},
	}
}

func v1Lock(body string) string {
	return "# yarn lockfile v1\n\n\n" + body
}

func lockBody(host string) string {
	return "left-pad@^1.0.0:\n  version \"1.3.0\"\n  resolved \"" + host + "left-pad/-/left-pad-1.3.0.tgz#abc\"\n\n"
}

func filterRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	t.Setenv(filterHelperEnv, "1")
	dir := newEmptyTestRepo(t)
	for rel, content := range files {
		writeConfig(t, dir, rel, content, false)
	}
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "init")
	return dir
}

func armFilter(t *testing.T, dir string) string {
	t.Helper()
	var out strings.Builder
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ArmLockfileFilter(&out, dir, []ecosystem.Strategy{yarnV1Row}, readyFilterGate(), exe)
	return out.String()
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func gitPath(dir, p string) string {
	return filepath.Join(dir, ".git", p)
}

func gitFails(dir string, args ...string) bool {
	return exec.Command("git", append(gitQuietArgs(dir), args...)...).Run() != nil
}

func TestArmLockfileFilter_SmudgesWorktreeAndStaysClean(t *testing.T) {
	dir := filterRepo(t, map[string]string{
		"yarn.lock": v1Lock(lockBody(realURL) + lockBody(pubURL)),
	})
	summary := armFilter(t, dir)

	got := readFile(t, filepath.Join(dir, "yarn.lock"))
	if !strings.Contains(got, fwdURL) || strings.Contains(got, realURL) {
		t.Errorf("routed host not smudged: %s", got)
	}
	if !strings.Contains(got, pubURL) {
		t.Errorf("unrouted host changed: %s", got)
	}
	if st := gitOutput(t, dir, "status", "--porcelain"); st != "" {
		t.Errorf("git status after arm = %q, want clean", st)
	}
	if !strings.Contains(summary, "==> "+yarnV1Row.Name+" lockfile yarn.lock armed") || !strings.Contains(summary, "127.0.0.1:4321") {
		t.Errorf("summary = %q, want it to name the lockfile and Forwarder", summary)
	}
}

func TestArmLockfileFilter_NestedArmedBerryUntouched(t *testing.T) {
	berry := "__metadata:\n  version: 6\n\n\"a@npm:1\":\n  resolved: \"" + realURL + "a.tgz\"\n"
	dir := filterRepo(t, map[string]string{
		"packages/a/yarn.lock": v1Lock(lockBody(realURL)),
		"packages/b/yarn.lock": berry,
	})
	armFilter(t, dir)

	if !strings.Contains(readFile(t, filepath.Join(dir, "packages/a/yarn.lock")), fwdURL) {
		t.Error("nested v1 lockfile not smudged")
	}
	if readFile(t, filepath.Join(dir, "packages/b/yarn.lock")) != berry {
		t.Error("berry lockfile changed")
	}
	attrs := readFile(t, gitPath(dir, "info/attributes"))
	if !strings.Contains(attrs, "/packages/a/yarn.lock filter=") || strings.Contains(attrs, "packages/b") {
		t.Errorf("info/attributes = %q", attrs)
	}
}

func TestArmLockfileFilter_CommitRecordsUpstreamURLs(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	armFilter(t, dir)

	lock := filepath.Join(dir, "yarn.lock")
	edited := readFile(t, lock) + "right-pad@^1.0.0:\n  resolved \"" + fwdURL + "right-pad/-/right-pad-1.0.0.tgz\"\n"
	if err := os.WriteFile(lock, []byte(edited), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "commit", "-am", "add right-pad")

	head := gitOutput(t, dir, "show", "HEAD:yarn.lock")
	if strings.Contains(head, "127.0.0.1") || !strings.Contains(head, realURL+"right-pad") {
		t.Errorf("committed lockfile = %q, want only upstream URLs", head)
	}
	if d := gitOutput(t, dir, "diff", "HEAD"); d != "" {
		t.Errorf("git diff HEAD = %q, want empty", d)
	}
}

func TestArmLockfileFilter_RebaseTouchingLockfile(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	base := strings.TrimSpace(gitOutput(t, dir, "rev-parse", "--abbrev-ref", "HEAD"))
	lock := filepath.Join(dir, "yarn.lock")
	orig := readFile(t, lock)
	runGit(t, dir, "checkout", "-b", "feature")
	if err := os.WriteFile(lock, []byte(orig+"feature@1:\n  resolved \""+realURL+"feature.tgz\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "commit", "-am", "feature")
	runGit(t, dir, "checkout", base)
	if err := os.WriteFile(lock, []byte("# yarn lockfile v1\n\n\nmain@1:\n  resolved \""+realURL+"main.tgz\"\n\n"+strings.TrimPrefix(orig, "# yarn lockfile v1\n\n\n")), 0o644); err != nil {
		t.Fatal(err)
	}
	runGit(t, dir, "commit", "-am", "main")
	runGit(t, dir, "checkout", "feature")

	armFilter(t, dir)
	runGit(t, dir, "rebase", base)

	head := gitOutput(t, dir, "show", "HEAD:yarn.lock")
	if !strings.Contains(head, "main.tgz") || !strings.Contains(head, "feature.tgz") || strings.Contains(head, "127.0.0.1") {
		t.Errorf("rebased lockfile = %q", head)
	}
}

func TestArmLockfileFilter_BrokenFilterFailsGit(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	armFilter(t, dir)
	if err := os.Remove(gitPath(dir, LockfileFilterMapName)); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "yarn.lock")
	if err := os.WriteFile(lock, []byte(readFile(t, lock)+"x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !gitFails(dir, "add", "yarn.lock") {
		t.Error("git add succeeded with a broken filter, want failure")
	}
}

func TestDisarmLockfileFilter_RestoresRealURLsKeepsEdits(t *testing.T) {
	dir := filterRepo(t, map[string]string{
		"yarn.lock": v1Lock(lockBody(realURL)),
		"keep.txt":  "x\n",
	})
	armFilter(t, dir)
	attrs := gitPath(dir, "info/attributes")
	if err := os.WriteFile(attrs, []byte("*.txt text\n"+readFile(t, attrs)), 0o644); err != nil {
		t.Fatal(err)
	}
	lock := filepath.Join(dir, "yarn.lock")
	if err := os.WriteFile(lock, []byte(readFile(t, lock)+"new@1:\n  resolved \""+fwdURL+"new.tgz\"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	if DisarmLockfileFilter(dir, &out) {
		t.Fatalf("DisarmLockfileFilter failed: %s", out.String())
	}

	got := readFile(t, lock)
	if strings.Contains(got, "127.0.0.1") || !strings.Contains(got, realURL+"new.tgz") {
		t.Errorf("worktree after disarm = %q", got)
	}
	if !gitFails(dir, "config", "--local", "--get-regexp", "^filter\\.") {
		t.Error("filter config still present")
	}
	if a := readFile(t, attrs); strings.Contains(a, "filter=") || !strings.Contains(a, "*.txt text") {
		t.Errorf("info/attributes = %q, want only the foreign line", a)
	}
	if _, err := os.Stat(gitPath(dir, LockfileFilterMapName)); err == nil {
		t.Error("map file still present")
	}
	if st := gitOutput(t, dir, "status", "--porcelain"); st != " M yarn.lock\n" {
		t.Errorf("git status = %q, want only the real edit", st)
	}
	if d := gitOutput(t, dir, "diff"); strings.Contains(d, "127.0.0.1") {
		t.Errorf("diff shows Forwarder URLs: %s", d)
	}

	out.Reset()
	if DisarmLockfileFilter(dir, &out) || out.Len() != 0 {
		t.Errorf("second disarm = failed/noisy: %q", out.String())
	}
}

func TestDisarmLockfileFilter_RestoresPreexistingAttributesByteForByte(t *testing.T) {
	for name, before := range map[string]string{
		"no trailing newline":            "*.txt text",
		"trailing newline":               "*.txt text\n",
		"whitespace only":                "  \n",
		"whitespace only, no newline":    "  ",
		"blank lines around, no newline": "\n*.txt text\n\n# end",
	} {
		t.Run(name, func(t *testing.T) {
			dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
			attrs := gitPath(dir, "info/attributes")
			if err := os.MkdirAll(filepath.Dir(attrs), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(attrs, []byte(before), 0o644); err != nil {
				t.Fatal(err)
			}
			armFilter(t, dir)

			var out strings.Builder
			if DisarmLockfileFilter(dir, &out) {
				t.Fatalf("DisarmLockfileFilter failed: %s", out.String())
			}
			if got := readFile(t, attrs); got != before {
				t.Errorf("info/attributes after arm+disarm = %q, want %q", got, before)
			}
		})
	}
}

func TestDisarmLockfileFilter_RemovesAttributesItCreated(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	armFilter(t, dir)
	var out strings.Builder
	if DisarmLockfileFilter(dir, &out) {
		t.Fatalf("DisarmLockfileFilter failed: %s", out.String())
	}
	if _, err := os.Stat(gitPath(dir, "info/attributes")); err == nil {
		t.Error("info/attributes created by arm survived disarm")
	}
}

func TestRewriteThroughFilter_LeavesAbsentPathsAndReportsOtherLstatErrors(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	mapPath := filepath.Join(dir, "map")
	for name, path := range map[string]string{
		"missing":                   filepath.Join(dir, "gone"),
		"parent replaced by a file": filepath.Join(file, "yarn.lock"),
	} {
		if err := rewriteThroughFilter(LockfileFilterClean, mapPath, path); err != nil {
			t.Errorf("rewriteThroughFilter on %s = %v, want nil", name, err)
		}
	}
	if err := rewriteThroughFilter(LockfileFilterClean, mapPath, filepath.Join(dir, strings.Repeat("x", 300))); err == nil {
		t.Error("rewriteThroughFilter swallowed an Lstat error that is not an absent path")
	}
}

func TestDisarmLockfileFilter_NothingArmedIsNoop(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	var out strings.Builder
	if DisarmLockfileFilter(dir, &out) || out.Len() != 0 {
		t.Errorf("disarm with nothing armed = failed/noisy: %q", out.String())
	}
	if _, err := os.Stat(gitPath(dir, "info/attributes")); err == nil {
		t.Error("disarm created info/attributes")
	}
}

func TestArmLockfileFilter_NeedsReadyGateAndPairs(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	rows := []ecosystem.Strategy{yarnV1Row}
	noScheme := Gate{outcome: gateReady, port: 4321, manifest: registrymanifest.Manifest{
		Routes: []registrymanifest.Route{{Prefix: "r", UpstreamHost: "registry.acme.test"}},
	}}
	for name, gate := range map[string]Gate{
		"absent":   {},
		"unusable": {outcome: gateUnusable, reason: "bad"},
		"no pairs": noScheme,
	} {
		var out strings.Builder
		ArmLockfileFilter(&out, dir, rows, gate, "/bin/false")
		if _, err := os.Stat(gitPath(dir, "info/attributes")); err == nil {
			t.Errorf("%s: info/attributes written", name)
		}
		if !gitFails(dir, "config", "--local", "--get-regexp", "^filter\\.") {
			t.Errorf("%s: filter config written", name)
		}
		if out.Len() != 0 {
			t.Errorf("%s: stdout = %q", name, out.String())
		}
	}
}

func TestArmLockfileFilter_SkipsUnsafePathWithWarning(t *testing.T) {
	dir := filterRepo(t, map[string]string{"a b/yarn.lock": v1Lock(lockBody(realURL))})
	var out strings.Builder
	ArmLockfileFilter(&out, dir, []ecosystem.Strategy{yarnV1Row}, readyFilterGate(), "/bin/false")
	if !strings.Contains(out.String(), "WARNING") || !strings.Contains(out.String(), "a b/yarn.lock") {
		t.Errorf("stdout = %q, want a warning naming the path", out.String())
	}
	if strings.Contains(readFile(t, filepath.Join(dir, "a b/yarn.lock")), fwdURL) {
		t.Error("skipped lockfile was smudged")
	}
}

func TestArmLockfileFilter_UnmergedUnrelatedPathStillArms(t *testing.T) {
	t.Setenv(filterHelperEnv, "1")
	dir := newEmptyTestRepo(t)
	writeConfig(t, dir, "yarn.lock", v1Lock(lockBody(realURL)), false)
	runGit(t, dir, "add", "-A")
	runGit(t, dir, "commit", "-m", "lock")
	makeUnmerged(t, dir, "other.txt")

	armFilter(t, dir)

	lock := filepath.Join(dir, "yarn.lock")
	if got := readFile(t, lock); !strings.Contains(got, fwdURL) || strings.Contains(got, realURL) {
		t.Errorf("working-tree lockfile not smudged: %s", got)
	}
	if st := gitOutput(t, dir, "status", "--porcelain"); strings.Contains(st, "yarn.lock") || !strings.Contains(st, "UU other.txt") {
		t.Errorf("git status = %q, want only other.txt unmerged", st)
	}
	var out strings.Builder
	if DisarmLockfileFilter(dir, &out) {
		t.Errorf("disarm failed: %q", out.String())
	}
	if got := readFile(t, lock); !strings.Contains(got, realURL) || strings.Contains(got, fwdURL) {
		t.Errorf("lockfile not restored: %s", got)
	}
}

func TestArmLockfileFilter_FailedArmLeavesNothingBehind(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
	lock := filepath.Join(dir, "yarn.lock")
	before := readFile(t, lock)
	// A held config lock fails the first filter config write, after the map
	// file is already written.
	if err := os.WriteFile(gitPath(dir, "config.lock"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	var out strings.Builder
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ArmLockfileFilter(&out, dir, []ecosystem.Strategy{yarnV1Row}, readyFilterGate(), exe)
	for _, want := range []string{"registry binding: arm lockfile filter:", "==> WARNING: " + LockfileFilterSkippedWarning} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("stdout %q lacks %q", out.String(), want)
		}
	}
	if strings.Contains(out.String(), "revert lockfile filter") {
		t.Errorf("disarm reported a failure: %q", out.String())
	}
	if _, err := os.Stat(gitPath(dir, LockfileFilterMapName)); !os.IsNotExist(err) {
		t.Errorf("map file left behind (stat err %v)", err)
	}
	if _, err := os.Stat(gitPath(dir, "info/attributes")); err == nil {
		if attrs := readFile(t, gitPath(dir, "info/attributes")); strings.Contains(attrs, lockfileFilterName) {
			t.Errorf("attributes entry left behind: %q", attrs)
		}
	}
	if got := readFile(t, lock); got != before {
		t.Errorf("lockfile changed: %q, want %q", got, before)
	}
	if err := os.Remove(gitPath(dir, "config.lock")); err != nil {
		t.Fatal(err)
	}
	if cfg := readFile(t, gitPath(dir, "config")); strings.Contains(cfg, lockfileFilterName) {
		t.Errorf("filter config left behind: %q", cfg)
	}
}

// A stale Forwarder pin already committed (crashed or pre-filter run) must
// survive the disarm's clean pass as a scan hit: HEAD still ships it.
func TestDisarmLockfileFilter_CommittedForwarderPinStillScanned(t *testing.T) {
	dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(fwdURL))})
	armFilter(t, dir)

	var out strings.Builder
	if DisarmLockfileFilter(dir, &out) {
		t.Fatalf("DisarmLockfileFilter failed: %s", out.String())
	}
	if got := readFile(t, filepath.Join(dir, "yarn.lock")); strings.Contains(got, "127.0.0.1") {
		t.Fatalf("worktree after disarm = %q, want real URLs", got)
	}

	hits, err := ScanLockfilesForForwarder(dir, 4321, []ecosystem.Strategy{yarnV1Row})
	if err != nil {
		t.Fatalf("ScanLockfilesForForwarder: %v", err)
	}
	if len(hits) != 1 || hits[0].Path != "yarn.lock" {
		t.Fatalf("hits = %+v, want one hit for yarn.lock", hits)
	}
}

func TestArmLockfileFilter_KeepsIndexFlagsAcrossArmAndDisarm(t *testing.T) {
	for _, tc := range []struct{ flag, tag string }{
		{"--assume-unchanged", "h"},
		{"--skip-worktree", "S"},
	} {
		t.Run(tc.flag, func(t *testing.T) {
			dir := filterRepo(t, map[string]string{"yarn.lock": v1Lock(lockBody(realURL))})
			runGit(t, dir, "update-index", tc.flag, "yarn.lock")
			want := tc.tag + " yarn.lock\n"

			armFilter(t, dir)
			if got := gitOutput(t, dir, "ls-files", "-v", "yarn.lock"); got != want {
				t.Errorf("ls-files -v after arm = %q, want %q", got, want)
			}
			var out strings.Builder
			if DisarmLockfileFilter(dir, &out) {
				t.Fatalf("DisarmLockfileFilter failed: %s", out.String())
			}
			if got := gitOutput(t, dir, "ls-files", "-v", "yarn.lock"); got != want {
				t.Errorf("ls-files -v after disarm = %q, want %q", got, want)
			}
		})
	}
}

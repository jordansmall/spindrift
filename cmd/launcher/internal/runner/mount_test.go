package runner

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/agentpaths"
	"spindrift.dev/launcher/internal/runner/runnertest"
)

// Both sides of the Target comparison read agentpaths.PromptsDir, so only
// the "regen is clean" check catches a rename; this pins that BuildMountSpecs
// targets the generated constant, not a stray literal (issue #2531).
func TestBuildMountSpecs_PromptDirMounted(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{PromptDir: dir}, Box{})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == agentpaths.PromptsDir {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a /agent/prompts spec in %+v", specs)
	}
	if found.Source != dir {
		t.Errorf("Source = %q, want %q", found.Source, dir)
	}
	if !found.ReadOnly {
		t.Errorf("prompt-dir mount must be read-only")
	}
	want := "==> SPINDRIFT_PROMPT_DIR set; mounting " + dir + " over the baked prompt\n"
	if found.Message != want {
		t.Errorf("Message = %q, want %q", found.Message, want)
	}
}

func promptsSpecs(specs []MountSpec) []MountSpec {
	var out []MountSpec
	for _, s := range specs {
		if s.Target == agentpaths.PromptsDir {
			out = append(out, s)
		}
	}
	return out
}

// The prompt is baked into the image, so an unset PromptDir mounts nothing
// and says nothing about SPINDRIFT_PROMPT_DIR.
func TestBuildMountSpecs_PromptDirUnset_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{})

	if got := promptsSpecs(specs); len(got) != 0 {
		t.Errorf("unexpected prompts spec: %+v", got)
	}
	for _, s := range specs {
		if strings.Contains(s.Message, "SPINDRIFT_PROMPT_DIR") {
			t.Errorf("unexpected SPINDRIFT_PROMPT_DIR message: %+v", s)
		}
	}
}

func TestBuildMountSpecs_PromptDirMissing_NoMount(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "does-not-exist")
	specs := BuildMountSpecs(MountParams{PromptDir: missing}, Box{})

	if got := promptsSpecs(specs); len(got) != 0 {
		t.Errorf("unexpected prompts spec for missing dir: %+v", got)
	}
	for _, s := range specs {
		if s.Source == missing || strings.Contains(s.Message, "SPINDRIFT_PROMPT_DIR") {
			t.Errorf("unexpected spec for missing dir: %+v", s)
		}
	}
}

// The override binds the directory, not individual files, so every prompt in
// it reaches the Box through a single mount.
func TestBuildMountSpecs_PromptDirBindsWholeDirectory(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"issue-prompt.md", "scout-prompt.md", "review-prompt.md"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	specs := BuildMountSpecs(MountParams{PromptDir: dir}, Box{})

	got := promptsSpecs(specs)
	if len(got) != 1 {
		t.Fatalf("want exactly one prompts spec, got %+v", got)
	}
	if got[0].Source != dir {
		t.Errorf("Source = %q, want the directory %q", got[0].Source, dir)
	}
}

func TestBuildMountSpecs_DriverCacheDirMountedWritable(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{DriverSessionCacheDir: "/home/agent/.claude/projects"}, Box{DriverCacheDir: dir})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == "/home/agent/.claude/projects" {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a driver-cache spec in %+v", specs)
	}
	if found.Source != dir {
		t.Errorf("Source = %q, want %q", found.Source, dir)
	}
	if found.ReadOnly {
		t.Errorf("driver-cache mount must be writable, not read-only")
	}
	if found.Message != "" {
		t.Errorf("driver-cache mount must be silent; got Message = %q", found.Message)
	}
}

// A Driver that declares no session-state dir gives the host cache no in-box
// target to mount over, so a present DriverCacheDir yields no spec (issue
// #448).
func TestBuildMountSpecs_DriverSessionCacheDirUndeclared_NoMount(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{}, Box{DriverCacheDir: dir})

	for _, s := range specs {
		if s.Source == dir {
			t.Errorf("unexpected driver-cache spec when DriverSessionCacheDir is undeclared: %+v", specs)
		}
	}
}

func TestBuildMountSpecs_SkillsDirMounted(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{SkillsDir: dir}, Box{})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == "/operator-skills" {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a skills-dir spec in %+v", specs)
	}
	if found.Source != dir {
		t.Errorf("Source = %q, want %q", found.Source, dir)
	}
	if !found.ReadOnly {
		t.Errorf("skills-dir mount must be read-only")
	}
	want := "==> SPINDRIFT_SKILLS_DIR set; mounting " + dir + " over /operator-skills\n"
	if found.Message != want {
		t.Errorf("Message = %q, want %q", found.Message, want)
	}
}

func TestBuildMountSpecs_SkillsDirUnset_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{})

	for _, s := range specs {
		if s.Target == "/operator-skills" {
			t.Errorf("unexpected skills-dir spec when SkillsDir is empty: %+v", specs)
		}
	}
}

// candidateMount requires an existing directory, so a SkillsDir naming a
// missing path yields no /operator-skills mount.
func TestBuildMountSpecs_SkillsDirMissing_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{SkillsDir: filepath.Join(t.TempDir(), "absent")}, Box{})

	for _, s := range specs {
		if s.Target == "/operator-skills" {
			t.Errorf("unexpected skills-dir spec for a nonexistent SkillsDir: %+v", specs)
		}
	}
}

// ADR 0033: the code-in mount is read-only so the operator's Accumulation repo
// stays single-writer.
func TestBuildMountSpecs_MirrorDirMountedReadOnly(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{}, Box{MirrorDir: dir})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == MirrorTarget {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a /repo spec in %+v", specs)
	}
	if found.Source != dir {
		t.Errorf("Source = %q, want %q", found.Source, dir)
	}
	if !found.ReadOnly {
		t.Errorf("accumulation-repo mount must be read-only")
	}
}

// Issue #3957: dispatch's needsOutbox (internal/dispatch/box.go) is the sole
// decider of Box.OutboxDir; the runner mounts it writable whenever set,
// independent of MountParams.
func TestBuildMountSpecs_OutboxDirSet_MountedWritable(t *testing.T) {
	dir := t.TempDir()
	specs := BuildMountSpecs(MountParams{}, Box{OutboxDir: dir})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == "/outbox" {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected an /outbox spec in %+v", specs)
	}
	if found.Source != dir {
		t.Errorf("Source = %q, want %q", found.Source, dir)
	}
	if found.ReadOnly {
		t.Errorf("outbox mount must be writable, not read-only")
	}
}

func TestBuildMountSpecs_OutboxDirEmpty_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{})

	for _, s := range specs {
		if s.Target == "/outbox" {
			t.Errorf("unexpected /outbox spec when OutboxDir is unset: %+v", specs)
		}
	}
}

// The /repo mount exists only for local's Accumulation repo or a per-Pass
// host-fetched mirror (read-only github/forgejo): a Box with no MirrorDir gets
// none.
func TestBuildMountSpecs_NoMirrorDir_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{})
	for _, s := range specs {
		if s.Target == MirrorTarget {
			t.Errorf("unexpected /repo spec: %+v", s)
		}
	}
}

// The /repo mount stays gated on candidateMount: a MirrorDir that does not
// exist on the host mounts nothing.
func TestBuildMountSpecs_AbsentMirrorDir_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{MirrorDir: filepath.Join(t.TempDir(), "missing")})

	for _, s := range specs {
		if s.Target == MirrorTarget {
			t.Errorf("unexpected /repo spec when MirrorDir is absent: %+v", specs)
		}
	}
}

// Issue #3471 removed MountParams' HostMediatedIssueTracker and
// LocalIssuesDir; this is the discriminating pin against their return.
func TestMountParams_TakesNoIssuesDirInput(t *testing.T) {
	typ := reflect.TypeOf(MountParams{})
	for i := 0; i < typ.NumField(); i++ {
		name := typ.Field(i).Name
		// The substrings match both removed fields' names; a re-add
		// containing neither is past this heuristic's reach, which is why
		// TestBuildMountSpecs_NeverProducesIssuesMount guards the output too.
		if strings.Contains(name, "Issue") || strings.Contains(name, "Tracker") {
			t.Errorf("MountParams.%s: field name suggests an issues-dir or tracker-gating mount input; the /issues mount was removed by issue #3471", name)
		}
	}
}

// Not discriminating for issue #3471 on its own; it keeps the /issues absence
// non-vacuous by asserting every other mount still comes out of a fully
// populated MountParams and Box.
func TestBuildMountSpecs_NeverProducesIssuesMount(t *testing.T) {
	promptDir := t.TempDir()
	skillsDir := t.TempDir()
	cacheDir := t.TempDir()
	repoDir := t.TempDir()
	outboxDir := t.TempDir()

	specs := BuildMountSpecs(MountParams{
		PromptDir:             promptDir,
		SkillsDir:             skillsDir,
		DriverSessionCacheDir: "/home/agent/.claude/projects",
	}, Box{DriverCacheDir: cacheDir, OutboxDir: outboxDir, MirrorDir: repoDir})

	wantTargets := []string{
		agentpaths.PromptsDir,
		"/operator-skills",
		"/home/agent/.claude/projects",
		MirrorTarget,
		"/outbox",
	}
	for _, want := range wantTargets {
		found := false
		for _, s := range specs {
			if s.Target == want {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("expected a %s spec in %+v", want, specs)
		}
	}

	for _, s := range specs {
		if s.Target == "/issues" {
			t.Errorf("unexpected /issues spec: %+v", specs)
		}
	}
}

// candidateMount rejects a unix socket; candidateSocketMount accepts one.
func TestCandidateSocketMount_RealSocket(t *testing.T) {
	sock := runnertest.NewTestSocket(t, "registry-proxy.sock")

	spec, ok := candidateSocketMount(sock, "/registry-proxy.sock")
	if !ok {
		t.Fatalf("expected a mount for socket %s", sock)
	}
	if spec.Source != sock {
		t.Errorf("Source = %q, want %q", spec.Source, sock)
	}
	if spec.Target != "/registry-proxy.sock" {
		t.Errorf("Target = %q, want /registry-proxy.sock", spec.Target)
	}
	if spec.ReadOnly {
		t.Errorf("socket mount must be writable, not read-only")
	}
}

func TestCandidateSocketMount_RegularFile_NoMount(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "not-a-socket")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	if _, ok := candidateSocketMount(path, "/registry-proxy.sock"); ok {
		t.Errorf("expected no mount for a regular file at %s", path)
	}
}

func TestCandidateSocketMount_Directory_NoMount(t *testing.T) {
	dir := t.TempDir()

	if _, ok := candidateSocketMount(dir, "/registry-proxy.sock"); ok {
		t.Errorf("expected no mount for a directory at %s", dir)
	}
}

func TestCandidateSocketMount_EmptyPath_NoMount(t *testing.T) {
	if _, ok := candidateSocketMount("", "/registry-proxy.sock"); ok {
		t.Errorf("expected no mount for an empty source path")
	}
}

// ADR 0044 fixes the in-box target at /registry-proxy.sock.
func TestBuildMountSpecs_RegistryProxySocketMounted(t *testing.T) {
	sock := runnertest.NewTestSocket(t, "registry-proxy.sock")
	specs := BuildMountSpecs(MountParams{}, Box{Sockets: []SocketMount{{Source: sock, Target: RegistryProxySocketTarget}}})

	var found *MountSpec
	for i := range specs {
		if specs[i].Target == "/registry-proxy.sock" {
			found = &specs[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a /registry-proxy.sock spec in %+v", specs)
	}
	if found.Source != sock {
		t.Errorf("Source = %q, want %q", found.Source, sock)
	}
	if found.ReadOnly {
		t.Errorf("registry-proxy socket mount must be writable, not read-only")
	}
}

func TestBuildMountSpecs_RegistryProxySocketUnset_NoMount(t *testing.T) {
	specs := BuildMountSpecs(MountParams{}, Box{})

	for _, s := range specs {
		if s.Target == "/registry-proxy.sock" {
			t.Errorf("unexpected /registry-proxy.sock spec when Box.Sockets is unset: %+v", specs)
		}
	}
}

// issue #3723: BuildMountSpecs mounts every entry of Box.Sockets, in order,
// each at its own fixed target — not just a single hardcoded socket.
func TestBuildMountSpecs_MultipleSockets_OneWritableSpecEach(t *testing.T) {
	sockA := runnertest.NewTestSocket(t, "registry-proxy.sock")
	sockB := runnertest.NewTestSocket(t, "signal.sock")
	box := Box{Sockets: []SocketMount{
		{Source: sockA, Target: RegistryProxySocketTarget},
		{Source: sockB, Target: SignalSocketTarget},
	}}

	specs := BuildMountSpecs(MountParams{}, box)

	if len(specs) != 2 {
		t.Fatalf("want 2 specs, got %d: %+v", len(specs), specs)
	}
	if specs[0].Source != sockA || specs[0].Target != RegistryProxySocketTarget {
		t.Errorf("specs[0] = %+v, want Source=%q Target=%q", specs[0], sockA, RegistryProxySocketTarget)
	}
	if specs[1].Source != sockB || specs[1].Target != SignalSocketTarget {
		t.Errorf("specs[1] = %+v, want Source=%q Target=%q", specs[1], sockB, SignalSocketTarget)
	}
	for _, s := range specs {
		if s.ReadOnly {
			t.Errorf("socket mount %+v must be writable, not read-only", s)
		}
	}
}

// A non-existent or non-socket source is dropped, but a good entry
// elsewhere in the list still mounts (issue #3723).
func TestBuildMountSpecs_MultipleSockets_SkipsBadEntryKeepsGoodOne(t *testing.T) {
	sockA := runnertest.NewTestSocket(t, "registry-proxy.sock")
	box := Box{Sockets: []SocketMount{
		{Source: filepath.Join(t.TempDir(), "does-not-exist.sock"), Target: SignalSocketTarget},
		{Source: sockA, Target: RegistryProxySocketTarget},
	}}

	specs := BuildMountSpecs(MountParams{}, box)

	if len(specs) != 1 {
		t.Fatalf("want 1 spec, got %d: %+v", len(specs), specs)
	}
	if specs[0].Source != sockA || specs[0].Target != RegistryProxySocketTarget {
		t.Errorf("specs[0] = %+v, want Source=%q Target=%q", specs[0], sockA, RegistryProxySocketTarget)
	}
}

func TestBuildMountSpecs_CredentialDirMountedReadOnly(t *testing.T) {
	dir := t.TempDir()
	for _, s := range BuildMountSpecs(MountParams{CredentialDir: dir}, Box{}) {
		if s.Target == CredentialsTarget {
			if s.Source != dir || !s.ReadOnly {
				t.Errorf("spec = %+v, want read-only mount of %s", s, dir)
			}
			return
		}
	}
	t.Fatal("no /credentials spec")
}

func TestBuildMountSpecs_CredentialDirUnsetOrMissing_NoMount(t *testing.T) {
	for _, dir := range []string{"", filepath.Join(t.TempDir(), "missing")} {
		for _, s := range BuildMountSpecs(MountParams{CredentialDir: dir}, Box{}) {
			if s.Target == CredentialsTarget {
				t.Errorf("CredentialDir %q: unexpected spec %+v", dir, s)
			}
		}
	}
}

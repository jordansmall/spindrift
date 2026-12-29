package forgetest

import (
	"errors"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// HostMediationHarness lets RunHostMediationContract drive the four
// host-mediated write seams (bundle relay, draft-PR creation, host-posted
// comment, host-posted issue filing) against an adapter's own scripted or real
// backend, without knowing which adapter it is (ADR 0034).
type HostMediationHarness interface {
	BundleRelayHarness
	HostPostedCommentHarness

	// SeedDraftPRHead returns a head ref to call CreateDraftPR with: failing
	// selects a head the backend will refuse to open a draft PR for, !failing
	// an ordinary head ref.
	SeedDraftPRHead(failing bool) (head string)

	// SeedExistingOpenPR pre-seeds an open PR (draft or not) for a head ref, so
	// CreateDraftPR(head) hits the backend's already-exists/409 refusal and
	// must adopt the PR instead (issue #2407 slices 1-3). Returns that head and
	// the URL CreateDraftPR must return.
	SeedExistingOpenPR() (head, wantURL string)
}

// BundleRelayHarness is the bundle-only slice of HostMediationHarness, which
// RunBundleRelayContract runs standalone for an adapter (git) whose read-only
// CodeForge relays bundles but has no PR seam.
type BundleRelayHarness interface {
	// CodeForge returns the read-only CodeForge under test. It must implement
	// forge.BundleRelay (and, under RunHostMediationContract, also
	// forge.DraftPRCreator).
	CodeForge() forge.CodeForge

	// SeedBundle stages ref as a relayable code-out bundle and returns the
	// outbox directory RelayBundle should read it from. Each call stages a
	// fresh commit, so a second call for the same ref diverges from the first.
	SeedBundle(ref string) (outboxDir string)
	// BundleLanded reports whether ref's most recently staged content reached
	// the backing repo or store after a RelayBundle call.
	BundleLanded(ref string) bool
	// EmptyOutbox returns a fresh outbox directory with nothing staged, the
	// Box-never-wrote-a-bundle fault RelayBundle must reject with
	// forge.ErrBundleNotFound.
	EmptyOutbox() (outboxDir string)
}

// HostPostedCommentHarness is the tracker-only slice of HostMediationHarness,
// which RunHostPostedCommentContract runs standalone for an adapter (Jira)
// with no bundle relay or draft-PR seam.
type HostPostedCommentHarness interface {
	// Tracker returns the IssueTracker under test. It must implement
	// forge.HostPostedCommenter.
	Tracker() forge.IssueTracker
	// SeedCommentTarget returns an issue number to call Comment against:
	// failing selects a target the backend will refuse to post to, !failing an
	// ordinary seeded issue.
	SeedCommentTarget(failing bool) (num string)
	// PostedComments returns the bodies recorded against num, oldest first.
	PostedComments(num string) []string
}

// IssueFilerHarness is implemented by harnesses whose Tracker() also satisfies
// forge.HostPostedIssueFiler. RunHostMediationContract type-asserts for it and
// no-ops the issue-filing scenario when it is absent; RunIssueFilerContract
// runs it standalone.
type IssueFilerHarness interface {
	// IssueFilerTracker returns an IssueTracker that also implements
	// forge.HostPostedIssueFiler.
	IssueFilerTracker() forge.IssueTracker
	// SeedIssueFilerTarget returns a (title, body, labels) triple to call
	// PostIssue with: failing selects input the backend will refuse to file,
	// !failing ordinary input.
	SeedIssueFilerTarget(failing bool) (title, body string, labels []string)
	// IssuePosted reports whether a filed issue matching title/body/labels was
	// recorded after a successful PostIssue call.
	IssuePosted(title, body string, labels []string) bool
}

// MirrorSeedHarness is implemented by harnesses whose CodeForge() also
// satisfies forge.MirrorSeeder (github, forgejo, the Connector forge).
// RunHostMediationContract type-asserts for it and skips the mirror scenarios
// when it is absent.
type MirrorSeedHarness interface {
	// MirrorBase is the backing repo's default branch.
	MirrorBase() string
	// RefSHA returns the sha refs/heads/<ref> points at in the backing repo;
	// a missing branch fails the test (forgetest.RevParse is fatal).
	RefSHA(ref string) string
	// BackingRepo is the filesystem path of the backing repo, a bare repository.
	BackingRepo() string
	// SeedBranch creates branch in the backing repo, one commit ahead of the
	// base.
	SeedBranch(branch string)
	// UnseedableCodeForge returns a CodeForge over a target the backend
	// refuses or cannot reach, and the credential it authenticates with, which
	// SeedMirror's error must not leak.
	UnseedableCodeForge() (cf forge.CodeForge, secret string)
}

// RunHostMediationContract runs the shared host-mediation conformance suite
// against h. Every adapter capable of BOX_FORGE_AND_ISSUE_ACCESS=read-only
// calls it from its own test file. Each success scenario runs before its
// seam's fault case because scripted faults such as RelayBundleErr are sticky:
// once armed they fail every later call on that seam.
func RunHostMediationContract(t *testing.T, h HostMediationHarness) {
	t.Run("BundleRelayLandsRef", func(t *testing.T) { testBundleRelayLandsRef(t, h) })
	t.Run("BundleRelayThenDraftPRCreate", func(t *testing.T) { testBundleRelayThenDraftPRCreate(t, h) })
	t.Run("BundleRelayReRelayForceUpdates", func(t *testing.T) { testBundleReRelayForceUpdates(t, h) })
	t.Run("BundleRelayMissingBundleErrors", func(t *testing.T) { testBundleRelayMissingBundleErrors(t, h) })
	t.Run("DraftPRCreation", func(t *testing.T) { testDraftPRCreation(t, h) })
	t.Run("DraftPRCreationFails", func(t *testing.T) { testDraftPRCreationFails(t, h) })
	t.Run("DraftPRCreationAdoptsExisting", func(t *testing.T) { testDraftPRCreationAdoptsExisting(t, h) })
	RunHostPostedCommentContract(t, h)

	if mh, ok := h.(MirrorSeedHarness); ok {
		t.Run("MirrorSeedCloneRelayLands", func(t *testing.T) { testMirrorSeedCloneRelayLands(t, h, mh) })
		t.Run("MirrorSeedFailsWithoutLeakingCredential", func(t *testing.T) { testMirrorSeedFails(t, mh) })
	}

	if ih, ok := h.(IssueFilerHarness); ok {
		RunIssueFilerContract(t, ih)
	}
}

// RunBundleRelayContract runs only the bundle-relay scenarios, for an adapter
// (git) with no PR seam to drive RunHostMediationContract with.
func RunBundleRelayContract(t *testing.T, h BundleRelayHarness) {
	t.Run("BundleRelayLandsRef", func(t *testing.T) { testBundleRelayLandsRef(t, h) })
	t.Run("BundleRelayReRelayForceUpdates", func(t *testing.T) { testBundleReRelayForceUpdates(t, h) })
	t.Run("BundleRelayMissingBundleErrors", func(t *testing.T) { testBundleRelayMissingBundleErrors(t, h) })
}

// RunHostPostedCommentContract runs only the host-posted comment scenarios, for
// a tracker-only adapter (Jira) that has no bundle relay or draft-PR seam to
// drive RunHostMediationContract with.
func RunHostPostedCommentContract(t *testing.T, ch HostPostedCommentHarness) {
	t.Run("HostPostedComment", func(t *testing.T) { testHostPostedComment(t, ch) })
	t.Run("HostPostedCommentFails", func(t *testing.T) { testHostPostedCommentFails(t, ch) })
}

// RunIssueFilerContract runs only the host-posted issue-filing scenarios, for
// a tracker-only adapter (Jira) that has no bundle relay or draft-PR seam to
// drive RunHostMediationContract with. A hosted tracker must return the filed
// issue's https URL and the id it ends in (a number, or a key such as a Jira
// key); the local tracker its local:<slug> URL and no id.
func RunIssueFilerContract(t *testing.T, ih IssueFilerHarness) {
	t.Run("HostPostedIssueFiling", func(t *testing.T) { testHostPostedIssueFiling(t, ih) })
	t.Run("HostPostedIssueFilingFails", func(t *testing.T) { testHostPostedIssueFilingFails(t, ih) })
}

func mustBundleRelay(t *testing.T, h BundleRelayHarness) forge.BundleRelay {
	t.Helper()
	br, ok := forge.AsCodeForge[forge.BundleRelay](h.CodeForge())
	if !ok {
		t.Fatal("harness's CodeForge does not implement forge.BundleRelay")
	}
	return br
}

func mustDraftPRCreator(t *testing.T, h HostMediationHarness) forge.DraftPRCreator {
	t.Helper()
	dpc, ok := forge.AsCodeForge[forge.DraftPRCreator](h.CodeForge())
	if !ok {
		t.Fatal("harness's CodeForge does not implement forge.DraftPRCreator")
	}
	return dpc
}

func mustHostPostedCommenter(t *testing.T, h HostPostedCommentHarness) forge.HostPostedCommenter {
	t.Helper()
	hc, ok := forge.As[forge.HostPostedCommenter](h.Tracker())
	if !ok {
		t.Fatal("harness's Tracker does not implement forge.HostPostedCommenter")
	}
	return hc
}

func mustHostPostedIssueFiler(t *testing.T, ih IssueFilerHarness) forge.HostPostedIssueFiler {
	t.Helper()
	f, ok := forge.As[forge.HostPostedIssueFiler](ih.IssueFilerTracker())
	if !ok {
		t.Fatal("harness's IssueFilerTracker does not implement forge.HostPostedIssueFiler")
	}
	return f
}

// testBundleRelayLandsRef verifies the ref RelayBundle imports actually lands
// on the backing repo or store, the relay-before-land step settle depends on
// before it merges (ADR 0033, ADR 0034).
func testBundleRelayLandsRef(t *testing.T, h BundleRelayHarness) {
	br := mustBundleRelay(t, h)
	const ref = "agent/issue-hm101"
	outbox := h.SeedBundle(ref)

	if err := br.RelayBundle(outbox, ref); err != nil {
		t.Fatalf("RelayBundle(%q, %q): %v", outbox, ref, err)
	}
	if !h.BundleLanded(ref) {
		t.Fatalf("RelayBundle(%q, %q) reported success but %s never landed", outbox, ref, ref)
	}
}

// testBundleRelayThenDraftPRCreate chains RelayBundle and CreateDraftPR
// against the same just-relayed ref, the sequence settle.Mediation.Open
// drives (issue #2501). SeedDraftPRHead(false)'s head is discarded on purpose:
// it only arms the Fake's fresh-create response, which is otherwise an empty
// URL.
func testBundleRelayThenDraftPRCreate(t *testing.T, h HostMediationHarness) {
	br := mustBundleRelay(t, h)
	dpc := mustDraftPRCreator(t, h)
	h.SeedDraftPRHead(false)
	const ref = "agent/issue-hm103"
	outbox := h.SeedBundle(ref)

	if err := br.RelayBundle(outbox, ref); err != nil {
		t.Fatalf("RelayBundle(%q, %q): %v", outbox, ref, err)
	}
	if !h.BundleLanded(ref) {
		t.Fatalf("RelayBundle(%q, %q) reported success but %s never landed", outbox, ref, ref)
	}

	url, created, err := dpc.CreateDraftPR("feat: add widget", "Adds a widget.", "main", ref)
	if err != nil {
		t.Fatalf("CreateDraftPR against just-relayed ref %q: %v", ref, err)
	}
	if url == "" {
		t.Fatal("CreateDraftPR(...) returned an empty URL")
	}
	if !created {
		t.Error("CreateDraftPR(...) created = false, want true for a fresh create against a freshly-relayed ref")
	}
}

// testBundleRelayMissingBundleErrors verifies RelayBundle rejects an outbox
// with no staged bundle rather than silently no-oping (ADR 0033).
func testBundleRelayMissingBundleErrors(t *testing.T, h BundleRelayHarness) {
	br := mustBundleRelay(t, h)
	const ref = "agent/issue-hm102"
	outbox := h.EmptyOutbox()

	err := br.RelayBundle(outbox, ref)
	if !errors.Is(err, forge.ErrBundleNotFound) {
		t.Fatalf("RelayBundle with no bundle staged: err = %v, want errors.Is(err, forge.ErrBundleNotFound)", err)
	}
}

// testBundleReRelayForceUpdates verifies a second relay of the same ref with
// diverged history replaces the first (a fix pass re-handing off its branch)
// rather than being refused as a non-fast-forward.
func testBundleReRelayForceUpdates(t *testing.T, h BundleRelayHarness) {
	br := mustBundleRelay(t, h)
	const ref = "agent/issue-hm104"
	for i := range 2 {
		outbox := h.SeedBundle(ref)
		if err := br.RelayBundle(outbox, ref); err != nil {
			t.Fatalf("RelayBundle #%d(%q, %q): %v", i+1, outbox, ref, err)
		}
		if !h.BundleLanded(ref) {
			t.Fatalf("RelayBundle #%d(%q, %q) reported success but the staged content never landed", i+1, outbox, ref)
		}
	}
}

// testDraftPRCreation covers the host-side counterpart to a read-only Box's
// own in-box gh pr create (issue #1919). created=true separates this
// fresh-create success from the adoption path below (issue #2447).
func testDraftPRCreation(t *testing.T, h HostMediationHarness) {
	dpc := mustDraftPRCreator(t, h)
	head := h.SeedDraftPRHead(false)

	url, created, err := dpc.CreateDraftPR("feat: add widget", "Adds a widget.", "main", head)
	if err != nil {
		t.Fatalf("CreateDraftPR(...): %v", err)
	}
	if url == "" {
		t.Fatal("CreateDraftPR(...) returned an empty URL")
	}
	if !created {
		t.Error("CreateDraftPR(...) created = false, want true for a fresh create")
	}
}

func testDraftPRCreationFails(t *testing.T, h HostMediationHarness) {
	dpc := mustDraftPRCreator(t, h)
	head := h.SeedDraftPRHead(true)

	if _, _, err := dpc.CreateDraftPR("feat: add widget", "body", "main", head); err == nil {
		t.Fatal("CreateDraftPR with a failing backend: got nil error, want one")
	}
}

// testDraftPRCreationAdoptsExisting verifies a retried create for a branch
// that already has a PR settles idempotently rather than failing on the
// already-exists refusal (issue #2407 slices 1-3), with created=false (issue
// #2447).
func testDraftPRCreationAdoptsExisting(t *testing.T, h HostMediationHarness) {
	dpc := mustDraftPRCreator(t, h)
	head, wantURL := h.SeedExistingOpenPR()

	url, created, err := dpc.CreateDraftPR("feat: add widget", "body", "main", head)
	if err != nil {
		t.Fatalf("CreateDraftPR(...): %v", err)
	}
	if url != wantURL {
		t.Errorf("CreateDraftPR(...) url = %q, want %q", url, wantURL)
	}
	if created {
		t.Error("CreateDraftPR(...) created = true, want false for an adopted pre-existing PR")
	}
}

// testHostPostedComment covers the channel a read-only Box's blocked or
// verdict comment travels: a SPINDRIFT_COMMENT line the Launcher posts
// host-side through this call (issue #1914).
func testHostPostedComment(t *testing.T, h HostPostedCommentHarness) {
	hc := mustHostPostedCommenter(t, h)
	num := h.SeedCommentTarget(false)
	// A second comment must land alongside the first, not replace it, and each
	// body must be recorded once, in post order.
	before := h.PostedComments(num)
	bodies := []string{"host-mediation contract comment", "host-mediation contract second comment"}

	for _, body := range bodies {
		if err := hc.Comment(num, body); err != nil {
			t.Fatalf("Comment(%q, %q): %v", num, body, err)
		}
	}
	want := append(slices.Clone(before), bodies...)
	if got := h.PostedComments(num); !slices.Equal(got, want) {
		t.Fatalf("thread of %q = %q after Comment reported success, want %q", num, got, want)
	}
}

func testHostPostedCommentFails(t *testing.T, h HostPostedCommentHarness) {
	hc := mustHostPostedCommenter(t, h)
	num := h.SeedCommentTarget(true)

	if err := hc.Comment(num, "should not land"); err == nil {
		t.Fatal("Comment with a failing backend: got nil error, want one")
	}
}

// testHostPostedIssueFiling covers the fourth host-mediated write channel
// (issue #2018, ADR 0034). The returned reference must name the filed issue: a
// hosted tracker returns an https URL and the id that URL ends in, the local
// tracker a host-less "local:<slug>" URL and no id.
func testHostPostedIssueFiling(t *testing.T, ih IssueFilerHarness) {
	f := mustHostPostedIssueFiler(t, ih)
	title, body, labels := ih.SeedIssueFilerTarget(false)

	ref, err := f.PostIssue(title, body, labels)
	if err != nil {
		t.Fatalf("PostIssue(%q, %q, %v): %v", title, body, labels, err)
	}
	assertIssueRef(t, ref)
	if !ih.IssuePosted(title, body, labels) {
		t.Fatalf("PostIssue(%q, %q, %v) reported success but was not recorded", title, body, labels)
	}
}

// assertIssueRef checks the reference by the URL's own form, never the
// backend's name: the local tracker's "local:<slug>" URL carries no id, any
// other URL must be https and end in the id.
func assertIssueRef(t testing.TB, ref forge.IssueRef) {
	t.Helper()
	if ref.URL == "" {
		t.Fatal("PostIssue(...) returned an empty URL")
	}
	u, err := url.Parse(ref.URL)
	if err != nil {
		t.Fatalf("PostIssue(...) URL %q does not parse: %v", ref.URL, err)
	}
	if u.Scheme == forge.LocalIssueURLScheme {
		if ref.ID != "" {
			t.Errorf("PostIssue(...) ID = %q for local URL %q, want empty", ref.ID, ref.URL)
		}
		if u.Opaque == "" {
			t.Errorf("PostIssue(...) local URL %q names no slug", ref.URL)
		}
		return
	}
	if u.Scheme != "https" || u.Host == "" {
		t.Fatalf("PostIssue(...) URL %q is neither local nor an https URL with a host", ref.URL)
	}
	if ref.ID == "" || ref.ID == "." || ref.ID == ".." || strings.Contains(ref.ID, "/") {
		t.Fatalf("PostIssue(...) ID = %q for URL %q, want a usable id", ref.ID, ref.URL)
	}
	if !strings.HasSuffix(u.Path, "/"+ref.ID) {
		t.Errorf("PostIssue(...) ID = %q is not the last path segment of %q", ref.ID, ref.URL)
	}
}

func testHostPostedIssueFilingFails(t *testing.T, ih IssueFilerHarness) {
	f := mustHostPostedIssueFiler(t, ih)
	title, body, labels := ih.SeedIssueFilerTarget(true)

	if _, err := f.PostIssue(title, body, labels); err == nil {
		t.Fatal("PostIssue with a failing backend: got nil error, want one")
	}
}

// testMirrorSeedCloneRelayLands is the read-only code-in/code-out round trip
// with the Box given no forge credential: the host seeds a bare mirror, the
// Box clones it credential-free and commits on a new branch, and the bundle
// it writes lands through the host's relay.
func testMirrorSeedCloneRelayLands(t *testing.T, h HostMediationHarness, mh MirrorSeedHarness) {
	ms, ok := forge.AsCodeForge[forge.MirrorSeeder](h.CodeForge())
	if !ok {
		t.Fatal("harness's CodeForge does not implement forge.MirrorSeeder")
	}
	br := mustBundleRelay(t, h)
	base := mh.MirrorBase()
	const ref = "agent/issue-hm104"

	// The remote's own HEAD names a non-base branch, as a default branch that
	// is not the base would: a bare clone would inherit it.
	const other = "agent/issue-hm104-other"
	mh.SeedBranch(other)
	backing := mh.BackingRepo()
	gitOut := func(dir string, args ...string) string {
		t.Helper()
		out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).Output()
		if err != nil {
			t.Fatalf("git -C %s %v: %v", dir, args, err)
		}
		return strings.TrimSpace(string(out))
	}
	was := gitOut(backing, "symbolic-ref", "HEAD")
	gitOut(backing, "symbolic-ref", "HEAD", "refs/heads/"+other)
	t.Cleanup(func() { gitOut(backing, "symbolic-ref", "HEAD", was) })
	heads := strings.Fields(gitOut(backing, "for-each-ref", "--format=%(refname:short)", "refs/heads"))

	mirror := filepath.Join(t.TempDir(), "mirror")
	if err := ms.SeedMirror(mirror); err != nil {
		t.Fatalf("SeedMirror(%q): %v", mirror, err)
	}
	if got, want := gitOut(mirror, "symbolic-ref", "HEAD"), "refs/heads/"+base; got != want {
		t.Errorf("mirror HEAD = %s, want %s", got, want)
	}
	for _, head := range heads {
		if got, want := RevParse(t, mirror, "refs/heads/"+head), mh.RefSHA(head); got != want {
			t.Errorf("mirror %s = %s, want %s", head, got, want)
		}
	}

	work := filepath.Join(t.TempDir(), "work")
	boxGit := func(dir string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = credentialFreeEnv()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("credential-free git %v: %v: %s", args, err, out)
		}
	}
	boxGit("", "clone", mirror, work)
	if got, want := RevParse(t, work, "origin/"+base), mh.RefSHA(base); got != want {
		t.Fatalf("clone of the mirror sees origin/%s = %s, want %s", base, got, want)
	}

	outbox := t.TempDir()
	want := SeedRelayBundleFrom(t, work, base, outbox, ref)
	if err := br.RelayBundle(outbox, ref); err != nil {
		t.Fatalf("RelayBundle(%q, %q): %v", outbox, ref, err)
	}
	if got := mh.RefSHA(ref); got != want {
		t.Fatalf("RelayBundle reported success but %s = %q, want %s", ref, got, want)
	}
}

// testMirrorSeedFails verifies SeedMirror against a target the backend refuses
// returns an error that does not carry the host's credential.
func testMirrorSeedFails(t *testing.T, mh MirrorSeedHarness) {
	cf, secret := mh.UnseedableCodeForge()
	ms, ok := forge.AsCodeForge[forge.MirrorSeeder](cf)
	if !ok {
		t.Fatal("harness's UnseedableCodeForge does not implement forge.MirrorSeeder")
	}
	err := ms.SeedMirror(filepath.Join(t.TempDir(), "mirror"))
	if err == nil {
		t.Fatal("SeedMirror against an unseedable target returned nil, want an error")
	}
	if secret != "" && strings.Contains(err.Error(), secret) {
		t.Errorf("SeedMirror error leaks the credential: %v", err)
	}
}

// credentialFreeEnv is the environment of a Box given no forge credential: no
// token variables and no ambient git config (credential helpers, insteadOf).
func credentialFreeEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		name, _, _ := strings.Cut(kv, "=")
		switch name {
		case "GH_TOKEN", "GITHUB_TOKEN", "FORGEJO_TOKEN", "GITEA_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0")
}

package connectorforgetest

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/forge/forgetest"
)

// HostMediationHarness implements forgetest.HostMediationHarness over a
// Connector PR forge composed for a read-only Box, so core relays the Box's
// bundle in its own git. The tracker half is a forge.Fake: it is not under test.
type HostMediationHarness struct {
	*base
	fake *forge.Fake

	mu         sync.Mutex
	relayedSHA map[string]string
	prSeq      int
}

// NewHostMediation loads the full-capability fixture PR Connector and composes
// it.
func NewHostMediation(t *testing.T, opts ...Option) *HostMediationHarness {
	t.Helper()
	return NewHostMediationVariant(t, PRWasm, opts...)
}

// NewHostMediationVariant is NewHostMediation over the named fixture wasm file.
func NewHostMediationVariant(t *testing.T, wasm string, opts ...Option) *HostMediationHarness {
	t.Helper()
	b := newBase(t, inProcess, fixtureConnector(t, wasm, prMethods), opts...)
	return &HostMediationHarness{base: b, fake: forge.NewFake(), relayedSHA: map[string]string{}, prSeq: 100}
}

func (h *HostMediationHarness) CodeForge() forge.CodeForge { return h.base.cf }

func (h *HostMediationHarness) SeedBundle(ref string) string {
	outbox := h.t.TempDir()
	sha := forgetest.SeedRelayBundle(h.t, h.Repo.Bare, "main", outbox, ref)
	h.mu.Lock()
	h.relayedSHA[ref] = sha
	h.mu.Unlock()
	return outbox
}

func (h *HostMediationHarness) BundleLanded(ref string) bool {
	h.mu.Lock()
	want, ok := h.relayedSHA[ref]
	h.mu.Unlock()
	return ok && forgetest.RevParse(h.t, h.Repo.Bare, "refs/heads/"+ref) == want
}

func (h *HostMediationHarness) EmptyOutbox() string { return h.t.TempDir() }

func (h *HostMediationHarness) SeedDraftPRHead(failing bool) string {
	if failing {
		const head = "agent/issue-hmfail"
		h.Backend.RefuseHead(head)
		return head
	}
	return "agent/issue-hmpr1"
}

func (h *HostMediationHarness) SeedExistingOpenPR() (head, wantURL string) {
	h.mu.Lock()
	h.prSeq++
	n := h.prSeq
	h.mu.Unlock()
	head = "agent/issue-2407-adopt"
	h.Backend.AddPR(n, head, "main", true)
	return head, h.Backend.PRURL(n)
}

func (h *HostMediationHarness) Tracker() forge.IssueTracker { return h.fake.AsIssueFiler() }

func (h *HostMediationHarness) SeedCommentTarget(failing bool) string {
	if failing {
		h.fake.CommentErr = errSimulatedComment
		return "901"
	}
	h.fake.CommentErr = nil
	return "902"
}

func (h *HostMediationHarness) PostedComments(num string) []string {
	return h.fake.CommentBodies(num)
}

var errSimulatedComment = errors.New("simulated comment failure")

var _ forgetest.MirrorSeedHarness = (*HostMediationHarness)(nil)

func (h *HostMediationHarness) MirrorBase() string { return "main" }

func (h *HostMediationHarness) BackingRepo() string { return h.Repo.Bare }

func (h *HostMediationHarness) SeedBranch(branch string) { h.Repo.SeedBranch(branch, "mirror") }

func (h *HostMediationHarness) RefSHA(ref string) string {
	return forgetest.RevParse(h.t, h.Repo.Bare, "refs/heads/"+ref)
}

// UnseedableCodeForge's web base names a closed server outside the insteadOf
// rewrite to the local repository, so the clone fails.
func (h *HostMediationHarness) UnseedableCodeForge() (forge.CodeForge, string) {
	h.t.Helper()
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	srv.Close()
	g := h.git()
	g.WebBase = srv.URL
	cf, _, err := connectorforge.Compose(h.Conn, h.target, g)
	if err != nil {
		h.t.Fatal(err)
	}
	return cf, h.Credential.Password
}

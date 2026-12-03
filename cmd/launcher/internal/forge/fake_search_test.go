package forge

import (
	"testing"

	"spindrift.dev/launcher/internal/backend"
)

func TestResolveCapabilities_ResolvesIssueSearcher(t *testing.T) {
	f := NewFake()
	if c := ResolveCapabilities(f, f, backend.Descriptor{}, backend.Descriptor{}); c.IssueSearcher == nil {
		t.Error("IssueSearcher = nil, want resolved from the tracker")
	}
}

package forgetest

import (
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// BranchHarness lets RunBranchContract drive the branch capabilities of any
// forge. Every forge answers BranchExists; DeleteBranch needs a
// forge.BranchDeleter layer, which a harness without one marks with
// NoBranchDeleter.
type BranchHarness interface {
	// BranchForge returns the forge under test, backed by a reachable remote.
	BranchForge() forge.CodeForge
	// SeedLandable creates a real branch for issue num and returns its name.
	SeedLandable(num string) string
}

// NoBranchDeleter marks a harness whose forge has no forge.BranchDeleter
// layer by design, so the delete cases skip it; a harness and forge that
// disagree fail them.
type NoBranchDeleter interface{ LacksBranchDeleter() }

// DeleteMissingBranchCase names the KnownFailure case for a forge whose
// DeleteBranch of a missing branch succeeds.
const DeleteMissingBranchCase = "DeleteMissingBranch"

// branchDeleter resolves f's forge.BranchDeleter layer, skipping the case when
// h is a NoBranchDeleter and failing it when h and f disagree.
func branchDeleter(t *testing.T, h BranchHarness, f forge.CodeForge) forge.BranchDeleter {
	t.Helper()
	d, ok := forge.AsCodeForge[forge.BranchDeleter](f)
	_, lacks := h.(NoBranchDeleter)
	if lacks && !ok {
		t.Skipf("%T has no forge.BranchDeleter layer", f)
	}
	if lacks == ok {
		t.Fatalf("%T is a BranchDeleter = %v but harness is a NoBranchDeleter = %v; the two must agree", f, ok, lacks)
	}
	return d
}

// RunBranchContract checks BranchExists and DeleteBranch against a real
// branch: the seeded one exists, a missing one does not, and a deleted one is
// gone. forge.BranchDeleter's "a missing branch is an error, not a no-op"
// makes deleting a missing branch fail (its own DeleteMissingBranchCase
// subtest), and DeleteBranch refuses the base branch, a flag-shaped name and
// an empty name.
func RunBranchContract(t *testing.T, h BranchHarness) {
	t.Run("BranchExists", func(t *testing.T) {
		f, branch := h.BranchForge(), h.SeedLandable("7")
		if ok, err := f.BranchExists(branch); err != nil || !ok {
			t.Fatalf("BranchExists(%q) = (%v, %v), want (true, nil)", branch, ok, err)
		}
		if ok, err := f.BranchExists(branch + "-missing"); err != nil || ok {
			t.Fatalf("BranchExists(missing) = (%v, %v), want (false, nil)", ok, err)
		}
	})
	t.Run("DeleteBranch", func(t *testing.T) {
		f, branch := h.BranchForge(), h.SeedLandable("8")
		d := branchDeleter(t, h, f)
		if err := d.DeleteBranch(branch, "main"); err != nil {
			t.Fatalf("DeleteBranch(%q): %v", branch, err)
		}
		if ok, err := f.BranchExists(branch); err != nil || ok {
			t.Fatalf("BranchExists after delete = (%v, %v), want (false, nil)", ok, err)
		}
	})
	t.Run(DeleteMissingBranchCase, func(t *testing.T) {
		branch := h.SeedLandable("9")
		d := branchDeleter(t, h, h.BranchForge())
		if err := d.DeleteBranch(branch, "main"); err != nil {
			t.Fatalf("DeleteBranch(%q): %v", branch, err)
		}
		if checkKnownFailure(t, h, DeleteMissingBranchCase, d.DeleteBranch(branch, "main") != nil) {
			t.Fatalf("DeleteBranch(%q) of a missing branch succeeded, want an error", branch)
		}
	})
	t.Run("DeleteBranchRefusesInvalid", func(t *testing.T) {
		d := branchDeleter(t, h, h.BranchForge())
		for _, c := range [][2]string{{"main", "main"}, {"-x", "main"}, {"", "main"}} {
			if err := d.DeleteBranch(c[0], c[1]); err == nil {
				t.Errorf("DeleteBranch(%q, %q) = nil, want a validation refusal", c[0], c[1])
			}
		}
	})
}

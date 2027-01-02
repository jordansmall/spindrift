package registryprobe

import "testing"

// TestReservedExitCodes_DistinctAndUnclaimed pins that neither code is one an
// old driver-exec can exit with (0, 1, 2) or docker/podman reserve
// (125/126/127).
func TestReservedExitCodes_DistinctAndUnclaimed(t *testing.T) {
	if ExitCapable == ExitIncapable {
		t.Fatalf("ExitCapable and ExitIncapable must differ, both = %d", ExitCapable)
	}
	for _, unclaimable := range []int{0, 1, 2, 125, 126, 127} {
		if ExitCapable == unclaimable {
			t.Errorf("ExitCapable = %d, collides with reserved/producible code %d", ExitCapable, unclaimable)
		}
		if ExitIncapable == unclaimable {
			t.Errorf("ExitIncapable = %d, collides with reserved/producible code %d", ExitIncapable, unclaimable)
		}
	}
}

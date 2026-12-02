package dispatchkind

import "testing"

func TestDefaultIsWork(t *testing.T) {
	if Default != Work {
		t.Errorf("Default = %q, want work: lib/dispatch-kinds/work.nix is the one row with default = true", Default.Name)
	}
}

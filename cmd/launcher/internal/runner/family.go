package runner

import (
	"fmt"
	"strings"
)

// ValidValues are the operator-facing runtime values, the same list
// lib/flakeModule.nix's `runtime` option enum uses, in lib/runners row order;
// the quickstart wizard prompts in this order.
var ValidValues = func() []string {
	var vs []string
	for _, f := range Families {
		vs = append(vs, f.Runtimes...)
	}
	return vs
}()

// DescriptorFor returns the family row for kind, resolving an empty kind to
// the default family the way Lookup does.
func DescriptorFor(kind string) (Descriptor, error) {
	kind = orDefault(kind)
	for _, f := range Families {
		if f.Name == kind {
			return f, nil
		}
	}
	return Descriptor{}, fmt.Errorf("unknown RUNNER_KIND %q; registered runner families: %v", kind, Names())
}

// CheckNetworkMode returns nil when mode is empty or listed in d.NetworkModes.
// lib/runners/index.nix's unsupportedNetworkModeMessage builds the same text
// for mkHarness's assert, and both are pinned to one literal (see
// nix/checks/network-mode.nix), so change them together.
func (d Descriptor) CheckNetworkMode(mode NetworkMode) error {
	if mode == "" {
		return nil
	}
	for _, m := range d.NetworkModes {
		if m == string(mode) {
			return nil
		}
	}
	return fmt.Errorf("NETWORK_MODE=%s is unsupported on runner family %s, which supports: %s", mode, d.Name, strings.Join(d.NetworkModes, ", "))
}

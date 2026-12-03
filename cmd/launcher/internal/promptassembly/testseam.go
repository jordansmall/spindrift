package promptassembly

import "testing"

// RemovedVarForTest adds a fixture "removed" row to the removed-variable table
// for another package's test, so its test drives the real CheckRemovedVars
// without naming a generated row, and returns the restore. It panics outside a
// test binary.
func RemovedVarForTest(name string, issue int) (restore func()) {
	if !testing.Testing() {
		panic("promptassembly: RemovedVarForTest called outside a test binary")
	}
	old := removedFragmentVars
	removedFragmentVars = append(old[:len(old):len(old)], removedFragmentVar{name, issue, severityRemoved, ""})
	return func() { removedFragmentVars = old }
}

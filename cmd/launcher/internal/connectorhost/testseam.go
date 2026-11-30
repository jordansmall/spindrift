package connectorhost

import (
	"errors"
	"net/netip"
	"testing"
	"time"
)

// LoopbackForTest is the narrowest PublicForTest: it admits loopback, where a
// test backend listens, and nothing else. A resolver may answer 127.0.0.1 in
// its IPv4-mapped form.
func LoopbackForTest(a netip.Addr) bool { return a.Unmap().IsLoopback() }

// CallBudgetForTest sets the base call budget for another package's test
// binary, where the production budget only guards a fixture Connector against
// a hang, and returns the restore. Call it from TestMain before any Connector
// loads: limitsFor reads the base unsynchronised. It panics outside a test
// binary. A process engine's child keeps its own budget.
func CallBudgetForTest(d time.Duration) (restore func()) {
	restore, err := setCallBudget(d, testing.Testing())
	if err != nil {
		panic(err)
	}
	return restore
}

func setCallBudget(d time.Duration, testBinary bool) (restore func(), err error) {
	if !testBinary {
		return nil, errors.New("connector call budget set outside a test binary")
	}
	old := callBudgetBase
	callBudgetBase = d
	return func() { callBudgetBase = old }, nil
}

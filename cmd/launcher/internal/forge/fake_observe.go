package forge

import (
	"sync"

	"spindrift.dev/launcher/internal/connectorhost"
)

// ObserveCrossings records the host's audit entry for every call f sends
// through the Connector, reads and writes alike, for the rest of the test. A
// route shared by several reads (PathChecks serves CheckState and
// FailureDetail) records each request alike.
func ObserveCrossings(t interface{ Cleanup(func()) }, f *Fake) func() []connectorhost.AuditEntry {
	var mu sync.Mutex
	var got []connectorhost.AuditEntry
	observers.Store(f.core, func(e connectorhost.AuditEntry) {
		mu.Lock()
		defer mu.Unlock()
		got = append(got, e)
	})
	t.Cleanup(func() { observers.Delete(f.core) })
	return func() []connectorhost.AuditEntry {
		mu.Lock()
		defer mu.Unlock()
		return append([]connectorhost.AuditEntry(nil), got...)
	}
}

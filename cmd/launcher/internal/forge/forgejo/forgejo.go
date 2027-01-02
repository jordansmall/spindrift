// Package forgejo is the Forgejo adapter. The IssueTracker, CodeForge and
// PRForge seams are all served by the Connector (connector_tracker.go,
// connector_forge.go); this file holds the env helpers around it.
package forgejo

import (
	"fmt"
)

// ValidateForgejoEnv checks the FORGEJO_* knobs required when <knob>=forgejo
// and returns an error for the first unmet requirement. knob names the
// selecting env var and is quoted in the error.
func ValidateForgejoEnv(knob, baseURL string) error {
	if baseURL == "" {
		return errBaseURLRequired(knob)
	}
	return nil
}

// errBaseURLRequired is the missing-FORGEJO_BASE_URL error for the axis knob.
func errBaseURLRequired(knob string) error {
	return fmt.Errorf("pass --forgejo-base-url (Forgejo instance base URL) or set issues.forgejo.baseURL when %s=forgejo", knob)
}

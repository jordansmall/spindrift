package main

import "spindrift.dev/sdk/driver"

// SessionFlags answers the claude CLI's session flag. The session id is
// derived from repoSlug and issue alone, so no state is stored between runs.
// "resume" always renders nothing here: it needs a check for the
// session transcript under home, but a Connector cannot see home, so the caller
// falls back to the cold-context flow until the host supplies that fact.
func SessionFlags(mode, repoSlug, issue, _ string) driver.SessionFlag {
	if mode == "initial" {
		return driver.SessionFlag{Flag: "--session-id", Value: driver.SessionUUID(repoSlug, issue)}
	}
	return driver.SessionFlag{}
}

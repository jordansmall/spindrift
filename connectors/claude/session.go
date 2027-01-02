package main

import "spindrift.dev/sdk/driver"

// SessionFlags answers the claude CLI's session flag. "resume" renders
// nothing: it needs the session transcript under home, which a Connector
// cannot see, so the caller falls back to the cold-context flow.
func SessionFlags(mode, repoSlug, issue, _ string) driver.SessionFlag {
	if mode == "initial" {
		return driver.SessionFlag{Flag: "--session-id", Value: driver.SessionUUID(repoSlug, issue)}
	}
	return driver.SessionFlag{}
}

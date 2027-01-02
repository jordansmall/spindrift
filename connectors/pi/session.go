package main

import "spindrift.dev/sdk/driver"

// SessionFlags answers pi's session pin. "resume" needs no store lookup: pi's
// --session-id opens the session if it exists and creates it if not.
func SessionFlags(mode, repoSlug, issue, _ string) driver.SessionFlag {
	switch mode {
	case "initial", "resume":
		return driver.SessionFlag{Flag: "--session-id", Value: driver.SessionUUID(repoSlug, issue)}
	}
	return driver.SessionFlag{}
}

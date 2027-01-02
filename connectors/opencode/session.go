package main

import "spindrift.dev/sdk/driver"

// SessionFlags answers the opencode CLI's session flag. opencode generates its
// own session ids, so "initial" pins a title instead. "resume" renders nothing:
// a Connector cannot see the session store. Never --continue: it is global.
func SessionFlags(mode, repoSlug, issue, _ string) driver.SessionFlag {
	if mode == "initial" {
		return driver.SessionFlag{Flag: "--title", Value: "spindrift-" + driver.SessionKey(repoSlug, issue)}
	}
	return driver.SessionFlag{}
}

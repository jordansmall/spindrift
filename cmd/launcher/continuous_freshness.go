package main

import (
	"errors"
)

// errImageHostTainted marks a stale image divergence that persisted after a
// rebuild to the current base tip: a host-system derivation reached the image
// graph. runExitCode maps it to a halt (exit 5), since the rebuild-and-retry
// exit 4 would loop forever.
var errImageHostTainted = errors.New("image host-tainted; rebuild cannot converge")

package main

import (
	"errors"
)

// errImageHostTainted marks a stale image that persisted after a rebuild to the
// current base tip. It halts (exit 5), since the rebuild-and-retry exit 4 would
// loop forever.
var errImageHostTainted = errors.New("image host-tainted; rebuild cannot converge")

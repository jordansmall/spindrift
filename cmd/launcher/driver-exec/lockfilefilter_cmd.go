package main

import (
	"fmt"
	"io"

	"spindrift.dev/launcher/internal/bindregistry"
)

// runLockfileFilter runs the lockfile-filter subcommand (issue #7965): git's
// clean or smudge filter over a lockfile, invoked as
// `lockfile-filter clean|smudge <map-file>` with content on stdin. Failures
// go to stderr, never stdout: git marks the filter required, so a nonzero
// exit fails the git command rather than staging or checking out a lockfile
// carrying the wrong URLs.
func runLockfileFilter(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) != 2 {
		fmt.Fprintln(stderr, "driver-exec lockfile-filter: usage: lockfile-filter clean|smudge <map-file>")
		return 1
	}
	direction, err := bindregistry.ParseLockfileFilterDirection(args[0])
	if err != nil {
		fmt.Fprintln(stderr, "driver-exec lockfile-filter:", err)
		return 1
	}
	if err := bindregistry.RunLockfileFilter(direction, args[1], stdin, stdout); err != nil {
		fmt.Fprintln(stderr, "driver-exec lockfile-filter:", err)
		return 1
	}
	return 0
}

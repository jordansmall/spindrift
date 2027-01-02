package main

import (
	"bytes"
	"time"

	"spindrift.dev/sdk/event"
)

// maxLine is the host's scan buffer size: a log line of maxLine bytes or more
// is skipped whole, as the host's own log scan skips it.
const maxLine = 4 * 1024 * 1024

// ResolveExit turns exit 0 into 1 when log holds an unrecovered error: pi
// exits 0 after a failed turn and reports it only as a stopReason "error"
// message. An error followed by agent progress was recovered from.
func ResolveExit(log []byte, exitCode int) (int, error) {
	if exitCode != 0 {
		return exitCode, nil
	}
	sawError := false
	decode := NewDecoder(time.Time{})
	for line := range bytes.SplitSeq(log, []byte("\n")) {
		if len(line) >= maxLine {
			continue
		}
		for _, e := range decode(string(line)) {
			switch {
			case e.Kind == event.KindError:
				sawError = true
			case event.IsProgress(e.Kind):
				sawError = false
			}
		}
	}
	if sawError {
		return 1, nil
	}
	return 0, nil
}

// Command connector-host runs a run's Connectors out of process in one sandbox,
// answering the session chunks on stdin until it closes. It is a separate
// cgo-off binary so a sandbox can bind its single static file. stdout carries
// chunks and nothing else; diagnostics go to stderr.
package main

import (
	"context"
	"fmt"
	"os"

	"spindrift.dev/launcher/internal/connectorhost"
)

func main() {
	if err := connectorhost.ServeSessions(context.Background(), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "connector-host:", err)
		os.Exit(1)
	}
}

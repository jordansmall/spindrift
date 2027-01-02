// Package stopsignal is the Stop/Abort latch's signal source, shared by the
// launcher and daemon binaries so both relay SIGTERM/SIGINT onto the same
// two-stage stop-then-abort channels.
package stopsignal

import (
	"os"
	"os/signal"
	"syscall"

	"spindrift.dev/launcher/internal/panicguard"
)

// Notify installs a SIGTERM and SIGINT handler: the first signal closes stop
// (drain), the second closes abort (escalate). cleanup never calls
// signal.Stop, which would let a third signal kill the process mid-teardown.
func Notify() (stop, abort <-chan struct{}, cleanup func()) {
	sig := make(chan os.Signal, 2)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT)
	return Relay(sig)
}

// Relay is Notify over a caller-supplied signal channel, so a test can drive
// it. It closes the channels rather than sending, since a close is the only
// send every reader observes.
func Relay(sig <-chan os.Signal) (stop, abort <-chan struct{}, cleanup func()) {
	stopCh := make(chan struct{})
	abortCh := make(chan struct{})
	quit := make(chan struct{})
	panicguard.Go(func() {
		for n := 0; ; {
			select {
			case <-sig:
				n++
				switch n {
				case 1:
					close(stopCh)
				case 2:
					close(abortCh)
					return
				}
			case <-quit:
				return
			}
		}
	})
	return stopCh, abortCh, func() { close(quit) }
}

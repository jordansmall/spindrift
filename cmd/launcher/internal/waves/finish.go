package waves

import (
	"fmt"

	"spindrift.dev/launcher/internal/dispatch"
	"spindrift.dev/launcher/internal/settle"
	"spindrift.dev/launcher/internal/terminate"
)

// routeFinished takes a finished Pass down its reclaimed, skipped, failed or
// done arm; the wave and continuous engines both route through it.
// countBoxFailure is true only for the continuous engine, the one that runs a
// breaker over Box failures via Session.BoxFailed (#705).
func routeFinished(d *dispatch.Dispatch, disp dispatch.Disposition, iss Issue, s settle.Settler, session *Session, terminated *terminate.Registry, countBoxFailure bool) {
	if terminated.Marked(iss.Number, iss.Generation) {
		// terminate.Reclaim (ADR 0024) already reaped the Box, moved the
		// issue to Dispatchable, and logged, so neither a Failed transition
		// nor a Settle belongs here.
		fmt.Printf("    ~~ #%s reclaimed; abandoning\n", iss.Number)
		return
	}
	dispatch.Route(disp,
		func() struct{} {
			// A live run, possibly orphaned by a killed launcher, owns the
			// container: leave its claim untouched (#562, #3633).
			fmt.Printf("    ~~ #%s already in flight; skipping (live run continues)\n", iss.Number)
			return struct{}{}
		},
		func(result dispatch.Result) struct{} {
			fmt.Printf("    !! #%s FAILED (.spindrift/logs/issue-%s.log)\n", iss.Number, iss.Number)
			result.ReportFailureReason(iss.Number)
			session.record(iss.Number, s.SettleBoxFailed(d, iss.Number, result.FailureNote()))
			if countBoxFailure {
				session.boxFailed(iss.Number, iss.Generation)
			}
			return struct{}{}
		},
		func(result dispatch.Result) struct{} {
			fmt.Printf("    <- #%s done  (.spindrift/logs/issue-%s.log)\n", iss.Number, iss.Number)
			session.record(iss.Number, s.Settle(d, iss.Number, iss.Generation, result))
			return struct{}{}
		})
}

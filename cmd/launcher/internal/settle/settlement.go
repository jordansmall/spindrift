package settle

import (
	"spindrift.dev/launcher/internal/dispatchrecord"
	"spindrift.dev/launcher/internal/forge"
)

// Settlement is what one Settle yields (CONTEXT.md): the embedded Verdict, the
// PR it worked if any, and a note. The zero Settlement means the settle
// reached no decision, and callers fold nothing for it.
type Settlement struct {
	Verdict
	PRURL, Note string
}

// Delivered reports whether s earns the all-delivered banner line. Only a
// Complete counts, and a merge-blocked one only if its PR opened. An
// already-resolved Complete opened nothing, so it does not count.
func (s Settlement) Delivered() bool {
	if s.State() != forge.Complete {
		return false
	}
	switch dispatchrecord.ReasonDelivery(s.Reason()) {
	case dispatchrecord.DeliversNothing:
		return false
	case dispatchrecord.DeliversWithPR:
		return s.PRURL != ""
	default:
		return true
	}
}

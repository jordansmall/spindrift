package outcome_test

import (
	"encoding/base64"
	"encoding/json"
	"reflect"
	"strconv"
	"testing"

	"spindrift.dev/launcher/internal/outcome"
	"spindrift.dev/launcher/internal/signalwire"
)

func threadReplyLine(t *testing.T, nonce string, r signalwire.ThreadReply) string {
	t.Helper()
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return outcome.ThreadReplyToken + " " + nonce + " " + base64.StdEncoding.EncodeToString(raw)
}

func TestThreadRepliesInLog_LatestPerTargetWinsInFirstArrivalOrder(t *testing.T) {
	a1 := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "fixed"}
	b := signalwire.ThreadReply{TargetID: "B", TargetKind: signalwire.TargetSummary, Disposition: signalwire.DispositionNoResponseNeeded}
	a2 := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined, Body: "out of scope"}
	// a1 again after a2: a byte-identical repeat must not hide that it is the latest.
	path := writeLog(t,
		threadReplyLine(t, "n", a1), threadReplyLine(t, "n", b),
		threadReplyLine(t, "n", a2), threadReplyLine(t, "n", a1),
	)
	got, rej, err := outcome.ThreadRepliesInLog(path, "n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rej.Total() != 0 {
		t.Errorf("rejections = %+v, want none", rej)
	}
	want := []signalwire.ThreadReply{a1, b}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
}

func TestThreadRepliesInLog_DropsAndCountsUnverifiedLines(t *testing.T) {
	good := signalwire.ThreadReply{TargetID: "A", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	badDisposition := signalwire.ThreadReply{TargetID: "B", TargetKind: signalwire.TargetThread, Disposition: "ignored"}
	declinedNoReason := signalwire.ThreadReply{TargetID: "C", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionDeclined}
	notJSON := base64.StdEncoding.EncodeToString([]byte("not json"))
	path := writeLog(t,
		threadReplyLine(t, "n", good),
		threadReplyLine(t, "wrong", signalwire.ThreadReply{TargetID: "D", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}),
		outcome.ThreadReplyToken+" n not-valid-base64!!!",
		outcome.ThreadReplyToken+" n "+notJSON,
		threadReplyLine(t, "n", badDisposition),
		threadReplyLine(t, "n", declinedNoReason),
	)
	got, rej, err := outcome.ThreadRepliesInLog(path, "n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []signalwire.ThreadReply{good}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if rej.NonceMismatch != 1 {
		t.Errorf("NonceMismatch = %d, want 1", rej.NonceMismatch)
	}
	if rej.Malformed != 4 {
		t.Errorf("Malformed = %d, want 4 (bad base64, non-JSON, invalid disposition, declined without reason)", rej.Malformed)
	}
}

func TestThreadRepliesInLog_MissingLog(t *testing.T) {
	got, rej, err := outcome.ThreadRepliesInLog(t.TempDir()+"/absent.log", "n", nil)
	if err != nil || len(got) != 0 || rej.Total() != 0 {
		t.Errorf("got (%v, %+v, %v), want empty", got, rej, err)
	}
}

func TestThreadRepliesInLog_CapsDistinctTargets(t *testing.T) {
	var lines []string
	for n := range signalwire.MaxThreadReplyTargets {
		lines = append(lines, threadReplyLine(t, "n", signalwire.ThreadReply{TargetID: strconv.Itoa(n), TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "first"}))
	}
	lines = append(lines,
		threadReplyLine(t, "n", signalwire.ThreadReply{TargetID: "new", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}),
		threadReplyLine(t, "n", signalwire.ThreadReply{TargetID: "0", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed, Body: "second"}),
	)
	got, rej, err := outcome.ThreadRepliesInLog(writeLog(t, lines...), "n", nil)
	if err != nil {
		t.Fatal(err)
	}
	if rej.Malformed != 1 || rej.Total() != 1 {
		t.Errorf("rejections = %+v, want exactly the over-cap line counted Malformed", rej)
	}
	if len(got) != signalwire.MaxThreadReplyTargets || got[0].Body != "second" {
		t.Errorf("len=%d first=%+v, want %d targets with target 0 superseded", len(got), got[0], signalwire.MaxThreadReplyTargets)
	}
}

func TestThreadRepliesInLog_RejectsEvidenceFreeAddressedOnBotOnlyThread(t *testing.T) {
	bare := signalwire.ThreadReply{TargetID: "T1", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	other := signalwire.ThreadReply{TargetID: "T2", TargetKind: signalwire.TargetThread, Disposition: signalwire.DispositionAddressed}
	path := writeLog(t, threadReplyLine(t, "n", bare), threadReplyLine(t, "n", other))

	got, rej, err := outcome.ThreadRepliesInLog(path, "n", map[string]bool{"T1": true})
	if err != nil {
		t.Fatal(err)
	}
	if rej.Malformed != 1 {
		t.Errorf("Malformed = %d, want 1", rej.Malformed)
	}
	if want := []signalwire.ThreadReply{other}; !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v, want %+v", got, want)
	}

	got, rej, err = outcome.ThreadRepliesInLog(path, "n", nil)
	if err != nil || rej.Total() != 0 {
		t.Fatalf("nil set: err %v, rejections %+v, want none", err, rej)
	}
	if want := []signalwire.ThreadReply{bare, other}; !reflect.DeepEqual(got, want) {
		t.Errorf("nil set: got %+v, want %+v", got, want)
	}
}

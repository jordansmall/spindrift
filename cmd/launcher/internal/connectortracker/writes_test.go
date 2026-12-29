package connectortracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dedupmarker"
	"spindrift.dev/launcher/internal/forge"
)

// writeGuest answers tracker.issue from issue (an error when issueErr is set),
// tracker.transition with transition (or transitionErr), and records every call.
type writeGuest struct {
	issue         string
	issueErr      error
	transition    string
	transitionErr error
	editErr       error
	commentErr    error
	fileURL       string
	fileErr       error
	closeErr      error
	calls         []recordedCall
}

func (g *writeGuest) call(_ context.Context, method string, params, result any) error {
	raw, _ := json.Marshal(params)
	var p map[string]any
	_ = json.Unmarshal(raw, &p)
	g.calls = append(g.calls, recordedCall{Method: method, Params: p})
	switch method {
	case CapTransition:
		if g.transitionErr != nil {
			return g.transitionErr
		}
		return json.Unmarshal([]byte(g.transition), result)
	case CapEditLabels:
		return g.editErr
	case "tracker.issue":
		if g.issueErr != nil {
			return g.issueErr
		}
		return json.Unmarshal([]byte(g.issue), result)
	case CapComment:
		return g.commentErr
	case CapFileIssue:
		if g.fileErr != nil {
			return g.fileErr
		}
		return json.Unmarshal([]byte(g.fileURL), result)
	case CapCloseIssue:
		return g.closeErr
	case "tracker.listLabels":
		return json.Unmarshal([]byte(`{"labels":["a","b"]}`), result)
	case "tracker.createLabel":
		return json.Unmarshal([]byte(`{}`), result)
	}
	return errors.New("guest: no such method " + method)
}

func (g *writeGuest) methods() []string {
	var out []string
	for _, c := range g.calls {
		out = append(out, c.Method)
	}
	return out
}

func (g *writeGuest) edits() []recordedCall {
	var out []recordedCall
	for _, c := range g.calls {
		if c.Method == CapEditLabels {
			out = append(out, c)
		}
	}
	return out
}

func issueJSON(status string, labels ...string) string {
	b, _ := json.Marshal(map[string]any{"number": "7", "title": "t", "state": "open", "labels": append([]string{}, labels...), "status": status})
	return string(b)
}

var (
	writeCaps  = []string{CapTransition, CapEditLabels}
	hybridLC   = Lifecycle{Labels: forge.DispatchLabels{Dispatchable: "ready", InProgress: "wip", Complete: "done", Failed: "bad", Ambiguous: "amb"}, IssueURL: "https://tracker.example/{repo}/issues/{n}"}
	verdictLC  = forge.NewVerdictLabels(forge.VerdictLabel{Verdict: "recommend", Label: "rec"})
	statusMap  = map[forge.DispatchState]string{forge.InProgress: "In Progress", forge.Complete: "Done", forge.Failed: "Blocked"}
	resolution = map[forge.DispatchState]string{forge.Complete: "Fixed"}
)

func lifecycle(statusOnly bool) Lifecycle {
	lc := hybridLC
	lc.Statuses = statusMap
	lc.Resolutions = resolution
	lc.VerdictLabels = verdictLC
	lc.StatusOnly = statusOnly
	if statusOnly {
		lc.Labels = forge.DispatchLabels{}
	}
	return lc
}

func writeTracker(t *testing.T, g *writeGuest, lc Lifecycle, caps []string) forge.IssueTracker {
	t.Helper()
	return mustTracker(t, g.call, lc, testTarget, caps)
}

func strs(v any) []string {
	var out []string
	for _, e := range v.([]any) {
		out = append(out, e.(string))
	}
	return out
}

func TestTransitionMovedStripsStaleLabels(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatal(err)
	}
	want := recordedCall{Method: CapTransition, Params: map[string]any{
		"target": map[string]any{"api": "https://api.example", "repo": "o/r", "dialect": ""},
		"number": "7", "state": "complete",
		"mapping": map[string]any{
			"in-progress": map[string]any{"status": "In Progress", "resolution": ""},
			"complete":    map[string]any{"status": "Done", "resolution": "Fixed"},
			"failed":      map[string]any{"status": "Blocked", "resolution": ""},
		},
	}}
	if !reflect.DeepEqual(g.calls[0], want) {
		t.Errorf("transition call = %+v, want %+v", g.calls[0], want)
	}
	e := g.edits()
	if len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["remove"]), []string{"wip", "bad"}) || len(strs(e[0].Params["add"])) != 0 {
		t.Errorf("edits = %+v, want one removal of wip and the stale failed label", e)
	}
}

func TestTransitionMovedPostStripFailureIsIgnored(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, editErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
}

func TestTransitionRequestCarriesStateAndMapping(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","status":"Done","offered":[]}`}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatal(err)
	}
	p := g.calls[0].Params
	if p["state"] != "complete" {
		t.Errorf("state = %v, want complete", p["state"])
	}
	if _, resolved := p["status"]; resolved {
		t.Errorf("core still sends a resolved status: %v", p)
	}
	want := map[string]any{
		"in-progress": map[string]any{"status": "In Progress", "resolution": ""},
		"complete":    map[string]any{"status": "Done", "resolution": "Fixed"},
		"failed":      map[string]any{"status": "Blocked", "resolution": ""},
	}
	if !reflect.DeepEqual(p["mapping"], want) {
		t.Errorf("mapping = %v, want %v", p["mapping"], want)
	}
}

func TestTransitionStateNameIsDispatchStateString(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("Open")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	var state any
	for _, c := range g.calls {
		if c.Method == CapTransition {
			state = c.Params["state"]
		}
	}
	if state != "in-progress" {
		t.Errorf("state = %v, want in-progress", state)
	}
}

func TestTransitionMovedStripFailureWarnsOnStderr(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, editErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	trErr := tr.TransitionState("7", forge.InProgress, forge.Complete)
	os.Stderr = orig
	_ = w.Close()
	out, _ := io.ReadAll(r)
	if trErr != nil {
		t.Fatalf("err = %v, want nil", trErr)
	}
	if !strings.Contains(string(out), "#7") || !strings.Contains(string(out), "boom") {
		t.Errorf("stderr = %q, want a warning naming the issue and the failure", out)
	}
}

func TestTransitionUnavailableHybridSwapsLabel(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unavailable","offered":["X"]}`}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatal(err)
	}
	e := g.edits()
	if len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["add"]), []string{"done"}) || !reflect.DeepEqual(strs(e[0].Params["remove"]), []string{"wip", "bad"}) {
		t.Errorf("edits = %+v, want add done, remove wip and bad", e)
	}
}

func TestTransitionUnmappedHybridSwapsLabel(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unmapped","offered":[]}`}
	lc := lifecycle(false)
	lc.Statuses = nil
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); err != nil {
		t.Fatal(err)
	}
	if m, _ := g.calls[0].Params["mapping"].(map[string]any); len(m) != 0 {
		t.Errorf("mapping = %v, want empty when no state names a status", m)
	}
	e := g.edits()
	if len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["add"]), []string{"done"}) {
		t.Errorf("edits = %+v, want add done", e)
	}
}

func TestTransitionNoStatusNoLabelErrors(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unmapped","offered":[]}`}
	lc := lifecycle(false)
	lc.Statuses = nil
	lc.Labels = forge.DispatchLabels{}
	tr := writeTracker(t, g, lc, writeCaps)
	err := tr.TransitionState("7", forge.InProgress, forge.Complete)
	if err == nil || !strings.Contains(err.Error(), "no status mapping or fallback label configured for state complete") {
		t.Fatalf("err = %v", err)
	}
	if len(g.edits()) != 0 {
		t.Errorf("edits = %+v, want none", g.edits())
	}
}

func TestTransitionUnavailableStatusOnlyRefuses(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unavailable","status":"Done","offered":["Review","Closed"]}`, issue: issueJSON("Open")}
	tr := writeTracker(t, g, lifecycle(true), writeCaps)
	err := tr.TransitionState("7", forge.InProgress, forge.Complete)
	var refused *forge.TransitionRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *TransitionRefusedError", err)
	}
	want := forge.TransitionRefusedError{Issue: "7", From: "Open", To: "Done", Offered: []string{"Review", "Closed"}}
	if !reflect.DeepEqual(*refused, want) {
		t.Errorf("refusal = %+v, want %+v", *refused, want)
	}
	if len(g.edits()) != 0 {
		t.Errorf("edits = %+v, want none", g.edits())
	}
}

func TestTransitionUnmappedStatusOnlyRefuses(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unmapped","offered":[]}`, issue: issueJSON("Open")}
	lc := lifecycle(true)
	lc.Statuses = nil
	tr := writeTracker(t, g, lc, writeCaps)
	err := tr.TransitionState("7", forge.InProgress, forge.Complete)
	var refused *forge.TransitionRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v, want *TransitionRefusedError", err)
	}
	want := forge.TransitionRefusedError{Issue: "7", From: "Open", State: "complete"}
	if !reflect.DeepEqual(*refused, want) {
		t.Errorf("refusal = %+v, want %+v", *refused, want)
	}
	if len(g.edits()) != 0 {
		t.Errorf("edits = %+v, want none", g.edits())
	}
}

func TestTransitionRefusalSurvivesFailedStatusRead(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unavailable","status":"Done","offered":["Review"]}`, issueErr: errors.New("down")}
	tr := writeTracker(t, g, lifecycle(true), writeCaps)
	err := tr.TransitionState("7", forge.InProgress, forge.Complete)
	var refused *forge.TransitionRefusedError
	if !errors.As(err, &refused) || refused.From != "" || refused.To != "Done" {
		t.Fatalf("err = %v, want a refusal with empty From", err)
	}
}

func TestTransitionErrorPropagatesWithoutFallback(t *testing.T) {
	boom := errors.New("transition requires field")
	g := &writeGuest{transitionErr: boom}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want %v", err, boom)
	}
	if len(g.edits()) != 0 {
		t.Errorf("edits = %+v, want none", g.edits())
	}
}

func TestTransitionUnknownOutcomeIsAnswerError(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"sideways","offered":[]}`}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.InProgress, forge.Complete); !errors.Is(err, ErrAnswer) {
		t.Fatalf("err = %v, want ErrAnswer", err)
	}
}

func TestClaimAlreadyClaimedByLabel(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("Open", "wip")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
	if !errors.Is(err, forge.ErrAlreadyClaimed) {
		t.Fatalf("err = %v, want ErrAlreadyClaimed", err)
	}
	if got := g.methods(); !reflect.DeepEqual(got, []string{"tracker.issue"}) {
		t.Errorf("calls = %v, want only the issue read", got)
	}
}

func TestClaimAlreadyClaimedByNativeStatus(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("in progress")}
	tr := writeTracker(t, g, lifecycle(true), writeCaps)
	err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
	if !errors.Is(err, forge.ErrAlreadyClaimed) {
		t.Fatalf("err = %v, want ErrAlreadyClaimed", err)
	}
	if got := g.methods(); !reflect.DeepEqual(got, []string{"tracker.issue"}) {
		t.Errorf("calls = %v, want only the issue read", got)
	}
}

func TestClaimNativeStatusExemptsSharedFromStatus(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("In Progress")}
	lc := lifecycle(true)
	lc.Statuses = map[forge.DispatchState]string{forge.Dispatchable: "In Progress", forge.InProgress: "In Progress"}
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("err = %v, want the claim to proceed", err)
	}
}

func TestClaimStatusOnlyIgnoresLabelClaim(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("Open", "wip")}
	lc := lifecycle(true)
	lc.Labels = hybridLC.Labels
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatalf("err = %v, want the label claim ignored", err)
	}
}

func TestClaimStripsSettledLabelsBeforeNativeClaim(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("Open", "done", "rec", "other")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	if got, want := g.methods(), []string{"tracker.issue", CapEditLabels, CapTransition, CapEditLabels}; !reflect.DeepEqual(got, want) {
		t.Fatalf("calls = %v, want %v", got, want)
	}
	strip := g.calls[1].Params
	if got := strs(strip["remove"]); !reflect.DeepEqual(got, []string{"done", "rec"}) || len(strs(strip["add"])) != 0 {
		t.Errorf("strip = %+v, want remove [done rec]", strip)
	}
}

func TestClaimHandsItsReadToTheLabelSwap(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unmapped","offered":[]}`, issue: issueJSON("Open", "ready", "keep")}
	lc := lifecycle(false)
	lc.Statuses = nil
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	e := g.edits()
	if len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["carried"]), []string{"ready", "keep"}) {
		t.Errorf("edits = %+v, want the one swap carrying the claim's read", e)
	}
}

func TestClaimHandsItsReadToTheStripButNotToTheSwapAfterIt(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unavailable","offered":[]}`, issue: issueJSON("Open", "done", "ready")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	e := g.edits()
	if len(e) != 2 {
		t.Fatalf("edits = %+v, want the strip then the swap", e)
	}
	if got := strs(e[0].Params["carried"]); !reflect.DeepEqual(got, []string{"done", "ready"}) {
		t.Errorf("strip carried = %v, want the claim's read: no write precedes it", got)
	}
	if e[1].Params["carried"] != nil {
		t.Errorf("swap carried = %v, want null: the read predates the strip", e[1].Params["carried"])
	}
}

func TestClaimSettledStripFailureFailsClaim(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("Open", "done"), editErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
	if err == nil || !strings.Contains(err.Error(), "strip settled labels before claim") {
		t.Fatalf("err = %v", err)
	}
	for _, m := range g.methods() {
		if m == CapTransition {
			t.Errorf("transition called after a failed strip: %v", g.methods())
		}
	}
}

func TestClaimWithoutNativeStatusSkipsSettledStrip(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"unmapped","offered":[]}`, issue: issueJSON("Open", "done")}
	lc := lifecycle(false)
	lc.Statuses = nil
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress); err != nil {
		t.Fatal(err)
	}
	// The label swap is the only edit; its removal set already names the settled labels.
	if e := g.edits(); len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["add"]), []string{"wip"}) {
		t.Errorf("edits = %+v, want the one label swap", e)
	}
}

func TestCompleteVerdictSwapsInProgressLabel(t *testing.T) {
	g := &writeGuest{issue: issueJSON("Open", "wip")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.CompleteVerdict("7", "recommend"); err != nil {
		t.Fatal(err)
	}
	e := g.edits()
	if len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["add"]), []string{"rec"}) || !reflect.DeepEqual(strs(e[0].Params["remove"]), []string{"wip"}) {
		t.Errorf("edits = %+v, want add rec, remove wip", e)
	}
	g.requireConforms(t)
}

func TestCompleteVerdictHandsItsGuardReadToTheEdit(t *testing.T) {
	g := &writeGuest{issue: issueJSON("Open", "wip", "keep")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.CompleteVerdict("7", "recommend"); err != nil {
		t.Fatal(err)
	}
	if e := g.edits(); len(e) != 1 || !reflect.DeepEqual(strs(e[0].Params["carried"]), []string{"wip", "keep"}) {
		t.Errorf("edits = %+v, want the guard's read carried", e)
	}
}

func TestCompleteVerdictGuardsMissingInProgressLabel(t *testing.T) {
	g := &writeGuest{issue: issueJSON("Open", "other")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	err := tr.CompleteVerdict("7", "recommend")
	if err == nil || !strings.Contains(err.Error(), `expected "wip" label`) {
		t.Fatalf("err = %v", err)
	}
	if len(g.edits()) != 0 {
		t.Errorf("edits = %+v, want none", g.edits())
	}
}

func TestCompleteVerdictUnconfiguredMakesNoCall(t *testing.T) {
	g := &writeGuest{issue: issueJSON("Open", "wip")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	if err := tr.CompleteVerdict("7", "reject"); err == nil {
		t.Fatal("want an error for an unconfigured verdict")
	}
	if len(g.calls) != 0 {
		t.Errorf("calls = %v, want none", g.methods())
	}
}

func TestCompleteVerdictWithoutInProgressLabelSkipsRead(t *testing.T) {
	g := &writeGuest{}
	lc := lifecycle(true)
	tr := writeTracker(t, g, lc, writeCaps)
	if err := tr.CompleteVerdict("7", "recommend"); err != nil {
		t.Fatal(err)
	}
	if got := g.methods(); !reflect.DeepEqual(got, []string{CapEditLabels}) {
		t.Errorf("calls = %v, want one label edit", got)
	}
}

func TestCompleteVerdictWithoutAReadCarriesNothing(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(true), writeCaps)
	if err := tr.CompleteVerdict("7", "recommend"); err != nil {
		t.Fatal(err)
	}
	if e := g.edits(); len(e) != 1 || e[0].Params["carried"] != nil {
		t.Errorf("edits = %+v, want carried null", e)
	}
}

func TestLabelRegistryPassesThrough(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(false), []string{CapLabels})
	got, err := tr.ListLabels()
	if err != nil || !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Fatalf("ListLabels = %v, %v", got, err)
	}
	if err := tr.CreateLabel("x", "desc", "ff0000"); err != nil {
		t.Fatal(err)
	}
	p := g.calls[1].Params
	if g.calls[1].Method != "tracker.createLabel" || p["name"] != "x" || p["description"] != "desc" || p["color"] != "ff0000" {
		t.Errorf("createLabel call = %+v", g.calls[1])
	}
}

func postCaps(caps ...string) []string { return caps }

func (g *writeGuest) last() recordedCall { return g.calls[len(g.calls)-1] }

func TestCommentStripsFirstResearchMarkerAndFlagsIt(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapComment))
	body := forge.ResearchMarker + "\nverdict\n  " + forge.ResearchMarker + "  \nquoted"
	if err := tr.Comment("7", body); err != nil {
		t.Fatal(err)
	}
	c := g.last()
	if c.Method != CapComment || c.Params["number"] != "7" || c.Params["research"] != true {
		t.Errorf("call = %+v", c)
	}
	if want := "verdict\n  " + forge.ResearchMarker + "  \nquoted"; c.Params["body"] != want {
		t.Errorf("body = %q, want %q", c.Params["body"], want)
	}
	g.requireConforms(t)
}

func TestCommentWithoutMarkerPassesVerbatim(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapComment))
	body := "plain\nbody " + forge.ResearchMarker + "\n"
	if err := tr.Comment("7", body); err != nil {
		t.Fatal(err)
	}
	if c := g.last(); c.Params["body"] != body || c.Params["research"] != false {
		t.Errorf("call = %+v", c)
	}
}

func TestCommentGuestErrorPropagates(t *testing.T) {
	g := &writeGuest{commentErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapComment))
	if err := tr.Comment("7", "x"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

func TestPostIssueSplitsDedupMarkerAndSendsIssueType(t *testing.T) {
	g := &writeGuest{fileURL: `{"url":"https://tracker.example/o/r/issues/7"}`}
	lc := lifecycle(false)
	lc.IssueType = "Bug"
	tr := writeTracker(t, g, lc, postCaps(CapFileIssue))
	filer, ok := forge.As[forge.HostPostedIssueFiler](tr)
	if !ok {
		t.Fatal("no filer")
	}
	marker := dedupmarker.Build([]string{"a", "b"})
	ref, err := filer.PostIssue("title", dedupmarker.Append("desc", marker), []string{"l1"})
	if err != nil || ref != (forge.IssueRef{ID: "7", URL: "https://tracker.example/o/r/issues/7"}) {
		t.Fatalf("ref, err = %+v, %v", ref, err)
	}
	p := g.last().Params
	if g.last().Method != CapFileIssue || p["title"] != "title" || p["body"] != "desc" || p["dedupMarker"] != marker || p["issueType"] != "Bug" || !reflect.DeepEqual(strs(p["labels"]), []string{"l1"}) {
		t.Errorf("call = %+v", g.last())
	}
	g.requireConforms(t)
}

func TestPostIssueNilLabelsSendEmptyList(t *testing.T) {
	g := &writeGuest{fileURL: `{"url":"https://tracker.example/o/r/issues/7"}`}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapFileIssue))
	filer, _ := forge.As[forge.HostPostedIssueFiler](tr)
	if _, err := filer.PostIssue("t", "b", nil); err != nil {
		t.Fatal(err)
	}
	if l, ok := g.last().Params["labels"].([]any); !ok || len(l) != 0 {
		t.Errorf("labels = %#v, want []", g.last().Params["labels"])
	}
}

func TestPostIssueRefusesAnUnusableURLAsFiledWithoutRetry(t *testing.T) {
	for name, url := range map[string]string{
		"empty":           "",
		"http scheme":     "http://tracker.example/o/r/issues/7",
		"other host":      "https://evil.example/o/r/issues/7",
		"host suffix":     "https://tracker.example.evil.example/o/r/issues/7",
		"other port":      "https://tracker.example:8443/o/r/issues/7",
		"userinfo":        "https://u:p@tracker.example/o/r/issues/7",
		"no issue id":     "https://tracker.example/o/r/issues",
		"non-numeric id":  "https://tracker.example/o/r/issues/new",
		"not a url":       "://",
		"relative":        "/o/r/issues/7",
		"zero id":         "https://tracker.example/o/r/issues/0",
		"no path":         "https://tracker.example",
		"other repo":      "https://tracker.example/other/repo/issues/7",
		"pull":            "https://tracker.example/o/r/pull/7",
		"pulls":           "https://tracker.example/o/r/pulls/7",
		"extra segment":   "https://tracker.example/o/r/issues/7/x",
		"missing segment": "https://tracker.example/o/issues/7",
		"query":           "https://tracker.example/o/r/issues/7?x=1",
		"empty query":     "https://tracker.example/o/r/issues/7?",
		"fragment":        "https://tracker.example/o/r/issues/7#c",
		"trailing slash":  "https://tracker.example/o/r/issues/7/",
		"escaped id":      "https://tracker.example/o/r/issues/%37",
		"opaque":          "https:o/r/issues/7",
	} {
		t.Run(name, func(t *testing.T) {
			g := &writeGuest{fileURL: fmt.Sprintf(`{"url":%q}`, url)}
			tr := writeTracker(t, g, lifecycle(false), postCaps(CapFileIssue))
			filer, _ := forge.As[forge.HostPostedIssueFiler](tr)
			got, err := filer.PostIssue("t", "b", nil)
			if !errors.Is(err, ErrAnswer) || !errors.Is(err, forge.ErrFiledUnusableURL) {
				t.Fatalf("err = %v, want ErrAnswer and ErrFiledUnusableURL", err)
			}
			if got != (forge.IssueRef{}) || !strings.Contains(err.Error(), "filed") || !strings.Contains(err.Error(), "unusable") {
				t.Errorf("ref = %+v, err = %v", got, err)
			}
			if len(g.calls) != 1 || g.calls[0].Method != CapFileIssue {
				t.Errorf("calls = %+v, want exactly one fileIssue", g.calls)
			}
		})
	}
}

// postIssueURL files one issue against a tracker with the given issue-URL
// template, whose guest answers url, and returns PostIssue's result.
func postIssueURL(t *testing.T, template, repo, ids, url string) (forge.IssueRef, error) {
	t.Helper()
	lc := lifecycle(false)
	lc.IssueURL = template
	caps := postCaps(CapFileIssue)
	if ids != "" {
		caps = append(caps, ids)
	}
	g := &writeGuest{fileURL: fmt.Sprintf(`{"url":%q}`, url)}
	tr := mustTracker(t, g.call, lc, Target{API: "https://api.example", Repo: repo}, caps)
	filer, _ := forge.As[forge.HostPostedIssueFiler](tr)
	return filer.PostIssue("t", "b", nil)
}

func TestPostIssueMatchesTheTrackersIssueURLShape(t *testing.T) {
	const plain = "https://tracker.example/{repo}/issues/{n}"
	const browse = "https://tracker.example/browse/{repo}-{n}"
	for name, c := range map[string]struct {
		template, repo, ids, url, id string
		ok                           bool
	}{
		"plain":           {plain, "o/r", "", "https://tracker.example/o/r/issues/7", "7", true},
		"path any case":   {plain, "o/r", "", "https://Tracker.Example/O/R/Issues/7", "7", true},
		"subpath":         {"https://tracker.example/sub/{repo}/issues/{n}", "o/r", "", "https://tracker.example/sub/o/r/issues/7", "7", true},
		"subpath dropped": {"https://tracker.example/sub/{repo}/issues/{n}", "o/r", "", "https://tracker.example/o/r/issues/7", "", false},
		"project key":     {browse, "ENG", CapProjectKeyIDs, "https://tracker.example/browse/ENG-7", "ENG-7", true},
		"other project":   {browse, "ENG", CapProjectKeyIDs, "https://tracker.example/browse/OPS-7", "", false},
		"prefix of a key": {browse, "ENG", CapProjectKeyIDs, "https://tracker.example/browse/XENG-7", "", false},
		"empty shape":     {"", "o/r", "", "https://tracker.example/o/r/issues/7", "", false},
		"n holds a slash": {plain, "o/r", "", "https://tracker.example/o/r/issues/1/7", "", false},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := postIssueURL(t, c.template, c.repo, c.ids, c.url)
			if c.ok && (err != nil || got != (forge.IssueRef{ID: c.id, URL: c.url})) {
				t.Errorf("ref, err = %+v, %v; want id %q accepted", got, err, c.id)
			}
			if !c.ok && !errors.Is(err, forge.ErrFiledUnusableURL) {
				t.Errorf("ref, err = %+v, %v; want ErrFiledUnusableURL", got, err)
			}
		})
	}
}

func TestNewRejectsAMalformedIssueURLTemplate(t *testing.T) {
	for name, c := range map[string]struct{ template, want string }{
		"unparseable":    {"https://tracker.example/%zz/{n}", "does not parse"},
		"no host":        {"/{repo}/issues/{n}", "has no host"},
		"bare port host": {"https://:443/{repo}/issues/{n}", "has no host"},
		"no trailing n":  {"https://tracker.example/{repo}/issues", "does not end in {n}"},
		"n not last":     {"https://tracker.example/{n}/{repo}", "does not end in {n}"},
	} {
		t.Run(name, func(t *testing.T) {
			lc := lifecycle(false)
			lc.IssueURL = c.template
			_, err := newTracker((&writeGuest{}).call, lc, testTarget, postCaps(CapFileIssue))
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Errorf("err = %v, want one containing %q", err, c.want)
			}
		})
	}
}

// https and its default port 443 name one origin, so a filed URL that spells
// the port out (or leaves it off) is on the tracker's web host either way. Any
// other port must match exactly.
func TestPostIssueTreatsTheDefaultHTTPSPortAsImplied(t *testing.T) {
	for name, tc := range map[string]struct {
		host, url string
		refused   bool
	}{
		"port only on the filed url":            {"tracker.example", "https://tracker.example:443/o/r/issues/7", false},
		"port only on the template":             {"tracker.example:443", "https://tracker.example/o/r/issues/7", false},
		"port on both":                          {"tracker.example:443", "https://Tracker.Example:443/o/r/issues/7", false},
		"non-default port on both":              {"tracker.example:8443", "https://tracker.example:8443/o/r/issues/7", false},
		"non-default filed port, default host":  {"tracker.example:443", "https://tracker.example:8443/o/r/issues/7", true},
		"non-default filed port, implied host":  {"tracker.example", "https://tracker.example:8443/o/r/issues/7", true},
		"no filed port, non-default host":       {"tracker.example:8443", "https://tracker.example/o/r/issues/7", true},
		"default filed port, non-default host":  {"tracker.example:8443", "https://tracker.example:443/o/r/issues/7", true},
		"empty template refuses every url":      {"", "https://tracker.example/o/r/issues/7", true},
		"empty template, empty filed host":      {"", "https:///o/r/issues/7", true},
		"host set, filed host is a bare port":   {"tracker.example", "https://:443/o/r/issues/7", true},
		"empty template, filed host bare port":  {"", "https://:443/o/r/issues/7", true},
		"empty template, filed host is a colon": {"", "https://:/o/r/issues/7", true},
	} {
		t.Run(name, func(t *testing.T) {
			template := ""
			if tc.host != "" {
				template = "https://" + tc.host + "/{repo}/issues/{n}"
			}
			got, err := postIssueURL(t, template, "o/r", "", tc.url)
			if tc.refused {
				if !errors.Is(err, forge.ErrFiledUnusableURL) {
					t.Errorf("err = %v, want ErrFiledUnusableURL", err)
				}
				return
			}
			if err != nil || got.URL != tc.url || got.ID != "7" {
				t.Errorf("ref, err = %+v, %v; want url %q, id 7", got, err, tc.url)
			}
		})
	}
}

func TestPostIssueGuestErrorPropagates(t *testing.T) {
	g := &writeGuest{fileErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapFileIssue))
	filer, _ := forge.As[forge.HostPostedIssueFiler](tr)
	if _, err := filer.PostIssue("t", "b", nil); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("err = %v", err)
	}
}

func TestCloseMergedIssueClosesAnOpenIssueThroughTheConnector(t *testing.T) {
	g := &writeGuest{issue: issueJSON("")}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapCloseIssue))
	closer, ok := forge.As[forge.MergeCloser](tr)
	if !ok {
		t.Fatal("no MergeCloser")
	}
	if err := closer.CloseMergedIssue("7"); err != nil {
		t.Fatal(err)
	}
	if got := g.methods(); !reflect.DeepEqual(got, []string{"tracker.issue", CapCloseIssue}) {
		t.Fatalf("calls = %v, want a read then the close", got)
	}
	if p := g.last().Params; p["number"] != "7" {
		t.Errorf("close params = %+v", p)
	}
}

func TestCloseMergedIssueSkipsAClosedIssue(t *testing.T) {
	g := &writeGuest{issue: `{"number":"7","title":"t","state":"closed","labels":[]}`}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapCloseIssue))
	closer, _ := forge.As[forge.MergeCloser](tr)
	if err := closer.CloseMergedIssue("7"); err != nil {
		t.Fatal(err)
	}
	if got := g.methods(); !reflect.DeepEqual(got, []string{"tracker.issue"}) {
		t.Errorf("calls = %v, want only the read", got)
	}
}

func TestCloseMergedIssueCloseErrorPropagates(t *testing.T) {
	g := &writeGuest{issue: issueJSON(""), closeErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapCloseIssue))
	closer, _ := forge.As[forge.MergeCloser](tr)
	if err := closer.CloseMergedIssue("7"); err == nil || !strings.Contains(err.Error(), "boom") {
		t.Errorf("close err = %v", err)
	}
}

func TestCloseMergedIssueReadErrorPropagates(t *testing.T) {
	g := &writeGuest{issueErr: errors.New("gone")}
	tr := writeTracker(t, g, lifecycle(false), postCaps(CapCloseIssue))
	closer, _ := forge.As[forge.MergeCloser](tr)
	if err := closer.CloseMergedIssue("7"); err == nil || !strings.Contains(err.Error(), "gone") || len(g.calls) != 1 {
		t.Errorf("read err = %v, calls %v", err, g.methods())
	}
}

func TestNoMergeCloserWithoutTheCapability(t *testing.T) {
	tr := writeTracker(t, &writeGuest{}, lifecycle(false), postCaps(CapFileIssue))
	if _, ok := forge.As[forge.MergeCloser](tr); ok {
		t.Error("MergeCloser exposed without CapCloseIssue")
	}
}

func TestAddLabelsSendsOneEditAndSkipsEmpties(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(false), []string{CapEditLabels})
	lb, ok := forge.As[forge.IssueLabeler](tr)
	if !ok {
		t.Fatal("no IssueLabeler with tracker.editLabels advertised")
	}
	if err := lb.AddLabels("7", []string{"a", "", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := lb.AddLabels("7", []string{""}); err != nil {
		t.Fatal(err)
	}
	edits := g.edits()
	if len(edits) != 1 || len(g.calls) != 1 {
		t.Fatalf("calls = %v, want one label edit", g.methods())
	}
	if got := strs(edits[0].Params["add"]); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("add = %v", got)
	}
	if got := edits[0].Params["number"]; got != "7" {
		t.Errorf("number = %v", got)
	}
}

func TestRemoveLabelsSendsOneEditAndSkipsEmpties(t *testing.T) {
	g := &writeGuest{}
	tr := writeTracker(t, g, lifecycle(false), []string{CapEditLabels})
	ul, ok := forge.As[forge.IssueUnlabeler](tr)
	if !ok {
		t.Fatal("no IssueUnlabeler with tracker.editLabels advertised")
	}
	if err := ul.RemoveLabels("7", []string{"a", "", "b"}); err != nil {
		t.Fatal(err)
	}
	if err := ul.RemoveLabels("7", []string{""}); err != nil {
		t.Fatal(err)
	}
	edits := g.edits()
	if len(edits) != 1 || len(g.calls) != 1 {
		t.Fatalf("calls = %v, want one label edit", g.methods())
	}
	if got := strs(edits[0].Params["remove"]); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("remove = %v", got)
	}
	if got := strs(edits[0].Params["add"]); len(got) != 0 {
		t.Errorf("add = %v, want none", got)
	}
}

func TestAddLabelsSurfacesConnectorError(t *testing.T) {
	g := &writeGuest{editErr: errors.New("boom")}
	tr := writeTracker(t, g, lifecycle(false), []string{CapEditLabels})
	lb, ok := forge.As[forge.IssueLabeler](tr)
	if !ok {
		t.Fatal("IssueLabeler hidden")
	}
	if err := lb.AddLabels("7", []string{"a"}); err == nil {
		t.Fatal("want the Connector's error")
	}
}

func TestClaimAlreadyClaimedWithoutStatusNamesTheLabel(t *testing.T) {
	g := &writeGuest{transition: `{"outcome":"moved","offered":[]}`, issue: issueJSON("", "wip")}
	tr := writeTracker(t, g, lifecycle(false), writeCaps)
	err := tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
	if !errors.Is(err, forge.ErrAlreadyClaimed) {
		t.Fatalf("err = %v, want ErrAlreadyClaimed", err)
	}
	if !strings.Contains(err.Error(), `("wip")`) {
		t.Errorf("err = %q, want it to name the in-progress label", err)
	}
}

func TestPostIssueUnusableURLReturnsNoReferenceAndSaysFiled(t *testing.T) {
	got, err := postIssueURL(t, "https://tracker.example/browse/{repo}-{n}", "ENG", CapProjectKeyIDs, "https://tracker.example/browse/OPS-7")
	if got != (forge.IssueRef{}) || !errors.Is(err, forge.ErrFiledUnusableURL) {
		t.Errorf("ref, err = %+v, %v; want the zero ref and ErrFiledUnusableURL", got, err)
	}
	if err != nil && !strings.Contains(err.Error(), "filed") {
		t.Errorf("err = %q, want it to say the issue was filed", err)
	}
}

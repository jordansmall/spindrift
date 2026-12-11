package connectortracker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectorprotocol/schematest"
	"spindrift.dev/launcher/internal/dedupmarker"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

var testLabels = forge.DispatchLabels{Dispatchable: "ready-for-agent"}

var testLifecycle = Lifecycle{Labels: testLabels, IssueURL: "https://tracker.example/{repo}/issues/{n}"}

var testTarget = Target{API: "https://api.example", Repo: "o/r"}

type recordedCall = schematest.Call

// stubGuest answers each method with the JSON in replies and records the calls.
func stubGuest(t *testing.T, replies map[string]string) (func(context.Context, string, any, any) error, *[]recordedCall) {
	t.Helper()
	return stubGuestErrs(t, replies, nil)
}

// stubGuestErrs is stubGuest where each method in errs first fails with its
// queued errors, one per call, before it answers from replies.
func stubGuestErrs(t *testing.T, replies map[string]string, errs map[string][]error) (func(context.Context, string, any, any) error, *[]recordedCall) {
	t.Helper()
	var calls []recordedCall
	return func(_ context.Context, method string, params, result any) error {
		raw, err := json.Marshal(params)
		if err != nil {
			t.Fatal(err)
		}
		var p map[string]any
		if err := json.Unmarshal(raw, &p); err != nil {
			t.Fatal(err)
		}
		calls = append(calls, recordedCall{Method: method, Params: p})
		if q := errs[method]; len(q) > 0 {
			errs[method] = q[1:]
			return q[0]
		}
		reply, ok := replies[method]
		if !ok {
			return errors.New("guest: no such method " + method)
		}
		return json.Unmarshal([]byte(reply), result)
	}, &calls
}

// fakeClock is a retry.Clock that records its sleeps and never waits.
func fakeClock() (retry.Clock, *[]time.Duration) {
	var slept []time.Duration
	return retry.Clock{Now: time.Now, Sleep: func(d time.Duration) { slept = append(slept, d) }}, &slept
}

func TestNewRequiresCapability(t *testing.T) {
	c := &connectorhost.Connector{Capabilities: []string{"driver"}}
	_, err := New(c, testLifecycle, testTarget, retry.Clock{})
	if !errors.Is(err, ErrNotTracker) {
		t.Fatalf("err = %v, want ErrNotTracker", err)
	}
}

var listIssuesReplies = map[string]string{"tracker.listIssues": `{"issues":[
	{"number":"10","title":"b","state":"open","labels":["priority:high"]},
	{"number":"9","title":"a","state":"open","labels":[]}]}`}

func TestTrackerListIssuesSortsAndResolves(t *testing.T) {
	call, calls := stubGuest(t, listIssuesReplies)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	got, err := tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Number != "9" || got[1].Number != "10" {
		t.Fatalf("issues = %+v, want ascending by number", got)
	}
	if got[1].Priority != forge.ResolvePriority([]string{"priority:high"}) || got[1].State != forge.IssueOpen {
		t.Errorf("issue 10 = %+v, want resolved priority and open state", got[1])
	}
	want := recordedCall{Method: "tracker.listIssues", Params: map[string]any{
		"target": map[string]any{"api": "https://api.example", "repo": "o/r", "dialect": ""},
		"label":  "ready-for-agent", "status": "", "limit": float64(forge.DispatchablePoolLimit),
	}}
	if !reflect.DeepEqual((*calls)[0], want) {
		t.Errorf("call = %+v, want %+v", (*calls)[0], want)
	}
	schematest.RequireConforms(t, *calls, listIssuesReplies)
}

func TestTrackerDispatchablePageReadsOnePage(t *testing.T) {
	call, calls := stubGuest(t, listIssuesReplies)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	pager, ok := forge.As[forge.DispatchablePageLister](tr)
	if !ok {
		t.Fatal("layered tracker does not expose DispatchablePageLister")
	}
	if _, err := pager.ListDispatchablePage(); err != nil {
		t.Fatal(err)
	}
	want := recordedCall{Method: "tracker.listIssues", Params: map[string]any{
		"target": map[string]any{"api": "https://api.example", "repo": "o/r", "dialect": ""},
		"label":  "ready-for-agent", "status": "", "limit": float64(forge.ResultPageLimit),
	}}
	if len(*calls) != 1 || !reflect.DeepEqual((*calls)[0], want) {
		t.Errorf("calls = %+v, want [%+v]", *calls, want)
	}
}

func TestTrackerListOpenIssuesSendsNoSelector(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[]}`})
	lc := Lifecycle{Labels: testLabels, Statuses: map[forge.DispatchState]string{forge.Dispatchable: "Ready"}}
	tr := mustTracker(t, call, lc, testTarget, nil)
	if _, err := tr.ListOpenIssues(); err != nil {
		t.Fatal(err)
	}
	p := (*calls)[0].Params
	if p["label"] != "" || p["status"] != "" {
		t.Errorf("label = %v, status = %v; want both empty", p["label"], p["status"])
	}
}

func TestTrackerListIssuesSendsLabelAndStatus(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[]}`})
	lc := Lifecycle{Labels: testLabels, Statuses: map[forge.DispatchState]string{forge.Dispatchable: "Ready for Agent"}}
	tr := mustTracker(t, call, lc, testTarget, nil)
	if _, err := tr.ListIssues(forge.Dispatchable); err != nil {
		t.Fatal(err)
	}
	p := (*calls)[0].Params
	if p["label"] != "ready-for-agent" || p["status"] != "Ready for Agent" {
		t.Errorf("label = %v, status = %v; want both selectors", p["label"], p["status"])
	}
}

func TestTrackerListIssuesStatusOnlyState(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[]}`})
	lc := Lifecycle{Statuses: map[forge.DispatchState]string{forge.Dispatchable: "Ready"}}
	tr := mustTracker(t, call, lc, testTarget, nil)
	if _, err := tr.ListIssues(forge.Dispatchable); err != nil {
		t.Fatal(err)
	}
	p := (*calls)[0].Params
	if p["label"] != "" || p["status"] != "Ready" {
		t.Errorf("label = %v, status = %v; want status only", p["label"], p["status"])
	}
}

// A state with no selector must not widen to every open issue.
func TestTrackerListIssuesWithoutSelectorIsEmpty(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[{"number":"1","state":"open"}]}`})
	tr := mustTracker(t, call, Lifecycle{}, testTarget, nil)
	got, err := tr.ListIssues(forge.Dispatchable)
	if err != nil || len(got) != 0 || len(*calls) != 0 {
		t.Errorf("issues = %v, err = %v, guest calls = %v; want none and no call", got, err, *calls)
	}
}

func TestTrackerTargetCarriesDialect(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[]}`})
	tgt := Target{API: "https://j.example", Repo: "ENG", Dialect: "server"}
	tr := mustTracker(t, call, testLifecycle, tgt, nil)
	if _, err := tr.ListOpenIssues(); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"api": "https://j.example", "repo": "ENG", "dialect": "server"}
	if got := (*calls)[0].Params["target"]; !reflect.DeepEqual(got, want) {
		t.Errorf("target = %v, want %v", got, want)
	}
}

func TestTrackerListIssuesAcceptsEmptyBodyAndState(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[
		{"number":"7","title":"a","labels":["priority:high"]},
		{"number":"8","title":"b","body":"","state":"","labels":[]}]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	got, err := tr.ListIssues(forge.Dispatchable)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 {
		t.Fatalf("issues = %+v, want 2", got)
	}
	for _, iss := range got {
		if iss.Body != "" || iss.State != "" {
			t.Errorf("issue %s = %+v, want empty body and state", iss.Number, iss)
		}
	}
	if got[0].Priority != forge.ResolvePriority([]string{"priority:high"}) {
		t.Errorf("issue 7 priority = %v, want resolved from labels", got[0].Priority)
	}
}

func TestTrackerIssueRejectsEmptyState(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"1","title":"a","labels":[]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, err := tr.Issue("1"); !errors.Is(err, ErrAnswer) {
		t.Errorf("Issue err = %v, want ErrAnswer", err)
	}
}

func TestTrackerRejectsBadIssues(t *testing.T) {
	for name, body := range map[string]string{
		"state":  `{"number":"1","state":"merged"}`,
		"zero":   `{"number":"0","state":"open"}`,
		"signed": `{"number":"+1","state":"open"}`,
		"padded": `{"number":"01","state":"open"}`,
		"branch": `{"number":"1/../x","state":"open"}`,
	} {
		t.Run(name, func(t *testing.T) {
			call, _ := stubGuest(t, map[string]string{
				"tracker.issue":      body,
				"tracker.listIssues": `{"issues":[` + body + `]}`,
			})
			tr := mustTracker(t, call, testLifecycle, testTarget, nil)
			if _, err := tr.Issue("1"); !errors.Is(err, ErrAnswer) {
				t.Errorf("Issue err = %v, want ErrAnswer", err)
			}
			if _, err := tr.ListOpenIssues(); !errors.Is(err, ErrAnswer) {
				t.Errorf("ListOpenIssues err = %v, want ErrAnswer", err)
			}
		})
	}
}

func TestTrackerIssueRejectsOtherNumber(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"5","state":"open"}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, err := tr.Issue("4"); !errors.Is(err, ErrAnswer) {
		t.Fatalf("err = %v, want ErrAnswer", err)
	}
}

func TestTrackerIssueClosed(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"4","title":"t","body":"b","state":"closed","labels":["x"]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	got, err := tr.Issue("4")
	if err != nil {
		t.Fatal(err)
	}
	if got.State != forge.IssueClosed || got.Body != "b" || got.Title != "t" {
		t.Errorf("issue = %+v", got)
	}
}

func TestTrackerGuestErrorPassesThrough(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, err := tr.Issue("1"); err == nil {
		t.Error("guest error swallowed")
	}
}

func TestRoutesNamesTheRepoWithoutMutatingTheTable(t *testing.T) {
	table := []connectorhost.Route{
		{Method: "GET", Host: "api.example", Path: "/repos/{repo}/issues"},
		{Method: "GET", Host: "api.example", Path: "/user"},
	}
	got := Routes(table, "owner/name")
	want := []connectorhost.Route{
		{Method: "GET", Host: "api.example", Path: "/repos/owner/name/issues"},
		{Method: "GET", Host: "api.example", Path: "/user"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Routes = %v, want %v", got, want)
	}
	if table[0].Path != "/repos/{repo}/issues" {
		t.Errorf("Routes mutated its input: %v", table)
	}
}

func TestReadRoutesKeepsOnlyGETRoutesOfTheNamedRepo(t *testing.T) {
	table := []connectorhost.Route{
		{Method: "GET", Host: "api.example", Path: "/repos/{repo}/issues"},
		{Method: "POST", Host: "api.example", Path: "/repos/{repo}/issues"},
		{Method: "DELETE", Host: "api.example", Path: "/repos/{repo}/git/refs"},
	}
	got, err := ReadRoutes(table, "acme/lib")
	want := []connectorhost.Route{{Method: "GET", Host: "api.example", Path: "/repos/acme/lib/issues"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("ReadRoutes = %v, %v; want %v", got, err, want)
	}
	for _, bad := range []string{"", "acme", "../lib", "acme/..", "acme//lib", "acme/lib/../../x", "ac me/lib", "acme/lib?x"} {
		if _, err := ReadRoutes(table, bad); err == nil {
			t.Errorf("ReadRoutes accepted repo %q", bad)
		}
	}
}

// descendingIssuesReply is a guest answer of n open issues, newest first, that
// ignores the asked limit.
func descendingIssuesReply(n int) string {
	var sb strings.Builder
	sb.WriteString(`{"issues":[`)
	for i := n; i >= 1; i-- {
		if i != n {
			sb.WriteByte(',')
		}
		fmt.Fprintf(&sb, `{"number":"%d","title":"t","state":"open","labels":[]}`, i)
	}
	sb.WriteString(`]}`)
	return sb.String()
}

func TestTrackerListIssuesDispatchableCapsAtPoolLimit(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.listIssues": descendingIssuesReply(forge.DispatchablePoolLimit + 50)})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	var got []forge.Issue
	var err error
	out := captureStderr(t, func() { got, err = tr.ListIssues(forge.Dispatchable) })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != forge.DispatchablePoolLimit || got[0].Number != "1" || got[len(got)-1].Number != strconv.Itoa(forge.DispatchablePoolLimit) {
		t.Errorf("got %d issues, want the lowest %d oldest-first", len(got), forge.DispatchablePoolLimit)
	}
	if !strings.Contains(out, "priority order past the bound may be inexact") || strings.Contains(out, "rerun to drain") {
		t.Errorf("stderr = %q, want the pool warning and not the backlog warning", out)
	}
}

func TestTrackerListIssuesOtherStatesKeepThePageLimit(t *testing.T) {
	lc := Lifecycle{Labels: forge.DispatchLabels{
		Dispatchable: "ready-for-agent", InProgress: "agent-working", Failed: "agent-failed", Recoverable: "agent-recoverable",
	}}
	for _, c := range []struct {
		name string
		list func(forge.IssueTracker) ([]forge.Issue, error)
	}{
		{"InProgress", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListIssues(forge.InProgress) }},
		{"Failed", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListIssues(forge.Failed) }},
		{"Recoverable", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListIssues(forge.Recoverable) }},
		{"ListOpenIssues", func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListOpenIssues() }},
	} {
		t.Run(c.name, func(t *testing.T) {
			call, calls := stubGuest(t, map[string]string{"tracker.listIssues": descendingIssuesReply(forge.ResultPageLimit + 50)})
			tr := mustTracker(t, call, lc, testTarget, nil)

			got, err := c.list(tr)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != forge.ResultPageLimit {
				t.Errorf("returned %d issues, want %d", len(got), forge.ResultPageLimit)
			}
			if lim := (*calls)[0].Params["limit"]; lim != float64(forge.ResultPageLimit) {
				t.Errorf("limit = %v, want %d", lim, forge.ResultPageLimit)
			}
		})
	}
}

func TestTrackerListIssuesCapsAtPageLimit(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.listIssues": descendingIssuesReply(forge.ResultPageLimit + 50)})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	got, err := tr.ListOpenIssues()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != forge.ResultPageLimit {
		t.Fatalf("got %d issues, want the page cap %d", len(got), forge.ResultPageLimit)
	}
	if got[0].Number != "1" || got[len(got)-1].Number != strconv.Itoa(forge.ResultPageLimit) {
		t.Errorf("kept %s..%s, want the lowest numbers 1..%d", got[0].Number, got[len(got)-1].Number, forge.ResultPageLimit)
	}
}

func TestTrackerReadsAnswerPaginationAndLabels(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, Lifecycle{Labels: forge.DispatchLabels{Dispatchable: "other"}}, testTarget, nil)

	fp, ok := forge.As[forge.FullyPaginated](tr)
	if !ok || fp.WalksAllPages() {
		t.Errorf("FullyPaginated = %v, %v; want the reads layer's WalksAllPages false", fp, ok)
	}
	lt, ok := forge.As[forge.LabeledTracker](tr)
	if !ok || lt.StateLabels().Dispatchable != "other" {
		t.Errorf("LabeledTracker = %v, %v; want the labels the Connector reads resolve through", lt, ok)
	}
}

func TestTrackerCommentsCapabilityServesFromConnectorAndDropsMinimized(t *testing.T) {
	call, calls := stubGuest(t, map[string]string{
		"tracker.issue": `{"number":"4","title":"t","body":"body","state":"open"}`,
		"tracker.comments": `{"comments":[
		{"author":"a","createdAt":"2026-01-01T00:00:00Z","body":"keep","association":"MEMBER"},
		{"author":"b","createdAt":"2026-01-02T00:00:00Z","body":"hidden","minimized":true,"minimizedReason":"spam","association":"NONE"}]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapComments})

	cl, ok := forge.As[forge.CommentLister](tr)
	if !ok {
		t.Fatal("no CommentLister")
	}
	got, err := cl.Comments("4")
	if err != nil {
		t.Fatal(err)
	}
	want := []forge.Comment{
		{Author: "a", CreatedAt: "2026-01-01T00:00:00Z", Body: "keep", Association: "MEMBER"},
		{Author: "b", CreatedAt: "2026-01-02T00:00:00Z", Body: "hidden", Minimized: true, MinimizedReason: "spam", Association: "NONE"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("comments = %+v, want %+v", got, want)
	}
	if (*calls)[0].Method != "tracker.comments" {
		t.Errorf("first guest call = %v, want tracker.comments", (*calls)[0].Method)
	}

	var warn strings.Builder
	text, err := forge.IssueText(tr, "4", &warn)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(text, "keep") || strings.Contains(text, "hidden") || !strings.Contains(warn.String(), "spam") {
		t.Errorf("IssueText = %q, warn = %q; want the minimized comment dropped", text, warn.String())
	}
}

func TestTrackerNativeDepsFollowsCapability(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.nativeDeps": `{"ids":["3","5","3"]}`})

	without := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, ok := forge.As[forge.NativeDepsReader](without); ok {
		t.Error("NativeDepsReader present without the capability")
	}

	with := mustTracker(t, call, testLifecycle, testTarget, []string{CapNativeDeps})
	r, ok := forge.As[forge.NativeDepsReader](with)
	if !ok {
		t.Fatal("tracker with the capability lacks NativeDepsReader")
	}
	ids, err := r.NativeDepsOf("9")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids, []string{"3", "5"}) {
		t.Errorf("ids = %v, want the Connector's, deduped in order", ids)
	}
}

var blocksReplies = map[string]string{"tracker.blocks": `{"ids":["3","5","3"]}`}

func TestTrackerBlocksFollowsCapability(t *testing.T) {
	call, calls := stubGuest(t, blocksReplies)

	without := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, ok := forge.As[forge.BlockersLister](without); ok {
		t.Error("BlockersLister present without the capability")
	}

	with := mustTracker(t, call, testLifecycle, testTarget, []string{CapBlocks})
	r, ok := forge.As[forge.BlockersLister](with)
	if !ok {
		t.Fatal("tracker with the capability lacks BlockersLister")
	}
	deps, err := r.BlocksOf("9")
	if err != nil {
		t.Fatal(err)
	}
	if want := forge.WithSource([]string{"3", "5"}, forge.DepSourceNative); !reflect.DeepEqual(deps, want) {
		t.Errorf("deps = %v, want %v (the Connector's, deduped in order, native-sourced)", deps, want)
	}
	if (*calls)[0].Method != "tracker.blocks" {
		t.Errorf("method = %q, want tracker.blocks", (*calls)[0].Method)
	}
	schematest.RequireConforms(t, *calls, blocksReplies)
}

func TestBlocksRefusesIDsOutsideGrammar(t *testing.T) {
	for _, bad := range []string{"abc", "0", "007", "ENG-3", ""} {
		call, _ := stubGuest(t, map[string]string{"tracker.blocks": `{"ids":["3",` + strconv.Quote(bad) + `]}`})
		tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapBlocks})
		r, ok := forge.As[forge.BlockersLister](tr)
		if !ok {
			t.Fatal("tracker with the capability lacks BlockersLister")
		}
		if deps, err := r.BlocksOf("9"); !errors.Is(err, ErrAnswer) {
			t.Errorf("id %q: deps = %v, err = %v; want ErrAnswer", bad, deps, err)
		}
	}
	call, _ := stubGuest(t, map[string]string{"tracker.blocks": `{"ids":["ENG-3","OPS-4"]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapBlocks, CapProjectKeyIDs})
	r, _ := forge.As[forge.BlockersLister](tr)
	if deps, err := r.BlocksOf("ENG-1"); err != nil || len(deps) != 2 {
		t.Errorf("projectKey: deps = %v, err = %v; want 2 ids", deps, err)
	}
}

func TestNativeDepsRefusesBadIDs(t *testing.T) {
	for _, bad := range []string{"abc", "0", "-3", "1/../x", "007", "", "o/r#abc", "o/r#0", "../x#1", "o#1", "o/r#1#2", "o//r#1"} {
		call, _ := stubGuest(t, map[string]string{"tracker.nativeDeps": `{"ids":["3",` + strconv.Quote(bad) + `]}`})
		tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapNativeDeps})
		r, ok := forge.As[forge.NativeDepsReader](tr)
		if !ok {
			t.Fatal("tracker with the capability lacks NativeDepsReader")
		}
		if ids, err := r.NativeDepsOf("9"); !errors.Is(err, ErrAnswer) {
			t.Errorf("id %q: ids = %v, err = %v; want ErrAnswer", bad, ids, err)
		}
	}
}

// A native dependency into another repository arrives as owner/repo#id and
// stays qualified for the waves to resolve; a blocks answer, whose dependents
// this instance cannot dispatch, drops it with a warning.
func TestNativeDepsKeepsForeignRefsQualifiedAndBlocksDropsThem(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{
		"tracker.nativeDeps": `{"ids":["3","other/repo#4","a/b/c#5","other/repo#4"]}`,
		"tracker.blocks":     `{"ids":["3","other/repo#4"]}`,
	})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapNativeDeps, CapBlocks})
	nr, ok := forge.As[forge.NativeDepsReader](tr)
	if !ok {
		t.Fatal("tracker with the capability lacks NativeDepsReader")
	}
	ids, err := nr.NativeDepsOf("9")
	if want := []string{"3", "other/repo#4", "a/b/c#5"}; err != nil || !reflect.DeepEqual(ids, want) {
		t.Fatalf("ids = %v, err = %v; want %v, nil", ids, err, want)
	}
	if host, repo, num, ok := forge.ForeignRef(ids[1]); !ok || host != "" || repo != "other/repo" || num != "4" {
		t.Errorf("ForeignRef(%q) = %q, %q, %q, %v; want \"\", other/repo, 4, true", ids[1], host, repo, num, ok)
	}
	br, ok := forge.As[forge.BlockersLister](tr)
	if !ok {
		t.Fatal("tracker with the capability lacks BlockersLister")
	}
	var deps []forge.Dependency
	out := captureStderr(t, func() { deps, err = br.BlocksOf("9") })
	if err != nil || len(deps) != 1 || deps[0].ID != "3" {
		t.Fatalf("deps = %v, err = %v; want only 3", deps, err)
	}
	if want := "issue 9: skipping cross-repo issue ref other/repo#4"; !strings.Contains(out, want) {
		t.Errorf("stderr = %q, want it to contain %q", out, want)
	}
}

// A Connector that qualifies a ref into the Target repo itself, in any case,
// loses no blocker: the host reads it as its local id, deduplicated.
func TestNativeDepsKeepsQualifiedRefsToTargetRepo(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.nativeDeps": `{"ids":["3","O/R#3","o/r#4"]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapNativeDeps})
	r, ok := forge.As[forge.NativeDepsReader](tr)
	if !ok {
		t.Fatal("tracker with the capability lacks NativeDepsReader")
	}
	ids, err := r.NativeDepsOf("9")
	if err != nil || !reflect.DeepEqual(ids, []string{"3", "4"}) {
		t.Fatalf("ids = %v, err = %v; want [3 4], nil", ids, err)
	}
}

func TestProjectKeyIDsRoundTrip(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"ENG-12","title":"t","state":"open"}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapProjectKeyIDs})
	got, err := tr.Issue("ENG-12")
	if err != nil {
		t.Fatal(err)
	}
	if got.Number != "ENG-12" {
		t.Errorf("number = %q, want ENG-12", got.Number)
	}
}

func TestProjectKeyIDsRefuseOutsideGrammar(t *testing.T) {
	for _, bad := range []string{"eng-12", "ENG-012", "ENG-0", "ENG12", "12", "ENG-12/../x", ""} {
		body := `{"number":` + strconv.Quote(bad) + `,"state":"open"}`
		call, _ := stubGuest(t, map[string]string{
			"tracker.issue":      body,
			"tracker.listIssues": `{"issues":[` + body + `]}`,
		})
		tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapProjectKeyIDs})
		if _, err := tr.Issue(bad); !errors.Is(err, ErrAnswer) {
			t.Errorf("Issue(%q) err = %v, want ErrAnswer", bad, err)
		}
		if _, err := tr.ListOpenIssues(); !errors.Is(err, ErrAnswer) {
			t.Errorf("list with %q err = %v, want ErrAnswer", bad, err)
		}
	}
}

func TestDecimalConnectorRefusesProjectKey(t *testing.T) {
	body := `{"number":"ENG-12","state":"open"}`
	call, _ := stubGuest(t, map[string]string{"tracker.issue": body, "tracker.listIssues": `{"issues":[` + body + `]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, err := tr.Issue("ENG-12"); !errors.Is(err, ErrAnswer) {
		t.Errorf("Issue err = %v, want ErrAnswer", err)
	}
	if _, err := tr.ListOpenIssues(); !errors.Is(err, ErrAnswer) {
		t.Errorf("list err = %v, want ErrAnswer", err)
	}
}

func TestProjectKeyNativeDepsFollowGrammar(t *testing.T) {
	deps := func(caps []string, ids string) ([]string, error) {
		call, _ := stubGuest(t, map[string]string{"tracker.nativeDeps": `{"ids":` + ids + `}`})
		tr := mustTracker(t, call, testLifecycle, testTarget, append([]string{CapNativeDeps}, caps...))
		r, ok := forge.As[forge.NativeDepsReader](tr)
		if !ok {
			t.Fatal("no NativeDepsReader")
		}
		return r.NativeDepsOf("ENG-1")
	}
	got, err := deps([]string{CapProjectKeyIDs}, `["ENG-3","OPS-4","ENG-3"]`)
	if err != nil || !reflect.DeepEqual(got, []string{"ENG-3", "OPS-4"}) {
		t.Errorf("ids = %v, err = %v; want ENG-3, OPS-4", got, err)
	}
	for _, bad := range []string{`["ENG-3","3"]`, `["eng-3"]`, `["ENG-03"]`} {
		if ids, err := deps([]string{CapProjectKeyIDs}, bad); !errors.Is(err, ErrAnswer) {
			t.Errorf("projectKey %s: ids = %v, err = %v; want ErrAnswer", bad, ids, err)
		}
	}
	if ids, err := deps(nil, `["ENG-3"]`); !errors.Is(err, ErrAnswer) {
		t.Errorf("decimal: ids = %v, err = %v; want ErrAnswer", ids, err)
	}
}

func TestProjectKeyListSortsByPrefixThenNumber(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.listIssues": `{"issues":[
		{"number":"ENG-10","state":"open"},
		{"number":"ENG-9","state":"open"},
		{"number":"ABC-3","state":"open"}]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapProjectKeyIDs})
	got, err := tr.ListOpenIssues()
	if err != nil {
		t.Fatal(err)
	}
	var nums []string
	for _, i := range got {
		nums = append(nums, i.Number)
	}
	if want := []string{"ABC-3", "ENG-9", "ENG-10"}; !reflect.DeepEqual(nums, want) {
		t.Errorf("order = %v, want %v", nums, want)
	}
}

func TestTrackerRestoresDedupMarkerAsNativeDoes(t *testing.T) {
	marker := dedupmarker.Build([]string{"a", "b"})
	for name, body := range map[string]string{"with body": "prose", "empty body": ""} {
		call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"4","state":"open","body":` +
			strconv.Quote(body) + `,"dedupMarker":` + strconv.Quote(marker) + `}`})
		tr := mustTracker(t, call, testLifecycle, testTarget, nil)
		got, err := tr.Issue("4")
		if err != nil {
			t.Fatal(err)
		}
		if want := dedupmarker.Append(body, marker); got.Body != want {
			t.Errorf("%s: body = %q, want %q", name, got.Body, want)
		}
	}
	call, _ := stubGuest(t, map[string]string{"tracker.issue": `{"number":"4","state":"open","body":"prose"}`})
	got, err := mustTracker(t, call, testLifecycle, testTarget, nil).Issue("4")
	if err != nil || got.Body != "prose" {
		t.Errorf("no marker: body = %q, err = %v; want body untouched", got.Body, err)
	}
}

func TestTrackerListedBodyDepsReadIssueOnlyWhenBodyOmitted(t *testing.T) {
	const blocked = "## Blocked by\n\n- #7\n"
	marker := dedupmarker.Build([]string{"a"})
	for name, tc := range map[string]struct {
		listBody   string
		wantBody   string
		reReadFail bool
	}{
		"omitted body reads the issue": {"", "", false},
		"listed body is not re-read":   {blocked, dedupmarker.Append(blocked, marker), true},
	} {
		for lname, list := range map[string]func(forge.IssueTracker) ([]forge.Issue, error){
			"ListIssues":     func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListIssues(forge.Dispatchable) },
			"ListOpenIssues": func(tr forge.IssueTracker) ([]forge.Issue, error) { return tr.ListOpenIssues() },
			"ListDispatchablePage": func(tr forge.IssueTracker) ([]forge.Issue, error) {
				pager, ok := forge.As[forge.DispatchablePageLister](tr)
				if !ok {
					return nil, errors.New("layered tracker does not expose DispatchablePageLister")
				}
				return pager.ListDispatchablePage()
			},
		} {
			t.Run(name+"/"+lname, func(t *testing.T) {
				var issueErrs map[string][]error
				if tc.reReadFail {
					issueErrs = map[string][]error{"tracker.issue": {errors.New("must not re-read")}}
				}
				call, _ := stubGuestErrs(t, map[string]string{
					"tracker.listIssues": `{"issues":[{"number":"4","state":"open","body":` + strconv.Quote(tc.listBody) +
						`,"dedupMarker":` + strconv.Quote(marker) + `}]}`,
					"tracker.issue": `{"number":"4","state":"open","body":` + strconv.Quote(blocked) + `}`,
				}, issueErrs)
				tr := mustTracker(t, call, testLifecycle, testTarget, nil)
				got, err := list(tr)
				if err != nil || len(got) != 1 {
					t.Fatalf("got %v, err %v", got, err)
				}
				if got[0].Body != tc.wantBody {
					t.Errorf("body = %q, want %q", got[0].Body, tc.wantBody)
				}
				deps, err := forge.DepsOfListed(tr, "4", got[0].Body)
				if err != nil || len(deps) != 1 || deps[0].ID != "7" {
					t.Errorf("deps = %v, err %v; want blocker #7", deps, err)
				}
			})
		}
	}
}

func TestTrackerClosedFields(t *testing.T) {
	read := func(body string) forge.Issue {
		t.Helper()
		call, _ := stubGuest(t, map[string]string{"tracker.issue": body})
		got, err := mustTracker(t, call, testLifecycle, testTarget, nil).Issue("4")
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	closed := read(`{"number":"4","state":"closed","closedAt":"2026-03-04T05:06:07Z","closedNotPlanned":true}`)
	if want := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC); !closed.ClosedAt.Equal(want) || !closed.ClosedNotPlanned {
		t.Errorf("closed = %+v, want ClosedAt %v and not planned", closed, want)
	}
	open := read(`{"number":"4","state":"open","closedAt":"2026-03-04T05:06:07Z","closedNotPlanned":true}`)
	if !open.ClosedAt.IsZero() || open.ClosedNotPlanned {
		t.Errorf("open = %+v, want closed fields ignored", open)
	}
	bad := read(`{"number":"4","state":"closed","closedAt":"yesterday","closedNotPlanned":true}`)
	if !bad.ClosedAt.IsZero() || !bad.ClosedNotPlanned {
		t.Errorf("malformed date = %+v, want zero ClosedAt and no error", bad)
	}
}

func TestTrackerRestoresResearchMarkerOnlyWhenFlagged(t *testing.T) {
	call, _ := stubGuest(t, map[string]string{"tracker.comments": `{"comments":[
		{"author":"bot","createdAt":"2024-01-02T03:04:05Z","body":"verdict","researchMarker":true},
		{"author":"human","createdAt":"2024-01-02T03:04:06Z","body":"verdict"}]}`})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapComments})
	cl, ok := forge.As[forge.CommentLister](tr)
	if !ok {
		t.Fatal("no CommentLister")
	}
	got, err := cl.Comments("4")
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Body != forge.ResearchMarker+"\nverdict" || got[1].Body != "verdict" {
		t.Errorf("comments = %+v, want the marker only on the flagged one", got)
	}
}

func TestUnadvertisedCoreMethodFailsAsProtocolUnsupported(t *testing.T) {
	for _, tc := range []struct {
		name string
		caps []string
		want []string
		call func(forge.IssueTracker) error
	}{
		{"TransitionState", nil, []string{CapTransition, CapEditLabels}, func(tr forge.IssueTracker) error {
			return tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
		}},
		{"TransitionState without editLabels", []string{CapTransition}, []string{CapTransition, CapEditLabels}, func(tr forge.IssueTracker) error {
			return tr.TransitionState("7", forge.Dispatchable, forge.InProgress)
		}},
		{"CompleteVerdict", []string{CapEditLabels}, []string{CapTransition, CapEditLabels}, func(tr forge.IssueTracker) error {
			return tr.CompleteVerdict("7", "recommend")
		}},
		{"Comment", nil, []string{CapComment}, func(tr forge.IssueTracker) error { return tr.Comment("7", "hi") }},
		{"Probe", nil, []string{CapProbe}, func(tr forge.IssueTracker) error { _, err := tr.Probe(); return err }},
		{"ListLabels", nil, []string{CapLabels}, func(tr forge.IssueTracker) error { _, err := tr.ListLabels(); return err }},
		{"CreateLabel", nil, []string{CapLabels}, func(tr forge.IssueTracker) error { return tr.CreateLabel("x", "d", "ff0000") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			call, calls := stubGuest(t, nil)
			err := tc.call(mustTracker(t, call, testLifecycle, testTarget, tc.caps))
			if !errors.Is(err, connectorhost.ErrProtocolUnsupported) {
				t.Fatalf("err = %v, want ErrProtocolUnsupported", err)
			}
			for _, c := range tc.want {
				if !strings.Contains(err.Error(), strconv.Quote(c)) {
					t.Errorf("err = %v, want it to name %q", err, c)
				}
			}
			if len(*calls) != 0 {
				t.Errorf("guest calls = %v, want none", *calls)
			}
		})
	}
}

func TestUnadvertisedOptionalCapabilitiesAreAbsent(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapTransition})
	present := map[string]bool{
		"CommentLister":        hasCap[forge.CommentLister](tr),
		"NativeDepsReader":     hasCap[forge.NativeDepsReader](tr),
		"BlockersLister":       hasCap[forge.BlockersLister](tr),
		"LabeledBacklogLister": hasCap[forge.LabeledBacklogLister](tr),
		"IssueSearcher":        hasCap[forge.IssueSearcher](tr),
		"IssueLabeler":         hasCap[forge.IssueLabeler](tr),
		"IssueUnlabeler":       hasCap[forge.IssueUnlabeler](tr),
		"HostPostedIssueFiler": hasCap[forge.HostPostedIssueFiler](tr),
		"MergeCloser":          hasCap[forge.MergeCloser](tr),
	}
	for name, ok := range present {
		if ok {
			t.Errorf("%s present for a Connector that does not advertise it", name)
		}
	}
}

func hasCap[T any](tr forge.IssueTracker) bool {
	_, ok := forge.As[T](tr)
	return ok
}

func TestTrackerNamesItsTargetRepoThroughTheLayers(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	rn, ok := forge.As[forge.TargetRepoNamer](tr)
	if !ok || rn.TargetRepo() != testTarget.Repo {
		t.Errorf("TargetRepoNamer = %v, %v; want the Target repo %q", rn, ok, testTarget.Repo)
	}
}

func TestTrackerNamesItsAPIHostThroughTheLayers(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)

	hn, ok := forge.As[forge.TrackerHostNamer](tr)
	if !ok || hn.TrackerHost() != "api.example" {
		t.Errorf("TrackerHostNamer = %v, %v; want the API host api.example", hn, ok)
	}
}

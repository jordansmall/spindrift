package forge

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

// TestParseRoute_Corpus runs the case file shared with
// nix/checks/issue-route.nix, so ParseRoute and lib/issue-route.nix's pairs
// agree on every row. A nil Route and an empty want are the same empty route.
func TestParseRoute_Corpus(t *testing.T) {
	data, err := os.ReadFile("testdata/issue-route-cases.json")
	if err != nil {
		t.Fatalf("read corpus: %v", err)
	}
	var rows []struct {
		Name  string `json:"name"`
		Input string `json:"input"`
		Want  []struct {
			Kind  string `json:"kind"`
			Value string `json:"value"`
		} `json:"want"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(data, &rows); err != nil {
		t.Fatalf("decode corpus: %v", err)
	}
	if len(rows) == 0 {
		t.Fatal("corpus is empty")
	}

	for _, c := range rows {
		t.Run(c.Name, func(t *testing.T) {
			got, err := ParseRoute(c.Input)
			if c.Error != "" {
				if err == nil {
					t.Fatalf("ParseRoute(%q) err = nil, want an error containing %q", c.Input, c.Error)
				}
				if !strings.Contains(err.Error(), c.Error) {
					t.Fatalf("ParseRoute(%q) err = %q, want it to contain %q", c.Input, err.Error(), c.Error)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseRoute(%q) err = %v, want nil", c.Input, err)
			}
			want := Route{}
			for _, w := range c.Want {
				want = append(want, RouteSelector{Kind: w.Kind, Value: w.Value})
			}
			if len(got) == 0 && len(want) == 0 {
				return
			}
			if !reflect.DeepEqual(got, want) {
				t.Fatalf("ParseRoute(%q) = %v, want %v", c.Input, got, want)
			}
		})
	}
}

func TestRoute_LabelsMatchStamp(t *testing.T) {
	r := Route{{"label", "a"}, {"team", "x"}, {"label", "b"}}
	if got := r.Labels(); !reflect.DeepEqual(got, []string{"a", "b"}) {
		t.Errorf("Labels() = %v, want [a b]", got)
	}
	lr := Route{{"label", "a"}, {"label", "b"}}
	if !lr.MatchesLabels([]string{"b", "a", "z"}) || lr.MatchesLabels([]string{"a"}) {
		t.Error("MatchesLabels must require every label selector")
	}
	if !Route(nil).MatchesLabels(nil) {
		t.Error("nil route must match everything")
	}
	in := []string{"a", "z"}
	if got := r.StampLabels(in); !reflect.DeepEqual(got, []string{"a", "z", "b"}) {
		t.Errorf("StampLabels = %v, want [a z b]", got)
	}
	if !reflect.DeepEqual(in, []string{"a", "z"}) {
		t.Errorf("StampLabels mutated its input: %v", in)
	}
	if got := Route(nil).StampLabels(in); !reflect.DeepEqual(got, in) {
		t.Errorf("nil route StampLabels = %v, want unchanged", got)
	}
}

// PostIssue is the Fake's host-posted issue filer, which the tracker contract
// does not run: a route stamps its labels onto the filed issue.
func TestFake_Route_StampsPostIssue(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready"})
	if _, err := f.AsIssueFiler().(HostPostedIssueFiler).PostIssue("t", "b", []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if got := f.PostIssueCalls[0].Labels; !reflect.DeepEqual(got, []string{"x"}) {
		t.Errorf("unset route PostIssue labels = %v, want [x]", got)
	}

	f.Route = Route{{"label", "orders"}}
	if _, err := f.AsIssueFiler().(HostPostedIssueFiler).PostIssue("t2", "b", []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if got := f.PostIssueCalls[1].Labels; !reflect.DeepEqual(got, []string{"x", "orders"}) {
		t.Errorf("routed PostIssue labels = %v, want [x orders]", got)
	}
}

// The route check is a read of the Fake's labels, not an Issue call, so a
// script counting Issue calls does not see it.
func TestFake_MatchesRoute_RecordsNoIssueCall(t *testing.T) {
	f := NewFake(DispatchLabels{Dispatchable: "ready"})
	f.SetIssue(Issue{Number: "1", Labels: []string{"ready", "orders"}})
	f.Route = Route{{RouteKindLabel, "orders"}}
	rm, ok := As[RouteMatcher](f)
	if !ok {
		t.Fatal("the fake tracker is not a RouteMatcher")
	}
	if _, err := rm.MatchesRoute("1"); err != nil {
		t.Fatal(err)
	}
	if len(f.IssueCalls) != 0 {
		t.Errorf("MatchesRoute recorded %d Issue calls, want none", len(f.IssueCalls))
	}
}

func TestRouteCheckKinds(t *testing.T) {
	r := Route{{"label", "a"}}
	if err := r.CheckKinds("local", []string{"label"}); err != nil {
		t.Errorf("declared kind: CheckKinds = %v, want nil", err)
	}
	if err := Route(nil).CheckKinds("github", nil); err != nil {
		t.Errorf("nil route: CheckKinds = %v, want nil", err)
	}
	err := r.CheckKinds("github", nil)
	if err == nil || !strings.Contains(err.Error(), `"label"`) || !strings.Contains(err.Error(), "ISSUE_TRACKER=github") {
		t.Errorf("undeclared kind: CheckKinds = %v, want an error naming the kind and tracker", err)
	}
}

func TestRoute_MatchesLabelsFailsClosedOnOtherKinds(t *testing.T) {
	r := Route{{"label", "a"}, {"team", "x"}}
	if r.MatchesLabels([]string{"a", "x"}) {
		t.Error("a selector kind MatchesLabels cannot evaluate must not match")
	}
}

func TestResolveRoute(t *testing.T) {
	got, err := ResolveRoute("label=a", "local", []string{"label"})
	if err != nil || !reflect.DeepEqual(got, Route{{"label", "a"}}) {
		t.Errorf("ResolveRoute ok = %v, %v", got, err)
	}
	if got, err := ResolveRoute("", "github", nil); err != nil || got != nil {
		t.Errorf("ResolveRoute(unset) = %v, %v, want nil, nil", got, err)
	}
	for name, tt := range map[string]struct {
		raw   string
		kinds []string
		want  string
	}{
		"malformed":  {"orders", []string{"label"}, "ISSUE_ROUTE: issue route"},
		"undeclared": {"team=x", []string{"label"}, "ISSUE_ROUTE: route kind \"team\""},
		"no kinds":   {"label=a", nil, "ISSUE_ROUTE: route kind \"label\""},
	} {
		if _, err := ResolveRoute(tt.raw, "t", tt.kinds); err == nil || !strings.HasPrefix(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want prefix %q", name, err, tt.want)
		}
	}
}

// A selector kind a label tracker cannot evaluate fails closed, like local.
func TestFake_Route_FailsClosedOnUnhandledKind(t *testing.T) {
	fc := NewFake(DispatchLabels{Dispatchable: "ready"})
	fc.Route = Route{{"team", "x"}}
	fc.SetIssue(Issue{Number: "1", Labels: []string{"ready", "x"}})
	issues, err := fc.ListIssues(Dispatchable)
	if err != nil || len(issues) != 0 {
		t.Errorf("ListIssues = %v, %v; want empty, nil", issues, err)
	}
}

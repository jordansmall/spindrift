package connectortracker

import (
	"errors"
	"slices"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

func subIssuesOf(t *testing.T, reply string) (forge.SubIssues, error) {
	t.Helper()
	call, _ := stubGuest(t, map[string]string{"tracker.subIssues": reply})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapSubIssues})
	r, ok := forge.As[forge.SubIssueReader](tr)
	if !ok {
		t.Fatal("tracker with the capability lacks SubIssueReader")
	}
	return r.SubIssuesOf("4")
}

func TestSubIssuesFollowsCapability(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, ok := forge.As[forge.SubIssueReader](tr); ok {
		t.Error("SubIssueReader present without the capability")
	}
}

func TestSubIssuesQualifiedNumbers(t *testing.T) {
	got, err := subIssuesOf(t, `{"parent":{"number":"o/other#2","title":"epic","state":"open","labels":[]},
		"siblings":[{"number":"o/other#9","title":"s","state":"open","labels":[]},
		{"number":"O/R#3","title":"s","state":"closed","labels":[]},
		{"number":"5","title":"s","state":"open","labels":[]}]}`)
	if err != nil {
		t.Fatal(err)
	}
	if got.Parent == nil || got.Parent.Number != "o/other#2" {
		t.Errorf("Parent = %+v, want o/other#2 kept qualified", got.Parent)
	}
	var nums []string
	for _, s := range got.Siblings {
		nums = append(nums, s.Number)
	}
	if want := []string{"o/other#9", "3", "5"}; !slices.Equal(nums, want) {
		t.Errorf("sibling numbers = %v, want %v", nums, want)
	}
}

func TestSubIssuesRefuseHostileRecords(t *testing.T) {
	for name, reply := range map[string]string{
		"foreign parent number":   `{"parent":{"number":"o/other#x","title":"t","state":"open","labels":[]},"siblings":[]}`,
		"empty repo":              `{"siblings":[{"number":"#3","title":"t","state":"open","labels":[]}]}`,
		"siblings without parent": `{"siblings":[{"number":"3","title":"t","state":"open","labels":[]}]}`,
		"sibling is the subject": `{"parent":{"number":"1","title":"t","state":"open","labels":[]},
			"siblings":[{"number":"4","title":"t","state":"open","labels":[]}]}`,
		"sibling is the subject, qualified": `{"parent":{"number":"1","title":"t","state":"open","labels":[]},
			"siblings":[{"number":"O/R#4","title":"t","state":"open","labels":[]}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := subIssuesOf(t, reply)
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("SubIssuesOf = %+v, %v; want ErrAnswer", got, err)
			}
		})
	}
}

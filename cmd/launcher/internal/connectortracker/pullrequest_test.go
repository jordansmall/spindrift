package connectortracker

import (
	"errors"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

func pullRequestStateOf(t *testing.T, reply string) (forge.PRState, error) {
	t.Helper()
	call, _ := stubGuest(t, map[string]string{"tracker.pullRequest": reply})
	tr := mustTracker(t, call, testLifecycle, testTarget, []string{CapPullRequest})
	r, ok := forge.As[forge.PullRequestReader](tr)
	if !ok {
		t.Fatal("tracker with the capability lacks PullRequestReader")
	}
	return r.PullRequestState("4")
}

func TestPullRequestFollowsCapability(t *testing.T) {
	call, _ := stubGuest(t, nil)
	tr := mustTracker(t, call, testLifecycle, testTarget, nil)
	if _, ok := forge.As[forge.PullRequestReader](tr); ok {
		t.Error("PullRequestReader present without the capability")
	}
}

func TestPullRequestMapsWireStates(t *testing.T) {
	for wire, want := range map[string]forge.PRState{
		"open":   forge.PROpen,
		"closed": forge.PRClosed,
		"merged": forge.PRMerged,
	} {
		got, err := pullRequestStateOf(t, `{"state":"`+wire+`"}`)
		if err != nil || got != want {
			t.Errorf("state %q = %q, %v; want %q", wire, got, err, want)
		}
	}
}

func TestPullRequestRefusesOtherStates(t *testing.T) {
	for name, reply := range map[string]string{
		"unknown":    `{"state":"draft"}`,
		"upper case": `{"state":"MERGED"}`,
		"empty":      `{"state":""}`,
		"absent":     `{}`,
	} {
		t.Run(name, func(t *testing.T) {
			got, err := pullRequestStateOf(t, reply)
			if !errors.Is(err, ErrAnswer) {
				t.Errorf("PullRequestState = %q, %v; want ErrAnswer", got, err)
			}
		})
	}
}

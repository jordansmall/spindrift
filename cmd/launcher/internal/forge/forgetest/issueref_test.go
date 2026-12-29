package forgetest

import (
	"runtime"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

// refRecorder counts failures; Fatal and Fatalf exit the goroutine like
// FailNow, so run assertIssueRef in its own goroutine. assertIssueRef may call
// only Helper, Errorf, Fatal and Fatalf: any other TB method hits the nil
// embedded TB.
type refRecorder struct {
	testing.TB
	failures int
}

func (r *refRecorder) Helper()               {}
func (r *refRecorder) Errorf(string, ...any) { r.failures++ }
func (r *refRecorder) Fatal(...any)          { r.failures++; runtime.Goexit() }
func (r *refRecorder) Fatalf(string, ...any) { r.failures++; runtime.Goexit() }

func TestAssertIssueRef(t *testing.T) {
	cases := []struct {
		name     string
		ref      forge.IssueRef
		wantFail bool
	}{
		{"github", forge.IssueRef{URL: "https://github.com/o/r/issues/5", ID: "5"}, false},
		{"jira key", forge.IssueRef{URL: "https://x.atlassian.net/browse/ABC-12", ID: "ABC-12"}, false},
		{"local", forge.IssueRef{URL: "local:my-slug"}, false},
		{"local with id", forge.IssueRef{URL: "local:my-slug", ID: "my-slug"}, true},
		{"local without slug", forge.IssueRef{URL: "local:"}, true},
		{"http without id", forge.IssueRef{URL: "http://forge/o/r/issues/5"}, true},
		{"hosted dot id", forge.IssueRef{URL: "https://forge", ID: "."}, true},
		{"hosted dot-dot id", forge.IssueRef{URL: "https://forge/o/r/issues/..", ID: ".."}, true},
		{"hosted trailing slash", forge.IssueRef{URL: "https://forge/o/r/issues/", ID: "issues"}, true},
		{"hosted multi-segment id", forge.IssueRef{URL: "https://forge/o/r/issues/5", ID: "issues/5"}, true},
		{"hosted empty id", forge.IssueRef{URL: "https://forge/o/r/issues/5"}, true},
		{"empty url", forge.IssueRef{}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := &refRecorder{}
			done := make(chan struct{})
			go func() {
				defer close(done)
				assertIssueRef(r, tc.ref)
			}()
			<-done
			if (r.failures > 0) != tc.wantFail {
				t.Errorf("assertIssueRef(%+v) failed = %v, want %v", tc.ref, r.failures > 0, tc.wantFail)
			}
		})
	}
}

package connectorwire_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/connectorforge"
	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/connectortracker"
	"spindrift.dev/launcher/internal/connectorwire"
	"spindrift.dev/launcher/internal/forge"
	"spindrift.dev/launcher/internal/retry"
)

type noAudit struct{}

func (noAudit) AuditRefusal(string, error) error { return nil }

// TestAdaptersTreatWireCommentsAlike feeds one wire comment through the
// tracker's Comments and the forge's PRReview, each over its real constructor,
// and requires the same outcome: the types agreeing (TestCommentPathsAgree)
// does not stop an adapter from mapping or checking comments by hand again.
func TestAdaptersTreatWireCommentsAlike(t *testing.T) {
	t.Parallel()
	const prURL = "https://github.com/o/r/pull/7"
	for _, tc := range connectorwire.CommentCases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()
			answer := func(replies map[string]string) func(context.Context, string, any, any) error {
				return func(_ context.Context, method string, _, result any) error {
					raw, ok := replies[method]
					if !ok {
						t.Errorf("unexpected guest call %q", method)
					}
					return json.Unmarshal([]byte(raw), result)
				}
			}

			tconn := &connectorhost.Connector{Capabilities: []string{"tracker", connectortracker.CapComments}}
			tr, err := connectortracker.NewCalling(tconn, answer(map[string]string{
				"tracker.comments": `{"comments":[` + tc.JSON + `]}`,
			}), connectortracker.Lifecycle{
				Labels:   forge.DispatchLabels{Dispatchable: "ready-for-agent"},
				IssueURL: "https://tracker.example/{repo}/issues/{n}",
			}, connectortracker.Target{API: "https://api.example", Repo: "o/r"}, retry.Clock{})
			if err != nil {
				t.Fatal(err)
			}
			cl, ok := forge.As[forge.CommentLister](tr)
			if !ok {
				t.Fatal("no CommentLister")
			}
			tgot, terr := cl.Comments("4")

			fconn := &connectorhost.Connector{Capabilities: []string{"forge", "forge.reviewThreads"}}
			f, err := connectorforge.NewReaderCalling(fconn, answer(map[string]string{
				"forge.reviewThreads": `{"threads":[{"id":"T1","path":"a.go","comments":[` + tc.JSON + `]}],"reviews":[]}`,
			}), noAudit{}, connectorforge.Target{API: "https://api.example", Repo: "o/r"}, "github.com")
			if err != nil {
				t.Fatal(err)
			}
			pr := forge.ResolveCodeForge(f).PRReviewReader
			if pr == nil {
				t.Fatal("no PRReviewReader")
			}
			rv, ferr := pr.PRReview(prURL)

			if tc.WantErr != "" {
				for path, err := range map[string]error{"Comments": terr, "PRReview": ferr} {
					if err == nil || !strings.Contains(err.Error(), tc.WantErr) {
						t.Errorf("%s error = %v, want one containing %q", path, err, tc.WantErr)
					}
				}
				return
			}
			if terr != nil || ferr != nil {
				t.Fatalf("Comments error = %v, PRReview error = %v, want none", terr, ferr)
			}
			if len(tgot) != 1 || len(rv.Threads) != 1 || len(rv.Threads[0].Comments) != 1 {
				t.Fatalf("Comments = %+v, PRReview = %+v, want one comment each", tgot, rv)
			}
			if got := tgot[0]; got != tc.Want {
				t.Errorf("Comments = %+v, want %+v", got, tc.Want)
			}
			if got := rv.Threads[0].Comments[0]; got != tc.Want {
				t.Errorf("PRReview comment = %+v, want %+v", got, tc.Want)
			}
		})
	}
}

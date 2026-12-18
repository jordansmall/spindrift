package forge

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"spindrift.dev/sdk/connector"
)

func fakePRs(t *testing.T) PRs {
	t.Helper()
	return PRs{
		Open: func(tg Target, p NewPR) (PR, error) {
			if tg != wantTarget || p != (NewPR{Title: "T", Body: "B", Base: "main", Head: "agent/issue-3", Draft: true}) {
				t.Errorf("Open(%v, %+v)", tg, p)
			}
			return PR{Number: "9", URL: "https://forge.example/o/r/pull/9", State: "open", Draft: true,
				Head: "agent/issue-3", HeadSHA: "abc", Mergeable: "MERGEABLE", MergeCommit: "def", CrossRepo: true}, nil
		},
		Behind: func(tg Target, n string) (int, error) {
			if tg != wantTarget || n != "9" {
				t.Errorf("Behind(%v, %q)", tg, n)
			}
			return 4, nil
		},
		Files: func(tg Target, n string) ([]string, error) {
			if tg != wantTarget || n != "9" {
				t.Errorf("Files(%v, %q)", tg, n)
			}
			return []string{"a.go", "b/c.go"}, nil
		},
		SetDraft: func(tg Target, n string, draft bool) error {
			if tg != wantTarget || n != "9" || draft {
				t.Errorf("SetDraft(%v, %q, %v)", tg, n, draft)
			}
			return nil
		},
		Comment: func(tg Target, n, body string) error {
			if tg != wantTarget || n != "9" || body != "hello" {
				t.Errorf("Comment(%v, %q, %q)", tg, n, body)
			}
			return nil
		},
		Merge: func(tg Target, n string) error {
			if tg != wantTarget || n != "9" {
				t.Errorf("Merge(%v, %q)", tg, n)
			}
			return nil
		},
	}
}

func withOptionals(p PRs) PRs {
	p.AutoMergeAllowed = func(Target) (bool, error) { return true, nil }
	p.EnqueueAutoMerge = func(Target, string) error { return nil }
	p.CIRun = func(Target, string) (string, error) { return "https://ci.example/run/1", nil }
	p.ReviewThreads = func(tg Target, n string) ([]ReviewThread, error) {
		if tg != wantTarget || n != "9" {
			return nil, errors.New("wrong target or number")
		}
		return []ReviewThread{{
			ID: "T1", Path: "a.go", Line: 12, OriginalLine: 10, DiffHunk: "@@ -1 +1 @@", Outdated: ptr(true), CommitID: "c0ffee", Resolved: false,
			Comments: []ReviewComment{{Author: "alice", CreatedAt: "2026-01-02T03:04:05Z", Body: "nit", Association: "MEMBER"}},
		}, {
			ID: "T2", Path: "b.go", Line: 3, OriginalLine: 3, Outdated: ptr(false), Comments: []ReviewComment{},
		}, {
			// A nil Outdated and an empty CommitID leave both keys off the wire.
			ID: "T3", Path: "c.go", Line: 4, OriginalLine: 4, Comments: []ReviewComment{},
		}}, nil
	}
	p.Reviews = func(tg Target, n string) ([]Review, error) {
		if tg != wantTarget || n != "9" {
			return nil, errors.New("wrong target or number")
		}
		return []Review{{ID: "R1", Author: "bob", State: "DISMISSED", Body: "stale", Dismissed: true, Minimized: true, MinimizedReason: "SPAM", CommitID: "abc123", SubmittedAt: "2026-01-02T03:04:05Z"}}, nil
	}
	p.RerunFailedCI = func(tg Target, n string) error {
		if tg != wantTarget || n != "9" {
			return errors.New("wrong target or number")
		}
		return nil
	}
	p.ThreadReply = func(tg Target, n, thread, body string) error {
		if tg != wantTarget || n != "9" || thread != "T1" || body != "done" {
			return errors.New("wrong target, number, thread or body")
		}
		return nil
	}
	p.BranchProtected = func(_ Target, branch string) (bool, error) { return branch == "main", nil }
	p.TokenGrant = func(tg Target, prefix string) (Grant, error) {
		if tg != wantTarget {
			return Grant{}, errors.New("wrong target")
		}
		return Grant{Introspectable: prefix == "ghp_", WriteCapable: true, Reason: "why:" + prefix, Scopes: []string{"repo", prefix}}, nil
	}
	p.ServerVersion = func(tg Target) (ServerVersion, error) {
		if tg != wantTarget {
			return ServerVersion{}, errors.New("wrong target")
		}
		return ServerVersion{Version: "15.0.1+gitea-1.22.0", Major: 15}, nil
	}
	p.SecurityAlerts = func(tg Target, kind string) ([]SecurityAlert, error) {
		if tg != wantTarget {
			return nil, errors.New("wrong target")
		}
		if kind == "code" {
			return []SecurityAlert{{
				ID: "3", Kind: "code", Severity: "medium", CreatedAt: "2026-01-04T03:04:05Z", URL: "https://example.test/alerts/3",
				Code: &AlertCode{RuleID: "go/sql-injection", Tool: "CodeQL", Path: "db/q.go", Line: 42, Message: "tainted query"},
			}}, nil
		}
		if kind != "dependency" {
			return nil, nil
		}
		return []SecurityAlert{{
			ID: "7", Kind: "dependency", Severity: "high", CreatedAt: "2026-01-02T03:04:05Z", URL: "https://example.test/alerts/7",
			Dependency: &AlertDependency{
				Ecosystem: "npm", Package: "lodash", ManifestPath: "package.json", VulnerableRange: "= 4.17.20", PatchedVersion: "4.17.21",
				AdvisoryID: "GHSA-1", WeaknessIDs: []string{"CWE-1321"}, FixPR: &AlertFixPR{Number: "12", Checks: "passing"},
			},
		}, {
			// No fix: patchedVersion and fixPR stay off the wire.
			ID: "8", Kind: "dependency", Severity: "", CreatedAt: "2026-01-03T03:04:05Z", URL: "https://example.test/alerts/8",
			Dependency: &AlertDependency{
				Ecosystem: "pip", Package: "left", ManifestPath: "req.txt", VulnerableRange: "= 1", AdvisoryID: "GHSA-2", WeaknessIDs: []string{},
			},
		}}, nil
	}
	return p
}

var requiredPRMethods = []string{
	"forge.behind", "forge.prFiles", "forge.setDraft", "forge.comment", "forge.merge",
}

func TestPRCapabilities(t *testing.T) {
	minimal := fakePRs(t)
	minimal.Open = nil
	caps, m := prHandlers(minimal)
	if want := []string{"forge.prs"}; !reflect.DeepEqual(caps, want) {
		t.Fatalf("caps = %v, want %v", caps, want)
	}
	if len(m) != len(requiredPRMethods) {
		t.Errorf("%d handlers, want %d", len(m), len(requiredPRMethods))
	}
	for _, name := range requiredPRMethods {
		if _, ok := m[name]; !ok {
			t.Errorf("%s handler missing", name)
		}
	}

	caps, m = prHandlers(withOptionals(fakePRs(t)))
	want := []string{"forge.prs", "forge.draftPRs", "forge.autoMerge", "forge.ciRun", "forge.ciRerun", "forge.reviewThreads", "forge.threadReply", "forge.branchProtection", "forge.tokenGrant", "forge.serverVersion", "forge.securityAlerts"}
	if !reflect.DeepEqual(caps, want) {
		t.Fatalf("caps = %v, want %v", caps, want)
	}
	for _, name := range []string{"forge.openPR", "forge.autoMergeAllowed", "forge.enqueueAutoMerge", "forge.ciRun", "forge.rerunFailedCI",
		"forge.reviewThreads", "forge.threadReply", "forge.branchProtected", "forge.tokenGrant", "forge.serverVersion", "forge.securityAlerts"} {
		if _, ok := m[name]; !ok {
			t.Errorf("%s handler missing", name)
		}
	}
	if len(m) != len(requiredPRMethods)+11 {
		t.Errorf("%d handlers, want %d", len(m), len(requiredPRMethods)+11)
	}
}

func TestPRWireShapes(t *testing.T) {
	_, m := prHandlers(withOptionals(fakePRs(t)))
	cases := []struct{ method, params, want string }{
		{"forge.openPR", `{` + target + `,"pr":{"title":"T","body":"B","base":"main","head":"agent/issue-3","draft":true}}`,
			`{"number":"9","url":"https://forge.example/o/r/pull/9","state":"open","merged":false,` +
				`"draft":true,"head":"agent/issue-3","headSha":"abc","mergeable":"MERGEABLE","mergeCommit":"def","crossRepo":true}`},
		{"forge.behind", `{` + target + `,"number":"9"}`, `{"behindBy":4}`},
		{"forge.prFiles", `{` + target + `,"number":"9"}`, `{"files":["a.go","b/c.go"]}`},
		{"forge.setDraft", `{` + target + `,"number":"9","draft":false}`, `{}`},
		{"forge.comment", `{` + target + `,"number":"9","body":"hello"}`, `{}`},
		{"forge.merge", `{` + target + `,"number":"9"}`, `{}`},
		{"forge.autoMergeAllowed", `{` + target + `}`, `{"allowed":true}`},
		{"forge.enqueueAutoMerge", `{` + target + `,"number":"9"}`, `{}`},
		{"forge.ciRun", `{` + target + `,"number":"9"}`, `{"url":"https://ci.example/run/1"}`},
		{"forge.rerunFailedCI", `{` + target + `,"number":"9"}`, `{}`},
		{"forge.reviewThreads", `{` + target + `,"number":"9"}`,
			`{"threads":[{"id":"T1","path":"a.go","line":12,"originalLine":10,"diffHunk":"@@ -1 +1 @@","outdated":true,"commitId":"c0ffee","resolved":false,` +
				`"comments":[{"author":"alice","createdAt":"2026-01-02T03:04:05Z","body":"nit","minimized":false,"minimizedReason":"",` +
				`"association":"MEMBER","researchMarker":false}]},` +
				`{"id":"T2","path":"b.go","line":3,"originalLine":3,"diffHunk":"","outdated":false,"resolved":false,"comments":[]},` +
				`{"id":"T3","path":"c.go","line":4,"originalLine":4,"diffHunk":"","resolved":false,"comments":[]}],` +
				`"reviews":[{"id":"R1","author":"bob","state":"DISMISSED","body":"stale","dismissed":true,"minimized":true,"minimizedReason":"SPAM","commitId":"abc123","submittedAt":"2026-01-02T03:04:05Z"}]}`},
		{"forge.threadReply", `{` + target + `,"number":"9","thread":"T1","body":"done"}`, `{}`},
		{"forge.branchProtected", `{` + target + `,"branch":"main"}`, `{"protected":true}`},
		{"forge.tokenGrant", `{` + target + `,"tokenPrefix":"ghp_"}`,
			`{"introspectable":true,"writeCapable":true,"reason":"why:ghp_","scopes":["repo","ghp_"]}`},
		{"forge.serverVersion", `{` + target + `}`, `{"version":"15.0.1+gitea-1.22.0","major":15}`},
		{"forge.securityAlerts", `{` + target + `,"kind":"dependency"}`,
			`{"alerts":[{"id":"7","kind":"dependency","severity":"high","createdAt":"2026-01-02T03:04:05Z","url":"https://example.test/alerts/7","dependency":{"ecosystem":"npm","package":"lodash","manifestPath":"package.json","vulnerableRange":"= 4.17.20","patchedVersion":"4.17.21","advisoryId":"GHSA-1","weaknessIds":["CWE-1321"],"fixPR":{"number":"12","checks":"passing"}}},{"id":"8","kind":"dependency","severity":"","createdAt":"2026-01-03T03:04:05Z","url":"https://example.test/alerts/8","dependency":{"ecosystem":"pip","package":"left","manifestPath":"req.txt","vulnerableRange":"= 1","advisoryId":"GHSA-2","weaknessIds":[]}}]}`},
		{"forge.securityAlerts", `{` + target + `,"kind":"code"}`,
			`{"alerts":[{"id":"3","kind":"code","severity":"medium","createdAt":"2026-01-04T03:04:05Z","url":"https://example.test/alerts/3","code":{"ruleId":"go/sql-injection","tool":"CodeQL","path":"db/q.go","line":42,"message":"tainted query"}}]}`},
	}
	for _, c := range cases {
		if got := call(t, m, c.method, c.params); got != c.want {
			t.Errorf("%s = %s, want %s", c.method, got, c.want)
		}
	}
}

func TestPRZeroFieldsOmitted(t *testing.T) {
	p := fakePRs(t)
	p.Open = func(Target, NewPR) (PR, error) { return PR{Number: "9", URL: "u", State: "open"}, nil }
	_, m := prHandlers(p)
	got := call(t, m, "forge.openPR", `{`+target+`,"pr":{}}`)
	if want := `{"number":"9","url":"u","state":"open","merged":false}`; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

func TestPRFilesEncodesEmptyList(t *testing.T) {
	p := fakePRs(t)
	p.Files = func(Target, string) ([]string, error) { return nil, nil }
	_, m := prHandlers(p)
	if got := call(t, m, "forge.prFiles", `{`+target+`,"number":"9"}`); got != `{"files":[]}` {
		t.Errorf("got %s", got)
	}
}

func TestPRReviewThreadsEncodeEmptyList(t *testing.T) {
	p := withOptionals(fakePRs(t))
	p.ReviewThreads = func(Target, string) ([]ReviewThread, error) { return nil, nil }
	p.Reviews = func(Target, string) ([]Review, error) { return nil, nil }
	_, m := prHandlers(p)
	if got := call(t, m, "forge.reviewThreads", `{`+target+`,"number":"9"}`); got != `{"threads":[],"reviews":[]}` {
		t.Errorf("got %s", got)
	}
	p.Reviews = nil
	_, m = prHandlers(p)
	if got := call(t, m, "forge.reviewThreads", `{`+target+`,"number":"9"}`); got != `{"threads":[],"reviews":[]}` {
		t.Errorf("nil Reviews: got %s", got)
	}
}

func TestPRBadParams(t *testing.T) {
	_, m := prHandlers(withOptionals(fakePRs(t)))
	for name, fn := range m {
		if _, err := fn(json.RawMessage(`{not json`)); err == nil {
			t.Errorf("%s: bad params accepted", name)
		}
	}
}

func TestPRErrorPassesThrough(t *testing.T) {
	boom := connector.Errorf(connector.NotFound, "gone")
	p := withOptionals(fakePRs(t))
	p.Open = func(Target, NewPR) (PR, error) { return PR{}, boom }
	p.Behind = func(Target, string) (int, error) { return 0, boom }
	p.Files = func(Target, string) ([]string, error) { return nil, boom }
	p.SetDraft = func(Target, string, bool) error { return boom }
	p.Comment = func(Target, string, string) error { return boom }
	p.Merge = func(Target, string) error { return boom }
	p.AutoMergeAllowed = func(Target) (bool, error) { return false, boom }
	p.EnqueueAutoMerge = func(Target, string) error { return boom }
	p.CIRun = func(Target, string) (string, error) { return "", boom }
	p.RerunFailedCI = func(Target, string) error { return boom }
	p.ReviewThreads = func(Target, string) ([]ReviewThread, error) { return nil, boom }
	p.ThreadReply = func(Target, string, string, string) error { return boom }
	p.Reviews = func(Target, string) ([]Review, error) { return nil, boom }
	p.BranchProtected = func(Target, string) (bool, error) { return false, boom }
	p.TokenGrant = func(Target, string) (Grant, error) { return Grant{}, boom }
	p.ServerVersion = func(Target) (ServerVersion, error) { return ServerVersion{}, boom }
	p.SecurityAlerts = func(Target, string) ([]SecurityAlert, error) { return nil, boom }
	_, m := prHandlers(p)
	for method, params := range map[string]string{
		"forge.openPR":           `{` + target + `}`,
		"forge.behind":           `{` + target + `,"number":"9"}`,
		"forge.prFiles":          `{` + target + `,"number":"9"}`,
		"forge.setDraft":         `{` + target + `,"number":"9"}`,
		"forge.comment":          `{` + target + `,"number":"9"}`,
		"forge.merge":            `{` + target + `,"number":"9"}`,
		"forge.autoMergeAllowed": `{` + target + `}`,
		"forge.enqueueAutoMerge": `{` + target + `,"number":"9"}`,
		"forge.ciRun":            `{` + target + `,"number":"9"}`,
		"forge.rerunFailedCI":    `{` + target + `,"number":"9"}`,
		"forge.reviewThreads":    `{` + target + `,"number":"9"}`,
		"forge.threadReply":      `{` + target + `,"number":"9","thread":"T1","body":"done"}`,
		"forge.branchProtected":  `{` + target + `,"branch":"b"}`,
		"forge.tokenGrant":       `{` + target + `,"tokenPrefix":"ghp_"}`,
		"forge.serverVersion":    `{` + target + `}`,
		"forge.securityAlerts":   `{` + target + `,"kind":"dependency"}`,
	} {
		if _, err := m[method](json.RawMessage(params)); !errors.Is(err, boom) {
			t.Errorf("%s: err = %v, want the Connector's own error", method, err)
		}
	}
}

func TestMissingPRFuncPanics(t *testing.T) {
	full := fakePRs(t)
	for name, mut := range map[string]func(*PRs){
		"Behind":   func(p *PRs) { p.Behind = nil },
		"Files":    func(p *PRs) { p.Files = nil },
		"SetDraft": func(p *PRs) { p.SetDraft = nil },
		"Comment":  func(p *PRs) { p.Comment = nil },
		"Merge":    func(p *PRs) { p.Merge = nil },
		"AutoMergeAllowed only": func(p *PRs) {
			p.AutoMergeAllowed = func(Target) (bool, error) { return true, nil }
		},
		"EnqueueAutoMerge only": func(p *PRs) { p.EnqueueAutoMerge = func(Target, string) error { return nil } },
		"Reviews without ReviewThreads": func(p *PRs) {
			p.Reviews = func(Target, string) ([]Review, error) { return nil, nil }
		},
	} {
		p := full
		mut(&p)
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			prHandlers(p)
		}()
	}
}

func TestPROptionalsAreIndependent(t *testing.T) {
	full := withOptionals(fakePRs(t))
	for cap, mut := range map[string]func(*PRs){
		"forge.draftPRs":         func(p *PRs) { p.Open = nil },
		"forge.ciRun":            func(p *PRs) { p.CIRun = nil },
		"forge.ciRerun":          func(p *PRs) { p.RerunFailedCI = nil },
		"forge.reviewThreads":    func(p *PRs) { p.ReviewThreads, p.Reviews = nil, nil },
		"forge.threadReply":      func(p *PRs) { p.ThreadReply = nil },
		"forge.branchProtection": func(p *PRs) { p.BranchProtected = nil },
		"forge.tokenGrant":       func(p *PRs) { p.TokenGrant = nil },
		"forge.serverVersion":    func(p *PRs) { p.ServerVersion = nil },
		"forge.securityAlerts":   func(p *PRs) { p.SecurityAlerts = nil },
		"forge.autoMerge": func(p *PRs) {
			p.AutoMergeAllowed, p.EnqueueAutoMerge = nil, nil
		},
	} {
		p := full
		mut(&p)
		caps, _ := prHandlers(p)
		if slices.Contains(caps, cap) || len(caps) != 10 {
			t.Errorf("without %s: caps = %v", cap, caps)
		}
	}
}

func TestPRReviewsErrorPassesThrough(t *testing.T) {
	boom := connector.Errorf(connector.NotFound, "gone")
	p := withOptionals(fakePRs(t))
	p.Reviews = func(Target, string) ([]Review, error) { return nil, boom }
	_, m := prHandlers(p)
	if _, err := m["forge.reviewThreads"](json.RawMessage(`{` + target + `,"number":"9"}`)); !errors.Is(err, boom) {
		t.Errorf("err = %v, want the Connector's own error", err)
	}
}

func ptr[T any](v T) *T { return &v }

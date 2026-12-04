package forge

import (
	"errors"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
)

// depsStub embeds a nil IssueTracker: only the methods a case exercises are
// defined, and any other call panics, which proves it was never made.
type depsStub struct {
	IssueTracker
	body      string
	issueErr  error
	issueRead bool
}

func (s *depsStub) Issue(string) (Issue, error) {
	s.issueRead = true
	return Issue{Body: s.body}, s.issueErr
}

type nativeStub struct {
	*depsStub
	native []string
	err    error
}

func (s nativeStub) NativeDepsOf(string) ([]string, error) { return s.native, s.err }

type grammarStub struct {
	*depsStub
	g BodyGrammar
}

func (s grammarStub) BodyGrammar() BodyGrammar { return s.g }

type nativeGrammarStub struct {
	nativeStub
	g BodyGrammar
}

func (s nativeGrammarStub) BodyGrammar() BodyGrammar { return s.g }

func ids(deps []Dependency) []string {
	var out []string
	for _, d := range deps {
		out = append(out, d.ID)
	}
	return out
}

func TestDepsOf(t *testing.T) {
	nativeErr := errors.New("graphql down")
	const refBody = "Depends on #7\n"
	const slugBody = "## Blocked by\n\n- other-slug\n\n## Comments\n\n- Blocked by: comment-slug\n"

	tests := []struct {
		name       string
		build      func(*depsStub) IssueTracker
		body       string
		issueErr   error
		want       []string
		wantSource DepSource
		wantErr    error
		wantRead   bool
	}{
		{
			name:       "body only",
			build:      func(s *depsStub) IssueTracker { return s },
			body:       refBody,
			want:       []string{"7"},
			wantSource: DepSourceBody,
			wantRead:   true,
		},
		{
			name:       "native non-empty wins and is not merged",
			build:      func(s *depsStub) IssueTracker { return nativeStub{s, []string{"3"}, nil} },
			body:       refBody,
			want:       []string{"3"},
			wantSource: DepSourceNative,
		},
		{
			name:       "native empty falls back to body",
			build:      func(s *depsStub) IssueTracker { return nativeStub{s, nil, nil} },
			body:       refBody,
			want:       []string{"7"},
			wantSource: DepSourceBody,
			wantRead:   true,
		},
		{
			name:       "native error falls back to body",
			build:      func(s *depsStub) IssueTracker { return nativeStub{s, nil, nativeErr} },
			body:       refBody,
			want:       []string{"7"},
			wantSource: DepSourceBody,
			wantRead:   true,
		},
		{
			name:     "issue error propagates",
			build:    func(s *depsStub) IssueTracker { return s },
			issueErr: errors.New("gone"),
			wantErr:  errors.New("gone"),
			wantRead: true,
		},
		{
			name:     "native error then issue error propagates the issue error",
			build:    func(s *depsStub) IssueTracker { return nativeStub{s, nil, nativeErr} },
			issueErr: errors.New("gone"),
			wantErr:  errors.New("gone"),
			wantRead: true,
		},
		{
			name:       "local grammar reads slugs from the description only",
			build:      func(s *depsStub) IssueTracker { return grammarStub{s, BodyGrammarLocal} },
			body:       slugBody,
			want:       []string{"other-slug"},
			wantSource: DepSourceBody,
			wantRead:   true,
		},
		{
			name: "no-deps grammar returns the native error as-is",
			build: func(s *depsStub) IssueTracker {
				return nativeGrammarStub{nativeStub{s, nil, nativeErr}, BodyGrammarNativeDepsOnly}
			},
			body:    refBody,
			wantErr: nativeErr,
		},
		{
			name: "no-deps grammar returns native empty without reading the body",
			build: func(s *depsStub) IssueTracker {
				return nativeGrammarStub{nativeStub{s, nil, nil}, BodyGrammarNativeDepsOnly}
			},
			body:       refBody,
			wantSource: DepSourceNative,
		},
		{
			name: "no-deps grammar returns native links",
			build: func(s *depsStub) IssueTracker {
				return nativeGrammarStub{nativeStub{s, []string{"K-1"}, nil}, BodyGrammarNativeDepsOnly}
			},
			body:       refBody,
			want:       []string{"K-1"},
			wantSource: DepSourceNative,
		},
		{
			name:  "no-deps grammar without a native reader returns nothing",
			build: func(s *depsStub) IssueTracker { return grammarStub{s, BodyGrammarNativeDepsOnly} },
			body:  refBody,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := &depsStub{body: tc.body, issueErr: tc.issueErr}
			deps, err := DepsOf(tc.build(s), "1")
			if tc.wantErr != nil {
				if err == nil || err.Error() != tc.wantErr.Error() {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			} else if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got := ids(deps); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("deps = %v, want %v", got, tc.want)
			}
			for _, d := range deps {
				if d.Source != tc.wantSource {
					t.Errorf("dep %s source = %v, want %v", d.ID, d.Source, tc.wantSource)
				}
			}
			if s.issueRead != tc.wantRead {
				t.Errorf("issue read = %v, want %v", s.issueRead, tc.wantRead)
			}
		})
	}
}

func TestDepsOfNoDepsNativeEmptyIsNonNil(t *testing.T) {
	s := nativeGrammarStub{nativeStub{&depsStub{}, nil, nil}, BodyGrammarNativeDepsOnly}
	deps, err := DepsOf(s, "1")
	if err != nil || deps == nil {
		t.Fatalf("deps = %#v, err = %v; want empty non-nil, nil", deps, err)
	}
}

func TestTouchesOf(t *testing.T) {
	const body = "## Touches\n\n- a/**\n\n## Comments\n\n- ## Touches\n- b/**\n"
	const whole = "intro\n\n## Touches\n\n- a/**\n\n## Comments\n\n## Touches\n\n- b/**\n"
	tests := []struct {
		name  string
		build func(*depsStub) IssueTracker
		body  string
		want  []string
	}{
		{"default parses the whole body", func(s *depsStub) IssueTracker { return s }, whole, []string{"a/**", "b/**"}},
		{"local grammar ignores comments", func(s *depsStub) IssueTracker { return grammarStub{s, BodyGrammarLocal} }, whole, []string{"a/**"}},
		{"no-deps grammar still parses touches", func(s *depsStub) IssueTracker { return grammarStub{s, BodyGrammarNativeDepsOnly} }, body, []string{"a/**"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := TouchesOf(tc.build(&depsStub{body: tc.body}), "1")
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("touches = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestTouchesOfIssueError(t *testing.T) {
	want := errors.New("gone")
	if _, err := TouchesOf(&depsStub{issueErr: want}, "1"); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestParseBlockerSlugs(t *testing.T) {
	tests := []struct {
		name string
		body string
		want []string
	}{
		{"slugs under header", "## Blocked by\n\n- a-slug\n- `b-slug`\n- a-slug\n", []string{"a-slug", "b-slug"}},
		{"sentinels skipped, including quoted", "## Blocked by\n\n- None\n- `None`\n- n/a - nothing\n", nil},
		{"comments ignored", "## Blocked by\n\n- a\n\n## Comments\n\n## Blocked by\n\n- c\n", []string{"a"}},
		{"bullets outside the section ignored", "- stray\n\n## Blocked by\n\n- a\n\n## Other\n\n- b\n", []string{"a"}},
		{"fenced bullets ignored", "## Blocked by\n\n```\n- fenced\n```\n- a\n", []string{"a"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := ParseBlockerSlugs(tc.body); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("ParseBlockerSlugs = %v, want %v", got, tc.want)
			}
		})
	}
}

// captureStderr returns what fn writes to os.Stderr.
func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	orig := os.Stderr
	os.Stderr = w
	t.Cleanup(func() { os.Stderr = orig })
	fn()
	os.Stderr = orig
	w.Close()
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestDepsOfFallbackWarnsOnStderr(t *testing.T) {
	f := NewFake()
	f.SetIssue(Issue{Number: "9", Body: "Depends on #7\n"})
	f.NativeDepsErr = map[string]error{"9": errors.New("graphql down")}
	var deps []Dependency
	var depsErr error
	out := captureStderr(t, func() { deps, depsErr = DepsOf(f, "9") })
	if depsErr != nil || !reflect.DeepEqual(ids(deps), []string{"7"}) {
		t.Fatalf("deps = %v, err = %v; want [7], nil", ids(deps), depsErr)
	}
	for _, want := range []string{"WARNING: native dependency lookup for issue 9 failed (", "falling back to body parsing"} {
		if !strings.Contains(string(out), want) {
			t.Errorf("stderr = %q, want it to contain %q", out, want)
		}
	}
}

type repoStub struct {
	*depsStub
	repo string
}

func (s repoStub) TargetRepo() string { return s.repo }

func TestDepsOfReturnsForeignBodyRefsQualified(t *testing.T) {
	body := "## Blocked by\n\n* codymikol/multiverse#100\n* o/r#7\n* #8\n* codymikol/multiverse#100\n"
	out := captureStderr(t, func() {
		deps, err := DepsOf(repoStub{&depsStub{body: body}, "o/r"}, "9")
		want := []Dependency{
			{ID: "7", Source: DepSourceBody},
			{ID: "8", Source: DepSourceBody},
			{ID: "codymikol/multiverse#100", Source: DepSourceBody},
		}
		if err != nil || !reflect.DeepEqual(deps, want) {
			t.Fatalf("deps = %v, err = %v; want %v, nil", deps, err, want)
		}
	})
	if out != "" {
		t.Errorf("stderr = %q, want none: a foreign ref is a blocker, not a skipped ref", out)
	}
}

type hostStub struct {
	repoStub
	host string
}

func (s hostStub) TrackerHost() string { return s.host }

func TestDepsOfPassesTheTrackerHostToTheParser(t *testing.T) {
	body := "## Blocked by\n\n* https://github.com/o/r/issues/7\n* https://gitlab.com/o/r/issues/8\n"
	cases := []struct {
		name string
		it   IssueTracker
		want []Dependency
	}{
		{"host named", hostStub{repoStub{&depsStub{body: body}, "o/r"}, "github.com"}, []Dependency{
			{ID: "7", Source: DepSourceBody},
			{ID: "https://gitlab.com/o/r#8", Source: DepSourceBody},
		}},
		{"no host named holds every URL", repoStub{&depsStub{body: body}, "o/r"}, []Dependency{
			{ID: "https://github.com/o/r#7", Source: DepSourceBody},
			{ID: "https://gitlab.com/o/r#8", Source: DepSourceBody},
		}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			deps, err := DepsOf(c.it, "9")
			if err != nil || !reflect.DeepEqual(deps, c.want) {
				t.Fatalf("deps = %v, err = %v; want %v, nil", deps, err, c.want)
			}
		})
	}
}

func TestForeignRef(t *testing.T) {
	cases := []struct {
		id              string
		host, repo, num string
		ok              bool
	}{
		{"o/r#7", "", "o/r", "7", true},
		{"grp/sub/proj#12", "", "grp/sub/proj", "12", true},
		{"https://gitlab.com/acme/lib#3", "gitlab.com", "acme/lib", "3", true},
		{"https://ghe.corp:8443/acme/lib#3", "ghe.corp:8443", "acme/lib", "3", true},
		{"https://u@ghe.corp/grp/sub/lib#3", "u@ghe.corp", "grp/sub/lib", "3", true},
		{"7", "", "", "", false},
		{"#7", "", "", "", false},
		{"o/r", "", "", "", false},
		{"o/r#", "", "", "", false},
		{"o/r#x", "", "", "", false},
		{"https://gitlab.com#3", "", "", "", false},
		{"PROJ-12", "", "", "", false},
		{"", "", "", "", false},
	}
	for _, c := range cases {
		host, repo, num, ok := ForeignRef(c.id)
		if host != c.host || repo != c.repo || num != c.num || ok != c.ok {
			t.Errorf("ForeignRef(%q) = %q, %q, %q, %v; want %q, %q, %q, %v", c.id, host, repo, num, ok, c.host, c.repo, c.num, c.ok)
		}
	}
}

func TestWarnCrossRepoWarnsOncePerRef(t *testing.T) {
	out := captureStderr(t, func() {
		WarnCrossRepo("4242", "once/repo#1")
		WarnCrossRepo("4242", "once/repo#1")
		WarnCrossRepo("4242", "once/repo#2")
		WarnCrossRepo("4243", "once/repo#1")
	})
	if got := strings.Count(out, "\n"); got != 3 {
		t.Errorf("stderr has %d warnings, want 3 (one per distinct num/ref): %q", got, out)
	}
}

func TestDepsOfListed(t *testing.T) {
	const (
		listed   = "## Blocked by\n\n- #7\n"
		tracker  = "## Blocked by\n\n- #9\n"
		slugBody = "## Blocked by\n\n- other-slug\n\n## Comments\n\n- Blocked by: comment-slug\n"
	)
	tests := []struct {
		name       string
		build      func(*depsStub) IssueTracker
		listed     string
		want       []string
		wantSource DepSource
		wantRead   bool
	}{
		{
			name:       "listed body stands in for the issue read",
			build:      func(s *depsStub) IssueTracker { return s },
			listed:     listed,
			want:       []string{"7"},
			wantSource: DepSourceBody,
		},
		{
			name:       "empty listed body still reads the issue",
			build:      func(s *depsStub) IssueTracker { return s },
			want:       []string{"9"},
			wantSource: DepSourceBody,
			wantRead:   true,
		},
		{
			name:       "native deps win and the listed body is ignored",
			build:      func(s *depsStub) IssueTracker { return nativeStub{s, []string{"3"}, nil} },
			listed:     listed,
			want:       []string{"3"},
			wantSource: DepSourceNative,
		},
		{
			name: "no-deps grammar never parses the listed body",
			build: func(s *depsStub) IssueTracker {
				return nativeGrammarStub{nativeStub{s, nil, nil}, BodyGrammarNativeDepsOnly}
			},
			listed: listed,
		},
		{
			name:       "local grammar drops slugs under Comments in the listed body",
			build:      func(s *depsStub) IssueTracker { return grammarStub{s, BodyGrammarLocal} },
			listed:     slugBody,
			want:       []string{"other-slug"},
			wantSource: DepSourceBody,
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			s := &depsStub{body: tracker}
			deps, err := DepsOfListed(tc.build(s), "1", tc.listed)
			if err != nil {
				t.Fatalf("unexpected err: %v", err)
			}
			if got := ids(deps); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("deps = %v, want %v", got, tc.want)
			}
			for _, d := range deps {
				if d.Source != tc.wantSource {
					t.Errorf("dep %s source = %v, want %v", d.ID, d.Source, tc.wantSource)
				}
			}
			if s.issueRead != tc.wantRead {
				t.Errorf("issue read = %v, want %v", s.issueRead, tc.wantRead)
			}
		})
	}
}

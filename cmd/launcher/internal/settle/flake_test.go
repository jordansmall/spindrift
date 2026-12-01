package settle

import (
	"slices"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/forge"
)

const flakeGoLog = `2026-05-01T10:00:00.1234567Z === RUN   TestLander
2026-05-01T10:00:01.1234567Z --- FAIL: TestLander (0.01s)
2026-05-01T10:00:01.2345678Z     lander_test.go:12: boom
2026-05-01T10:00:01.3456789Z FAIL`

func renderFlake(entries ...forge.FailureDetailEntry) string {
	return forge.RenderFailureDetail(entries)
}

func TestParseFlakeChecks(t *testing.T) {
	bats := "1..2\nok 1 fine\nnot ok 2 launcher recovers a stranded bundle\n# (in test file t.bats, line 9)"
	tests := []struct {
		name   string
		detail string
		want   []flakeCheck
	}{
		{name: "empty", detail: "", want: nil},
		{
			name:   "leg and Go failure in a timestamped log",
			detail: renderFlake(forge.FailureDetailEntry{Name: "flake check + main set (x86_64-linux)", State: "FAILURE", Log: flakeGoLog}),
			want: []flakeCheck{{
				check: "flake check + main set", leg: "x86_64-linux", test: "TestLander",
				excerpt: "flake check + main set (x86_64-linux): FAILURE\n" + flakeGoLog,
			}},
		},
		{
			name:   "no leg",
			detail: renderFlake(forge.FailureDetailEntry{Name: "lint", State: "FAILURE", Log: flakeGoLog}),
			want:   []flakeCheck{{check: "lint", test: "TestLander", excerpt: "lint: FAILURE\n" + flakeGoLog}},
		},
		{
			name:   "bats not ok",
			detail: renderFlake(forge.FailureDetailEntry{Name: "bats (aarch64-darwin)", State: "FAILURE", Log: bats}),
			want:   []flakeCheck{{check: "bats", leg: "aarch64-darwin", test: "launcher recovers a stranded bundle", excerpt: "bats (aarch64-darwin): FAILURE\n" + bats}},
		},
		{
			name:   "no test name and a summary line",
			detail: renderFlake(forge.FailureDetailEntry{Name: "build (x86_64-linux)", State: "TIMED_OUT", Summary: "timed out", Log: "runner lost"}),
			want:   []flakeCheck{{check: "build", leg: "x86_64-linux", excerpt: "build (x86_64-linux): TIMED_OUT\ntimed out\nrunner lost"}},
		},
		{
			name:   "entry without a log",
			detail: renderFlake(forge.FailureDetailEntry{Name: "build", State: "FAILURE"}),
			want:   []flakeCheck{{check: "build", excerpt: "build: FAILURE"}},
		},
		{
			name: "two entries",
			detail: renderFlake(
				forge.FailureDetailEntry{Name: "a (x86_64-linux)", State: "FAILURE", Log: "--- FAIL: TestA (0s)"},
				forge.FailureDetailEntry{Name: "b", State: "ERROR", Log: "not ok 1 b thing"},
			),
			want: []flakeCheck{
				{check: "a", leg: "x86_64-linux", test: "TestA", excerpt: "a (x86_64-linux): FAILURE\n--- FAIL: TestA (0s)"},
				{check: "b", test: "b thing", excerpt: "b: ERROR\nnot ok 1 b thing"},
			},
		},
		{
			name:   "a bare --- log line stays in its entry",
			detail: renderFlake(forge.FailureDetailEntry{Name: "a", State: "FAILURE", Log: "before\n---\nafter FAIL"}, forge.FailureDetailEntry{Name: "b", State: "FAILURE", Log: "x"}),
			want: []flakeCheck{
				{check: "a", excerpt: "a: FAILURE\nbefore\n---\nafter FAIL"},
				{check: "b", excerpt: "b: FAILURE\nx"},
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := parseFlakeChecks(tc.detail); !slices.Equal(got, tc.want) {
				t.Errorf("parseFlakeChecks =\n%#v\nwant\n%#v", got, tc.want)
			}
		})
	}
}

func TestParseFlakeChecksSkipsOmitNotice(t *testing.T) {
	var entries []forge.FailureDetailEntry
	for i := range 40 {
		entries = append(entries, forge.FailureDetailEntry{
			Name: "job" + string(rune('a'+i%26)) + string(rune('a'+i/26)), State: "FAILURE",
			Log: strings.Repeat("log line\n", 400),
		})
	}
	detail := renderFlake(entries...)
	if !strings.Contains(detail, "further failing entries omitted") {
		t.Fatal("fixture did not trigger the omit notice")
	}
	got := parseFlakeChecks(detail)
	if len(got) == 0 || len(got) >= len(entries) {
		t.Fatalf("got %d checks, want some but not all of %d", len(got), len(entries))
	}
	for _, fc := range got {
		if strings.Contains(fc.excerpt, "further failing entries omitted") {
			t.Errorf("omit notice leaked into %q", fc.check)
		}
	}
}

func TestFailingTest(t *testing.T) {
	tests := []struct{ name, log, want string }{
		{"go", "x\n2026-05-01T10:00:01Z --- FAIL: TestA/sub_case (0.00s)\n", "TestA/sub_case"},
		{"go wins over bats", "not ok 1 bats one\n--- FAIL: TestA (0s)", "TestA"},
		{"bats", "1..1\nnot ok 1   spaced description  \n", "spaced description"},
		{"timestamped bats", "2026-05-01T10:00:01Z not ok 3 a thing", "a thing"},
		{"none", "something broke", ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := failingTest(tc.log); got != tc.want {
				t.Errorf("failingTest = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestFlakeDedupTerm(t *testing.T) {
	tests := []struct {
		name string
		fc   flakeCheck
		want string
	}{
		{"check only", flakeCheck{check: "lint"}, "flake=lint"},
		{"check and test", flakeCheck{check: "build", test: "TestA"}, "flake=build:testa"},
		{"comma and double dash", flakeCheck{check: "a, b -- c", test: "x--y,z"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeDedupTerm(flakeDedupTerm(tc.fc))
			if !ok {
				t.Fatalf("normalizeDedupTerm dropped %q", flakeDedupTerm(tc.fc))
			}
			if tc.want != "" && got != tc.want {
				t.Errorf("term = %q, want %q", got, tc.want)
			}
		})
	}
	t.Run("distinct tests stay distinct", func(t *testing.T) {
		a := flakeDedupTerm(flakeCheck{check: "c", test: "TestA"})
		b := flakeDedupTerm(flakeCheck{check: "c", test: "TestB"})
		if a == b {
			t.Errorf("both tests dedup to %q", a)
		}
	})
}

func TestFlakeSameCheckOnTwoLegsDedupsOnce(t *testing.T) {
	log := "--- FAIL: TestA (0s)"
	d := renderFlake(
		forge.FailureDetailEntry{Name: "flake check (x86_64-linux)", State: "FAILURE", Log: log},
		forge.FailureDetailEntry{Name: "flake check (aarch64-darwin)", State: "FAILURE", Log: log},
	)
	got := parseFlakeChecks(d)
	if len(got) != 2 {
		t.Fatalf("got %d checks, want 2", len(got))
	}
	if flakeDedupTerm(got[0]) != flakeDedupTerm(got[1]) {
		t.Errorf("terms differ: %q vs %q", flakeDedupTerm(got[0]), flakeDedupTerm(got[1]))
	}
}

func TestFlakeBody(t *testing.T) {
	fc := flakeCheck{check: "flake check + main set", leg: "x86_64-linux", test: "TestLander", excerpt: "flake check + main set (x86_64-linux): FAILURE\n" + flakeGoLog}
	body := flakeBody(fc, "https://example.test/pr/7", "abc1234")
	for _, want := range []string{"flake check + main set", "x86_64-linux", "TestLander", "https://example.test/pr/7", "abc1234", flakeGoLog, "ready-for-agent"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	terms := parseDedupMarker(body)
	want, _ := normalizeDedupTerm(flakeDedupTerm(fc))
	if !slices.Equal(terms, []string{want}) {
		t.Errorf("marker terms = %q, want [%q]", terms, want)
	}
	if last := body[strings.LastIndex(body, "\n")+1:]; !strings.HasPrefix(last, "<!--") {
		t.Errorf("marker is not the last line: %q", last)
	}
}

func TestFlakeExcerptFence(t *testing.T) {
	fc := flakeCheck{check: "c", excerpt: "c: FAILURE\nsaw ```` four ticks and ``` three"}
	for name, out := range map[string]string{
		"body":    flakeBody(fc, "pr", "sha"),
		"comment": flakeComment(fc, "pr", "sha"),
	} {
		t.Run(name, func(t *testing.T) {
			if !strings.Contains(out, "\n`````\nc: FAILURE\n") || !strings.Contains(out, "\n`````\n") {
				t.Errorf("want a five-backtick fence around the excerpt:\n%s", out)
			}
		})
	}
	if out := flakeComment(flakeCheck{check: "c", excerpt: "c: FAILURE"}, "pr", "sha"); !strings.Contains(out, "\n```\nc: FAILURE\n```") {
		t.Errorf("want a plain three-backtick fence:\n%s", out)
	}
}

func TestFlakeComment(t *testing.T) {
	fc := flakeCheck{check: "build", leg: "aarch64-darwin", test: "TestA", excerpt: "build (aarch64-darwin): FAILURE\nx"}
	out := flakeComment(fc, "https://example.test/pr/9", "def5678")
	for _, want := range []string{"aarch64-darwin", "TestA", "https://example.test/pr/9", "def5678", "build (aarch64-darwin): FAILURE"} {
		if !strings.Contains(out, want) {
			t.Errorf("comment lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "<!--") {
		t.Errorf("comment carries a marker:\n%s", out)
	}
}

func TestFlakeTitle(t *testing.T) {
	if got := flakeTitle(flakeCheck{check: "build", test: "TestA"}); got != "CI flake: TestA in build" {
		t.Errorf("title = %q", got)
	}
	if got := flakeTitle(flakeCheck{check: "build"}); got != "CI flake: build" {
		t.Errorf("title = %q", got)
	}
	if got := flakeTitle(flakeCheck{check: strings.Repeat("é", 400)}); len(got) > flakeTitleMax || !strings.HasSuffix(got, "…") {
		t.Errorf("title not bounded: %d bytes", len(got))
	}
}

package driverkit

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/testutil"
	"spindrift.dev/launcher/internal/usage"
)

// tabDecoder reads tab-separated lines: kind, then that kind's fields.
//
//	text	id	body
//	model	id
//	usage	msgid	model	input	output
//	result	body	output
//	tool	id	name	target
//	toolres	id	output
//	err	text
//
// Any other line is KindUnparsed.
func tabDecoder() Decoder {
	return func(line string) []Event {
		f := strings.Split(line, "\t")
		num := func(i int) int {
			n, _ := strconv.Atoi(f[i])
			return n
		}
		switch {
		case f[0] == "text" && len(f) == 3:
			return []Event{{Kind: KindText, MessageID: f[1], Text: f[2]}}
		case f[0] == "model" && len(f) == 2:
			return []Event{{Kind: KindModel, Model: f[1]}}
		case f[0] == "usage" && len(f) == 5:
			return []Event{{Kind: KindUsage, MessageID: f[1], Model: f[2],
				Tokens: Tokens{Input: num(3), Output: num(4)}}}
		case f[0] == "result" && len(f) == 3:
			return []Event{{Kind: KindResult, Text: f[1], NumTurns: 1,
				Tokens: Tokens{Output: num(2)}}}
		case f[0] == "tool" && len(f) == 4:
			return []Event{{Kind: KindToolCall, ToolID: f[1], ToolName: f[2], ToolTarget: f[3],
				ToolInput: json.RawMessage(`{"content":"x"}`)}}
		case f[0] == "toolres" && len(f) == 3:
			return []Event{{Kind: KindToolResult, ToolID: f[1], ToolOutput: f[2]}}
		case f[0] == "err" && len(f) == 2:
			return []Event{{Kind: KindError, Text: f[1]}}
		}
		return []Event{{Kind: KindUnparsed, Text: line}}
	}
}

func fakeStrategy() Strategy {
	return Strategy{
		Name:        "fake",
		NewDecoder:  tabDecoder,
		ResultEvent: func(text string) ([]byte, error) { return []byte("result\t" + text + "\t0\n"), nil },
		SessionFlags: func(mode, repoSlug, issue, home string) (SessionFlag, error) {
			return SessionFlag{Flag: "--" + mode, Value: strings.Join([]string{repoSlug, issue, home}, "|")}, nil
		},
	}
}

func writeFakeLog(t *testing.T, lines ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stream.log")
	if err := os.WriteFile(path, []byte(strings.Join(lines, "\n")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestStrategyDriverName(t *testing.T) {
	if got := New(fakeStrategy()).Name(); got != "fake" {
		t.Errorf("Name() = %q, want fake", got)
	}
}

func TestStrategyDriverClassifyTransient(t *testing.T) {
	s := fakeStrategy()
	s.TransientPatterns = []Pattern{{Substr: "slow down", Reason: RateLimit}}
	s.TerminalPatterns = []Pattern{{Substr: "bad flag", Reason: UnsupportedFlag}}
	d := New(s)

	cases := []struct {
		name string
		log  string
		want Classification
	}{
		{"transient pattern", "err\tplease slow down", Classification{Class: Transient, Reason: RateLimit}},
		{"terminal pattern", "err\tbad flag --x", Classification{Class: Terminal, Reason: UnsupportedFlag}},
		{"no marker", "err\tboom", Classification{Class: Terminal, Reason: TaskFailed}},
		{"recovered by progress", "err\tplease slow down\ntext\tm1\tback at it", Classification{Class: Terminal, Reason: TaskFailed}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := d.ClassifyTransient(writeFakeLog(t, tc.log))
			if err != nil {
				t.Fatalf("ClassifyTransient: %v", err)
			}
			if got != tc.want {
				t.Errorf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestStrategyDriverClassifyHonoursClassifyOptions(t *testing.T) {
	s := fakeStrategy()
	s.TransientPatterns = []Pattern{{Substr: "slow down", Reason: RateLimit}, {Substr: "overloaded", Reason: Overloaded}}
	log := writeFakeLog(t, "err\tslow down", "err\toverloaded")

	got, err := New(s).ClassifyTransient(log)
	if err != nil || got.Reason != Overloaded {
		t.Fatalf("default: got %+v, %v; want the last marker (overloaded)", got, err)
	}
	s.Classify = ClassifyOptions{FirstMatch: true}
	got, err = New(s).ClassifyTransient(log)
	if err != nil || got.Reason != RateLimit {
		t.Fatalf("FirstMatch: got %+v, %v; want the first marker (rateLimit)", got, err)
	}
}

func TestStrategyDriverHeartbeatWriter(t *testing.T) {
	var raw, out bytes.Buffer
	var models []string
	w := New(fakeStrategy()).NewHeartbeatWriter(&raw, "77", &out, RenderOptions{
		OnModel: func(model, role string) { models = append(models, model+"/"+role) },
	})

	ndjson := "model\tm1\ntext\tid1\tdoing the thing\n"
	if _, err := w.Write([]byte(ndjson)); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if raw.String() != ndjson {
		t.Errorf("raw not byte-exact:\ngot:  %q\nwant: %q", raw.String(), ndjson)
	}
	if !strings.Contains(out.String(), "#77") || !strings.Contains(out.String(), "doing the thing") {
		t.Errorf("heartbeat output missing issue prefix or narration: %q", out.String())
	}
	if len(models) != 1 {
		t.Errorf("OnModel calls = %v, want one", models)
	}
}

func TestStrategyDriverHeartbeatTopLevelRole(t *testing.T) {
	cases := []struct {
		name        string
		defaultRole string
		callerRole  string
		want        string
	}{
		{"default fills an empty caller role", "implementor", "", "m1/implementor"},
		{"caller role wins over the default", "implementor", "reviewer", "m1/reviewer"},
		{"no default: no role", "", "", "m1/"},
		{"no default: caller role ignored", "", "reviewer", "m1/"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeStrategy()
			s.DefaultTopLevelRole = tc.defaultRole
			var got []string
			w := New(s).NewHeartbeatWriter(&bytes.Buffer{}, "1", &bytes.Buffer{}, RenderOptions{
				TopLevelRole: tc.callerRole,
				OnModel:      func(model, role string) { got = append(got, model+"/"+role) },
			})
			if _, err := w.Write([]byte("model\tm1\n")); err != nil {
				t.Fatalf("Write: %v", err)
			}
			if len(got) != 1 || got[0] != tc.want {
				t.Errorf("OnModel = %v, want [%s]", got, tc.want)
			}
		})
	}
}

// A caller-supplied top-level role heads the coordinator's lines before a
// subagent and again on resume, not the Driver's default role.
func TestStrategyDriverHeartbeatCallerRoleHeadsResumeAfterSubagent(t *testing.T) {
	call := func(id string) Event { return Event{Kind: KindToolCall, MessageID: id, ToolName: "Read"} }
	model := func(id, role string) Event { return Event{Kind: KindModel, MessageID: id, Model: "m", Role: role} }
	table := map[string][]Event{
		"top1": {model("a", ""), call("a")},
		"sub":  {model("b", "scout"), call("b")},
		"top2": {model("c", ""), call("c")},
		"end":  {{Kind: KindResult, NumTurns: 3}},
	}
	s := fakeStrategy()
	s.NewDecoder = fakeDecoder(table)
	s.DefaultTopLevelRole = "implementor"
	s.Heartbeat = HeartbeatTracking{Kind: func(tool string) string { return strings.ToLower(tool) }}
	var out bytes.Buffer
	w := New(s).NewHeartbeatWriter(&bytes.Buffer{}, "7", &out, RenderOptions{TopLevelRole: "reviewer"})
	if _, err := w.Write([]byte("top1\nsub\ntop2\nend\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	want := FormatRoleHeader("7", "reviewer", "m") + "\n" +
		"#7 reviewer \xc2\xb7 1 read\n" +
		FormatRoleHeader("7", "scout", "m") + "\n" +
		"#7 scout \xc2\xb7 1 read\n" +
		FormatRoleHeader("7", "reviewer", "m") + "\n" +
		"#7 reviewer \xc2\xb7 1 read\n" +
		"#7 reviewer \xc2\xb7 3 turns\n"
	if out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}

func TestStrategyDriverHeartbeatAppliesTracking(t *testing.T) {
	s := fakeStrategy()
	s.DefaultTopLevelRole = "implementor"
	s.Heartbeat = HeartbeatTracking{Kind: func(string) string { return "edit" }}
	var out bytes.Buffer
	w := New(s).NewHeartbeatWriter(&bytes.Buffer{}, "1", &out, RenderOptions{})
	if _, err := w.Write([]byte("model\tm1\ntool\tt1\tEdit\ta.go\nresult\tdone\t0\n")); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if !strings.Contains(out.String(), "edit") {
		t.Errorf("heartbeat output carries no tracked count: %q", out.String())
	}
}

func TestStrategyDriverExtractUsageAfter(t *testing.T) {
	log := writeFakeLog(t,
		"usage\tm1\tmodel-a\t10\t1",
		"usage\tm2\tmodel-b\t20\t2",
		"result\tdone\t50",
	)

	t.Run("SessionTotals take the result event", func(t *testing.T) {
		s := fakeStrategy()
		s.Totals = SessionTotals
		report, _, err := New(s).ExtractUsageAfter(log, nil)
		if err != nil {
			t.Fatalf("ExtractUsageAfter: %v", err)
		}
		if !report.Found || report.Totals.OutputTokens != 50 {
			t.Errorf("report = %+v, want output 50 from the result event", report)
		}
		if len(report.SummedByModel) != 2 {
			t.Errorf("SummedByModel = %+v, want 2 rows", report.SummedByModel)
		}
	})

	t.Run("PerCallTotals sum the usage events", func(t *testing.T) {
		report, _, err := New(fakeStrategy()).ExtractUsageAfter(log, nil)
		if err != nil {
			t.Fatalf("ExtractUsageAfter: %v", err)
		}
		if report.Totals.OutputTokens != 3 || report.Totals.InputTokens != 30 {
			t.Errorf("report = %+v, want 30 in / 3 out summed per call", report)
		}
	})

	t.Run("Heartbeat.Family orders the per-model rows", func(t *testing.T) {
		s := fakeStrategy()
		s.Heartbeat.Family = func(model string) (string, int) {
			if model == "model-b" {
				return "b", 0
			}
			return "a", 1
		}
		report, _, err := New(s).ExtractUsageAfter(log, nil)
		if err != nil {
			t.Fatalf("ExtractUsageAfter: %v", err)
		}
		if len(report.SummedByModel) != 2 || report.SummedByModel[0].Model != "model-b" {
			t.Errorf("SummedByModel = %+v, want model-b first by family rank", report.SummedByModel)
		}
	})

	// SessionTotals matters for the agent section: withSessionOutput must not
	// invent a main-loop row when the agent rows are absent (issue #674).
	for _, totals := range []struct {
		name string
		src  TotalsSource
	}{{"PerCallTotals", PerCallTotals}, {"SessionTotals", SessionTotals}} {
		for _, seam := range []struct {
			name string
			stub func()
			// kept reports that only the stubbed seam's section degraded.
			kept func(usage.Report) bool
			want string
		}{
			{
				"usageByModel failure degrades only the model section",
				func() {
					usageByModel = func(*Log, ModelFamily, TotalsSource) ([]usage.ModelUsage, error) {
						return nil, errors.New("simulated I/O error")
					}
				},
				func(r usage.Report) bool { return r.SummedByModel == nil && r.SummedByAgent != nil },
				"totals and agents kept, models nil",
			},
			{
				"usageByAgent failure degrades only the agent section",
				func() {
					usageByAgent = func(*Log, TotalsSource) ([]usage.AgentUsage, error) {
						return nil, errors.New("simulated I/O error")
					}
				},
				func(r usage.Report) bool { return r.SummedByAgent == nil && r.SummedByModel != nil },
				"totals and models kept, agents nil",
			},
		} {
			t.Run(seam.name+"/"+totals.name, func(t *testing.T) {
				origModel, origAgent := usageByModel, usageByAgent
				t.Cleanup(func() { usageByModel, usageByAgent = origModel, origAgent })
				seam.stub()
				s := fakeStrategy()
				s.Totals = totals.src
				var report usage.Report
				var err error
				stderr := testutil.CaptureStderr(t, func() { report, _, err = New(s).ExtractUsageAfter(log, nil) })
				if !strings.Contains(stderr, log) || !strings.Contains(stderr, "simulated I/O error") {
					t.Errorf("stderr = %q, want it to mention the log path and the error", stderr)
				}
				if err != nil {
					t.Fatalf("ExtractUsageAfter: %v", err)
				}
				if !report.Found || !seam.kept(report) {
					t.Errorf("report = %+v, want %s", report, seam.want)
				}
			})
		}
	}
}

func TestStrategyDriverRenderTranscript(t *testing.T) {
	log := writeFakeLog(t, "text\tm1\thello", "tool\tt1\tBash\tls", "toolres\tt1\tok")
	d := New(fakeStrategy())

	got, err := d.RenderTranscript(log, RenderOptions{TopLevelRole: "reviewer"})
	if err != nil {
		t.Fatalf("RenderTranscript: %v", err)
	}
	if !strings.Contains(got, "[reviewer] hello") || !strings.Contains(got, "[reviewer] Bash(ls)") {
		t.Errorf("transcript = %q, want the caller's role on every line", got)
	}

	got, err = d.RenderTranscript(log, RenderOptions{})
	if err != nil {
		t.Fatalf("RenderTranscript: %v", err)
	}
	if !strings.Contains(got, "["+ImplementorRole+"] hello") {
		t.Errorf("transcript = %q, want the implementor default for an empty role", got)
	}
}

// DefaultTopLevelRole is the heartbeat's alone: a Strategy without one still
// renders the caller's role in the transcript.
func TestStrategyDriverRenderTranscriptIgnoresDefaultTopLevelRole(t *testing.T) {
	s := fakeStrategy()
	s.DefaultTopLevelRole = "heartbeat-only"
	got, err := New(s).RenderTranscript(writeFakeLog(t, "text\tm1\thello"), RenderOptions{TopLevelRole: "reviewer"})
	if err != nil {
		t.Fatalf("RenderTranscript: %v", err)
	}
	if !strings.Contains(got, "[reviewer] hello") {
		t.Errorf("transcript = %q, want [reviewer] hello", got)
	}
}

func TestStrategyDriverResolveExit(t *testing.T) {
	log := writeFakeLog(t, "text\tm1\thi")

	t.Run("nil hook keeps the exit code", func(t *testing.T) {
		for _, code := range []int{0, 1, 137} {
			got, err := New(fakeStrategy()).ResolveExit(log, code)
			if err != nil || got != code {
				t.Errorf("ResolveExit(%d) = %d, %v; want unchanged", code, got, err)
			}
		}
	})

	t.Run("hook decides", func(t *testing.T) {
		s := fakeStrategy()
		var gotPath string
		s.ResolveExit = func(logPath string, exitCode int) (int, error) {
			gotPath = logPath
			return exitCode + 1, nil
		}
		got, err := New(s).ResolveExit(log, 0)
		if err != nil || got != 1 || gotPath != log {
			t.Errorf("ResolveExit = %d, %v (path %q); want 1 via the hook on %q", got, err, gotPath, log)
		}
	})

	t.Run("hook error is returned", func(t *testing.T) {
		s := fakeStrategy()
		want := errors.New("boom")
		s.ResolveExit = func(string, int) (int, error) { return 0, want }
		if _, err := New(s).ResolveExit(log, 0); !errors.Is(err, want) {
			t.Errorf("err = %v, want %v", err, want)
		}
	})
}

func TestStrategyDriverResultText(t *testing.T) {
	// The result event and the last assistant message differ, so each reader
	// gives its own answer.
	log := writeFakeLog(t,
		"text\tm1\tearly prose",
		"result\tthe result\t0",
		"text\tm2\tlate prose",
	)

	cases := []struct {
		name   string
		reader ResultReader
		want   string
	}{
		{"zero value reads result events", ResultEvents, "the result\n"},
		{"LastMessage reads the final assistant message", LastMessage, "late prose\n"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := fakeStrategy()
			s.Result = tc.reader
			got, err := New(s).ResultText(log)
			if err != nil || got != tc.want {
				t.Errorf("ResultText = %q, %v; want %q", got, err, tc.want)
			}
		})
	}

	t.Run("missing log is empty", func(t *testing.T) {
		got, err := New(fakeStrategy()).ResultText(filepath.Join(t.TempDir(), "absent.log"))
		if err != nil || got != "" {
			t.Errorf("ResultText = %q, %v; want empty, nil", got, err)
		}
	})
}

func TestStrategyDriverResultEventRoundTrip(t *testing.T) {
	d := New(fakeStrategy())
	ev, err := d.ResultEvent("all done")
	if err != nil {
		t.Fatalf("ResultEvent: %v", err)
	}
	path := filepath.Join(t.TempDir(), "stream.log")
	if err := os.WriteFile(path, ev, 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := d.ResultText(path)
	if err != nil || got != "all done\n" {
		t.Errorf("ResultText = %q, %v; want %q", got, err, "all done\n")
	}
}

func TestStrategyDriverReadPasses(t *testing.T) {
	s := fakeStrategy()
	s.Totals = SessionTotals
	s.WriteTool = "Write"
	log := writeFakeLog(t,
		"usage\tm1\tmodel-a\t10\t1",
		"tool\tw1\tWrite\tout.txt",
		"toolres\tw1\tok",
		"result\tdone\t7",
	)

	var seen int
	tallies, err := New(s).ReadPasses(log, "out.txt", nil, func(PassLine) { seen++ })
	if err != nil {
		t.Fatalf("ReadPasses: %v", err)
	}
	if seen != 4 {
		t.Errorf("visit saw %d lines, want 4", seen)
	}
	if len(tallies) != 1 {
		t.Fatalf("tallies = %+v, want one", tallies)
	}
	tl := tallies[0]
	if tl.APICalls != 1 || tl.Usage.OutputTokens != 7 || len(tl.Results) != 1 || tl.Results[0] != "done" {
		t.Errorf("tally = %+v, want 1 call, SessionTotals output 7, result done", tl)
	}
	if !tl.Wrote {
		t.Errorf("tally = %+v, want the WriteTool write to out.txt tracked", tl)
	}

	s.WriteTool = ""
	tallies, err = New(s).ReadPasses(log, "out.txt", nil, nil)
	if err != nil || tallies[0].Wrote {
		t.Errorf("empty WriteTool: tallies %+v, err %v; want no write tracked", tallies, err)
	}
}

func TestStrategyDriverSessionFlags(t *testing.T) {
	got, err := New(fakeStrategy()).SessionFlags("initial", "o/r", "12", "/home/agent")
	if err != nil {
		t.Fatal(err)
	}
	if want := (SessionFlag{Flag: "--initial", Value: "o/r|12|/home/agent"}); got != want {
		t.Errorf("SessionFlags = %+v, want %+v", got, want)
	}
}

func TestSessionFlagArgs(t *testing.T) {
	for _, c := range []struct {
		in   SessionFlag
		want []string
	}{
		{SessionFlag{}, nil},
		{SessionFlag{Value: "orphan"}, nil},
		{SessionFlag{Flag: "--bare"}, []string{"--bare"}},
		{SessionFlag{Flag: "--title", Value: "a b"}, []string{"--title", "a b"}},
	} {
		if got := c.in.Args(); !slices.Equal(got, c.want) {
			t.Errorf("%+v.Args() = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestDecodeSessionArgs(t *testing.T) {
	for _, c := range []struct {
		in   string
		want []string
		bad  bool
	}{
		{"", nil, false},
		{" \n", nil, false},
		{`["--title","spindrift a b"]`, []string{"--title", "spindrift a b"}, false},
		{"--session-id abc", nil, true},
		{`{"flag":"x"}`, nil, true},
	} {
		got, err := DecodeSessionArgs([]byte(c.in))
		if (err != nil) != c.bad || !slices.Equal(got, c.want) {
			t.Errorf("DecodeSessionArgs(%q) = %q, %v; want %q, bad=%v", c.in, got, err, c.want, c.bad)
		}
	}
}

func TestEncodeSessionArgsRoundTrips(t *testing.T) {
	for _, argv := range [][]string{
		{"--title", "spindrift o/r 7 two words"},
		{"--session-id", "u-1"},
		nil,
		{},
	} {
		body, err := EncodeSessionArgs(argv)
		if err != nil {
			t.Fatalf("EncodeSessionArgs(%q): %v", argv, err)
		}
		if len(argv) == 0 && body != "" {
			t.Errorf("EncodeSessionArgs(%q) = %q, want an empty file", argv, body)
		}
		got, err := DecodeSessionArgs([]byte(body))
		if err != nil || !slices.Equal(got, argv) {
			t.Errorf("round trip of %q = %q, %v", argv, got, err)
		}
	}
}

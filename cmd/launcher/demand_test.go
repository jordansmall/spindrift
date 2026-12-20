package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/exitcode"
	"spindrift.dev/launcher/internal/forge"
)

// demandFakeContext is a readContext over fc for kind, as newReadContext would
// build it, so a test injects forge fakes without a configured backend.
func demandFakeContext(fc *forge.Fake, kind *dispatchkind.Descriptor) readContext {
	c := applyDispatchKind(baseConfig(), kind)
	return readContext{config: c, issueTracker: fc, codeForge: fc}
}

// demandFakes is a work fake and a research fake, each labelled for its kind.
func demandFakes() (work, research *forge.Fake) {
	return forge.NewFake(testDispatchLabels), forge.NewFake(forge.ResearchDispatchLabels())
}

type demandWire struct {
	V     int `json:"v"`
	Kinds *struct {
		Work     struct{ Ready int } `json:"work"`
		Research struct{ Ready int } `json:"research"`
		Recover  struct{ Ready int } `json:"recover"`
	} `json:"kinds"`
	Error *struct {
		Class   string `json:"class"`
		Message string `json:"message"`
		Reset   string `json:"reset"`
	} `json:"error"`
}

// decodeOneRecord asserts stdout is exactly one JSON line and decodes it.
func decodeOneRecord(t *testing.T, stdout string) demandWire {
	t.Helper()
	if strings.Count(stdout, "\n") != 1 || !strings.HasSuffix(stdout, "\n") {
		t.Fatalf("stdout = %q, want exactly one newline-terminated line", stdout)
	}
	var rec demandWire
	if err := json.Unmarshal([]byte(stdout), &rec); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	return rec
}

func TestDemandReport_CountsReadyIssuesPerKind(t *testing.T) {
	work, research := demandFakes()
	work.SetIssue(forge.Issue{Number: "1", Labels: []string{"ready-for-agent"}})
	work.SetIssue(forge.Issue{Number: "2", Labels: []string{"ready-for-agent"}})
	research.SetIssue(forge.Issue{Number: "3", Labels: []string{"agent-research"}})

	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), &stdout, &stderr)

	if code != int(exitcode.DemandAnswered) {
		t.Fatalf("code = %d, want 0; stderr = %q", code, stderr.String())
	}
	want := `{"v":1,"kinds":{"work":{"ready":2},"research":{"ready":1},"recover":{"ready":0}},"error":null}` + "\n"
	if stdout.String() != want {
		t.Errorf("stdout = %q, want %q", stdout.String(), want)
	}
}

func TestDemandReport_EmptyQueueAnswersZero(t *testing.T) {
	work, research := demandFakes()
	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), &stdout, &stderr)
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	rec := decodeOneRecord(t, stdout.String())
	if rec.Kinds == nil || rec.Kinds.Work.Ready != 0 || rec.Error != nil {
		t.Errorf("record = %+v, want zero counts and no error", rec)
	}
}

func TestDemandReport_ErrorsClassify(t *testing.T) {
	reset := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	tests := []struct {
		name      string
		err       error
		wantCode  exitcode.Demand
		wantClass string
		wantReset string
	}{
		{"rate limit with reset", &forge.RateLimitError{Reset: reset, Err: errors.New("403")}, exitcode.DemandRateLimited, "rate_limited", "2030-01-02T03:04:05Z"},
		{"rate limit without reset", &forge.RateLimitError{}, exitcode.DemandRateLimited, "rate_limited", ""},
		{"bare rate limit sentinel", forge.ErrRateLimit, exitcode.DemandRateLimited, "rate_limited", ""},
		{"auth failure", forge.ErrAuthFailure, exitcode.DemandTracker, "tracker", ""},
		{"generic failure", errors.New("boom"), exitcode.DemandTracker, "tracker", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			work, research := demandFakes()
			work.ListIssuesErr = tt.err
			var stdout, stderr bytes.Buffer
			code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), &stdout, &stderr)

			if code != int(tt.wantCode) {
				t.Fatalf("code = %d, want %d", code, tt.wantCode)
			}
			rec := decodeOneRecord(t, stdout.String())
			if rec.V != 1 || rec.Kinds != nil || rec.Error == nil {
				t.Fatalf("record = %+v, want v=1, no kinds, an error", rec)
			}
			if rec.Error.Class != tt.wantClass || rec.Error.Reset != tt.wantReset || rec.Error.Message == "" {
				t.Errorf("error = %+v, want class %q reset %q and a message", *rec.Error, tt.wantClass, tt.wantReset)
			}
			if strings.Contains(stdout.String(), `"reset"`) != (tt.wantReset != "") {
				t.Errorf("stdout = %q, reset key present iff the forge reported one", stdout.String())
			}
		})
	}
}

func TestDemandReport_ResearchFailureFailsTheRecord(t *testing.T) {
	work, research := demandFakes()
	research.ListIssuesErr = forge.ErrAuthFailure
	var stdout, stderr bytes.Buffer
	code := demandReport(demandFakeContext(work, dispatchkind.Work), demandFakeContext(research, dispatchkind.Research), &stdout, &stderr)
	if code != int(exitcode.DemandTracker) {
		t.Fatalf("code = %d, want %d", code, exitcode.DemandTracker)
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Kinds != nil {
		t.Errorf("kinds = %+v, want absent on failure", rec.Kinds)
	}
}

// A broken Launcher input fails before any verb handler runs, yet demand's
// caller still gets its one config record on stdout.
func TestMainRun_Demand_BrokenInputIsOneConfigRecord(t *testing.T) {
	dir := t.TempDir()
	malformed := filepath.Join(dir, "bad.json")
	if err := os.WriteFile(malformed, []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, path := range map[string]string{
		"unreadable": filepath.Join(dir, "missing.json"),
		"malformed":  malformed,
	} {
		t.Run(name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := mainRunT(t, []string{"--input", path, "demand"}, &stdout, &stderr)
			if code != int(exitcode.DemandConfigInvalid) {
				t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
			}
			rec := decodeOneRecord(t, stdout.String())
			if rec.Kinds != nil || rec.Error == nil || rec.Error.Class != "config" || rec.Error.Message == "" {
				t.Errorf("record = %+v, want a config error with no kinds", rec)
			}
		})
	}
}

func TestMainRun_Demand_ExtraArgumentIsConfigError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := mainRunT(t, []string{"demand", "42"}, &stdout, &stderr)
	if code != int(exitcode.DemandConfigInvalid) {
		t.Fatalf("code = %d, want %d; stderr = %q", code, exitcode.DemandConfigInvalid, stderr.String())
	}
	if rec := decodeOneRecord(t, stdout.String()); rec.Error == nil || rec.Error.Class != "config" {
		t.Errorf("record = %+v, want a config error", rec)
	}
}

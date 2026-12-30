package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"spindrift.dev/launcher/internal/dispatchkind"
	"spindrift.dev/launcher/internal/doctor"
	"spindrift.dev/launcher/internal/forge"
)

// autoMergeFixture is the healthy doctor fixture under MERGE_MODE=mergeMode, so
// every gate before auto-merge in the real gateRegistry passes and a refusal is
// the auto-merge gate's.
func autoMergeFixture(mergeMode string) (*forge.Fake, config) {
	f, c := healthyGoldenFixture()
	c.MergeMode = mergeMode
	return f, c
}

// walkAutoMergeGate walks the real gateRegistry over c and caps, returning the
// reporter's output and the walk's error.
func walkAutoMergeGate(c config, caps forge.Capabilities, mode walkMode) (string, error) {
	var buf bytes.Buffer
	err := walkGateRegistry(gateRegistry, c, caps, io.Discard, doctor.NewReporter(&buf, true), mode)
	return buf.String(), err
}

// TestAutoMergeGate pins the gate's refusals and their text: it holds a launch
// that would land a PR under MERGE_MODE=auto to a repo that allows auto-merge.
func TestAutoMergeGate(t *testing.T) {
	cases := []struct {
		name            string
		codeForge       string
		mergeMethod     string
		autoMergeErr    error
		wantErrContains string
		wantErrOmits    string
		wantErrExact    string
		wantConfig      bool // errLaunchGateConfigInvalid, else connectivity
	}{
		{
			name:            "repo disallows auto-merge — abort",
			wantConfig:      true,
			wantErrContains: `enable "Allow auto-merge" in repo Settings`,
			wantErrOmits:    "merge style",
		},
		{
			name:            "forgejo and repo disallows auto-merge — merge-style remedy",
			codeForge:       "forgejo",
			wantConfig:      true,
			wantErrContains: `enable the "rebase" merge style (MERGE_METHOD) in the repo's settings`,
			wantErrOmits:    "Allow auto-merge",
		},
		{
			name:            "forgejo with MERGE_METHOD=merge — remedy names merge",
			codeForge:       "forgejo",
			mergeMethod:     "merge",
			wantConfig:      true,
			wantErrContains: `enable the "merge" merge style (MERGE_METHOD)`,
			wantErrOmits:    "Allow auto-merge",
		},
		{
			name:            "forgejo with MERGE_METHOD=squash — remedy names squash",
			codeForge:       "forgejo",
			mergeMethod:     "squash",
			wantConfig:      true,
			wantErrContains: `enable the "squash" merge style (MERGE_METHOD)`,
			wantErrOmits:    "Allow auto-merge",
		},
		{
			name:         "CanAutoMerge API error — abort",
			autoMergeErr: fmt.Errorf("gh api graphql: 403 Forbidden"),
			wantErrExact: "MERGE_MODE=auto: auto-merge capability check failed: gh api graphql: 403 Forbidden",
		},
		{
			name:         "CODE_FORGE=git — abort before any CanAutoMerge call",
			codeForge:    "git",
			wantConfig:   true,
			wantErrExact: `MERGE_MODE=auto requires CODE_FORGE=github or forgejo (got "git") — auto-merge is a native PR-forge feature with no meaning off a PR forge; switch to MERGE_MODE=manual or immediate`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fc, c := autoMergeFixture("auto")
			c.MergeMethod = tc.mergeMethod
			if tc.codeForge != "" {
				c.CodeForge = tc.codeForge
			}
			fc.AutoMergeErr = tc.autoMergeErr
			var cf forge.CodeForge = fc
			if tc.codeForge == "git" {
				cf = fc.AsPushOnly()
			}

			out, err := walkAutoMergeGate(c, capsFor(fc, cf), walkEnforce)

			if err == nil {
				t.Fatal("err = nil, want the auto-merge gate's refusal")
			}
			if tc.wantErrContains != "" && !strings.Contains(err.Error(), tc.wantErrContains) {
				t.Errorf("error %q does not contain %q", err.Error(), tc.wantErrContains)
			}
			if tc.wantErrExact != "" && err.Error() != tc.wantErrExact {
				t.Errorf("error %q, want exactly %q", err.Error(), tc.wantErrExact)
			}
			if tc.wantErrOmits != "" && strings.Contains(err.Error(), tc.wantErrOmits) {
				t.Errorf("error %q must not contain %q", err.Error(), tc.wantErrOmits)
			}
			if got := errors.Is(err, errLaunchGateConfigInvalid); got != tc.wantConfig {
				t.Errorf("errors.Is(err, errLaunchGateConfigInvalid) = %v, want %v", got, tc.wantConfig)
			}
			if got := errors.Is(err, doctor.ErrConnectivity); got == tc.wantConfig {
				t.Errorf("errors.Is(err, doctor.ErrConnectivity) = %v, want %v", got, !tc.wantConfig)
			}
			if tc.autoMergeErr != nil && !errors.Is(err, tc.autoMergeErr) {
				t.Errorf("err %v does not wrap the capability check's error", err)
			}
			if want := autoMergeGateName + ": " + err.Error(); !strings.Contains(out, want) {
				t.Errorf("report %q does not carry the stopping gate's finding %q", out, want)
			}
		})
	}
}

// A repo that allows auto-merge passes the whole registry, the auto-merge gate
// last.
func TestAutoMergeGate_AllowedPassesTheWalk(t *testing.T) {
	fc, c := autoMergeFixture("auto")
	fc.AutoMergeAllowed = true
	out, err := walkAutoMergeGate(c, capsFor(fc, fc), walkEnforce)
	if err != nil || !strings.HasSuffix(out, "ok: "+autoMergeGateName+"\n") {
		t.Errorf("out=%q err=%v, want a clean walk ending on the auto-merge gate", out, err)
	}
}

// Every kind that can land a PR is held to the gate under MERGE_MODE=auto; a
// kind that cannot is not, however the repo is set up. Research and Security
// are named because neither lands a PR.
func TestAutoMergeGate_AppliesToKindsThatLandAPR(t *testing.T) {
	walk := func(d *dispatchkind.Descriptor) error {
		fc, c := autoMergeFixture("auto") // auto-merge not allowed
		c.dispatchKind = d
		_, err := walkAutoMergeGate(c, capsFor(fc, fc), walkEnforce)
		return err
	}
	for _, d := range dispatchkind.All {
		t.Run(d.Name, func(t *testing.T) {
			err := walk(d)
			if refused := err != nil; refused != d.LandsPR {
				t.Fatalf("LandsPR=%v but refused=%v (err=%v)", d.LandsPR, refused, err)
			}
			if d.LandsPR && !strings.HasPrefix(err.Error(), "MERGE_MODE=auto: the repo does not allow auto-merge") {
				t.Errorf("refusal %q is not the auto-merge gate's", err)
			}
		})
	}
	for _, d := range []*dispatchkind.Descriptor{dispatchkind.Research, dispatchkind.Security} {
		if err := walk(d); err != nil {
			t.Errorf("%s kind refused under MERGE_MODE=auto: %v", d.Name, err)
		}
	}
}

// Outside MERGE_MODE=auto the gate is inapplicable: no Check call and no
// report line, so doctor never prints "ok" for a check that never ran.
func TestAutoMergeGate_InapplicableLeavesNoReportLine(t *testing.T) {
	for _, mode := range []string{"manual", "immediate"} {
		fc, c := autoMergeFixture(mode)
		out, err := walkAutoMergeGate(c, capsFor(fc, fc), walkReport)
		if err != nil || strings.Contains(out, autoMergeGateName) {
			t.Errorf("MERGE_MODE=%s: out=%q err=%v, want no auto-merge line and no error", mode, out, err)
		}
	}
}

// The gate is a Network gate: a failure stops doctor's report walk, so a later
// network gate is not probed.
func TestAutoMergeGate_FailureStopsTheReportWalk(t *testing.T) {
	ran := false
	later := launchGate{Name: "later", Network: true, Check: func(config, forge.Capabilities, io.Writer) error {
		ran = true
		return nil
	}}
	c := baseConfig()
	c.MergeMode = "auto"
	fc := forge.NewFake()
	var buf bytes.Buffer
	err := walkGateRegistry([]launchGate{autoMergeGate, later}, c, capsFor(fc, fc), io.Discard, doctor.NewReporter(&buf, true), walkReport)
	if err == nil || ran {
		t.Errorf("err=%v ran=%v, want a refusal that stopped the walk", err, ran)
	}
}

// A forge whose Strategy declares no auto-merge remedy gets the bare abort. The
// stub forge is a backendkit Strategy only, not a registered backend, so the
// registry's earlier read-only-capability gate would stop the walk first; the
// gate is walked alone.
func TestAutoMergeGate_ForgeWithNoRemedyHookGetsABareAbort(t *testing.T) {
	fc, c := autoMergeFixture("auto")
	c.CodeForge = "stubforge"
	var buf bytes.Buffer
	err := walkGateRegistry([]launchGate{autoMergeGate}, c, capsFor(fc, fc), io.Discard, doctor.NewReporter(&buf, true), walkEnforce)
	want := "MERGE_MODE=auto: the repo does not allow auto-merge; or switch to MERGE_MODE=manual"
	if err == nil || err.Error() != want {
		t.Errorf("err = %v, want %q", err, want)
	}
}

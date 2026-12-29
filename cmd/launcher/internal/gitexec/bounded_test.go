package gitexec

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestRunBoundedReturnsOutputAndPlainErrors(t *testing.T) {
	out, err := RunBounded(time.Minute, func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "sh", "-c", "echo hi; exit 3")
	})
	var ee *exec.ExitError
	if !errors.As(err, &ee) || strings.Contains(err.Error(), "timed out") {
		t.Fatalf("error = %v, want the bare exit error", err)
	}
	if strings.TrimSpace(string(out)) != "hi" {
		t.Errorf("output = %q, want hi", out)
	}
}

func TestRunBoundedParentDeadlineIsNotReportedAsTheTimeout(t *testing.T) {
	parent, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := runBounded(parent, time.Hour, func(ctx context.Context) *exec.Cmd {
		return exec.CommandContext(ctx, "sleep", "30")
	}, (*exec.Cmd).CombinedOutput)
	if err == nil || strings.Contains(err.Error(), "timed out after") {
		t.Fatalf("error = %v, want the plain exec error, not a timeout", err)
	}
}

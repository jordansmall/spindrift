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

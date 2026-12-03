package gomaxprocs

import (
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
)

func TestBoundDecision(t *testing.T) {
	cases := []struct {
		name, env string
		wantSet   bool
	}{
		{"unset", "", true},
		{"positive wins", "3", false},
		{"zero ignored", "0", true},
		{"negative ignored", "-1", true},
		{"garbage ignored", "many", true},
		{"overflow ignored", "99999999999", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := -1
			bound(func(string) string { return c.env }, func(n int) int { got = n; return 0 })
			if called := got != -1; called != c.wantSet {
				t.Fatalf("setter called = %v, want %v", called, c.wantSet)
			}
			if c.wantSet && got != width {
				t.Fatalf("bound to %d, want %d", got, width)
			}
		})
	}
}

func TestBoundAppliesAndDoesNotLeakToChildren(t *testing.T) {
	prev := runtime.GOMAXPROCS(0)
	t.Cleanup(func() { runtime.GOMAXPROCS(prev) })
	t.Setenv("GOMAXPROCS", "")
	os.Unsetenv("GOMAXPROCS")

	Bound()

	if got := runtime.GOMAXPROCS(0); got != width {
		t.Fatalf("GOMAXPROCS = %d, want %d", got, width)
	}
	out, err := exec.Command("/bin/sh", "-c", "echo ${GOMAXPROCS-unset}").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); got != "unset" {
		t.Fatalf("child saw GOMAXPROCS=%q, want unset", got)
	}
}

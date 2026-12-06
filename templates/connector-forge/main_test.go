package main

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
)

func TestBranchPath(t *testing.T) {
	got, err := branchPath("feat/a,b")
	if err != nil || got != "feat/a,b" {
		t.Fatalf("branchPath = %q, %v; want the comma literal", got, err)
	}
	// The host requires a canonical path: a %2C would set RawPath.
	u, err := url.Parse("https://h/r/branches/" + got)
	if err != nil {
		t.Fatalf("url.Parse: %v", err)
	}
	if u.RawPath != "" {
		t.Errorf("url.Parse RawPath = %q; want empty", u.RawPath)
	}

	for _, branch := range []string{"", ".", "..", "a//b", "a;b"} {
		_, err := branchPath(branch)
		if err == nil || !strings.HasPrefix(err.Error(), fmt.Sprintf("branch %q:", branch)) {
			t.Errorf("branchPath(%q) error = %v; want one naming the branch", branch, err)
		}
	}
}

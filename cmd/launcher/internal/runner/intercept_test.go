package runner

import (
	"strings"
	"testing"
)

func TestInterceptOn(t *testing.T) {
	if (Intercept{}).On() {
		t.Error("zero Intercept is Config Binding, want Off")
	}
	if !(Intercept{RouteHosts: []string{"api.example.com"}}).On() {
		t.Error("Intercept with a route host want On")
	}
}

func TestInterceptValidate(t *testing.T) {
	for _, h := range []string{"api.example.com", "localhost", "a-b.c1.example", "x"} {
		if err := (Intercept{RouteHosts: []string{h}}).Validate(); err != nil {
			t.Errorf("Validate(%q) = %v, want nil", h, err)
		}
	}
	if err := (Intercept{}).Validate(); err != nil {
		t.Errorf("zero Intercept Validate = %v, want nil", err)
	}
	for _, h := range []string{"", " ", "a b", "a:443", "a/b", "-a.com", "a-.com", "a..com", "a.com.", "a\n127.0.0.1 evil", "*.example.com", "ü.example.com", strings.Repeat("a", 64) + ".com"} {
		err := (Intercept{RouteHosts: []string{"ok.example.com", h}}).Validate()
		if err == nil {
			t.Errorf("Validate(%q) = nil, want error", h)
			continue
		}
		if !strings.Contains(err.Error(), "route host") {
			t.Errorf("Validate(%q) = %q, want it to name the route host", h, err)
		}
	}
}

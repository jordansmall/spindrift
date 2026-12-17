package connectorhost_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"spindrift.dev/launcher/internal/connectorhost"
)

func TestCallEchoRoundTrips(t *testing.T) {
	t.Parallel()
	c, err := load(t, "call.wasm")
	if err != nil {
		t.Fatal(err)
	}
	in := map[string]any{"a": []any{1.0, "two"}, "b": map[string]any{"c": true}}
	var out map[string]any
	if err := c.Call(context.Background(), "echo", in, &out); err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(out) != fmt.Sprint(in) {
		t.Errorf("echo = %v, want %v", out, in)
	}
}

func TestCallNilResultIgnoresResponse(t *testing.T) {
	c, err := load(t, "call.wasm")
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Call(context.Background(), "echo", "x", nil); err != nil {
		t.Fatal(err)
	}
}

// Compiled, because the interpreter spends ~3 s of guest work echoing 1 MiB,
// which a starved runner stretched past even the request's scaled budget; the
// host's side of the exchange is the same on either engine, and
// TestDriverDecodesALargeLineWithoutWedging holds the interpreter to its budget.
func TestCallLargePayload(t *testing.T) {
	t.Parallel()
	c, err := connectorhost.LoadCompiled(context.Background(), fixture(t, "call.wasm"), sharedCache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	in := strings.Repeat("x", 1<<20)
	var out string
	if err := c.Call(context.Background(), "echo", in, &out); err != nil {
		t.Fatal(err)
	}
	if out != in {
		t.Errorf("echoed %d bytes, want %d", len(out), len(in))
	}
}

func TestCallErrors(t *testing.T) {
	c, err := load(t, "call.wasm")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ method, want string }{
		{"fail", "fixture failure"},
		{"nope", `unknown method "nope"`},
	} {
		err := c.Call(context.Background(), tc.method, nil, nil)
		if !errors.Is(err, connectorhost.ErrCall) {
			t.Errorf("%s: err = %v, want ErrCall", tc.method, err)
		} else if !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: err = %q, want it to contain %q", tc.method, err, tc.want)
		}
	}
}

func TestCallConcurrent(t *testing.T) {
	c, err := load(t, "call.wasm")
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := range 16 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var out int
			if err := c.Call(context.Background(), "echo", i, &out); err != nil || out != i {
				t.Errorf("echo(%d) = %d, %v", i, out, err)
			}
		}()
	}
	wg.Wait()
}

func TestCallErrorClass(t *testing.T) {
	c, err := load(t, "call.wasm")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		method string
		want   connectorhost.Class
	}{
		{"fail", connectorhost.Permanent},
		{"failTransient", connectorhost.Transient},
		{"nope", connectorhost.Permanent},
	} {
		err := c.Call(context.Background(), tc.method, nil, nil)
		var ce *connectorhost.CallError
		if !errors.Is(err, connectorhost.ErrCall) || !errors.As(err, &ce) {
			t.Fatalf("%s: err = %v, want ErrCall holding a *CallError", tc.method, err)
		}
		if ce.Class != tc.want || connectorhost.ErrorClass(err) != tc.want {
			t.Errorf("%s: class = %q, want %q", tc.method, ce.Class, tc.want)
		}
	}
	if err := c.Call(context.Background(), "echo", "x", nil); err != nil {
		t.Errorf("Connector unusable after reported errors: %v", err)
	}
}

func TestErrorClassHostSideIsEmpty(t *testing.T) {
	if got := connectorhost.ErrorClass(connectorhost.ErrBudget); got != "" {
		t.Errorf("ErrorClass(ErrBudget) = %q, want empty", got)
	}
}

func TestReportedErrorDefaultsToPermanent(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       connectorhost.Class
	}{
		{"0.2 envelope, no class", `{"error":"boom"}`, connectorhost.Permanent},
		{"unknown class", `{"error":"boom","class":"exploded"}`, connectorhost.Permanent},
		{"empty class", `{"error":"boom","class":""}`, connectorhost.Permanent},
		{"known class", `{"error":"boom","class":"auth"}`, connectorhost.Auth},
		{"not-mergeable class", `{"error":"boom","class":"not-mergeable"}`, connectorhost.NotMergeable},
		{"permission-denied class", `{"error":"boom","class":"permission-denied"}`, connectorhost.PermissionDenied},
		{"not-enabled class", `{"error":"boom","class":"not-enabled"}`, connectorhost.NotEnabled},
	} {
		if got := connectorhost.ErrorClass(connectorhost.ReportedError(tc.body)); got != tc.want {
			t.Errorf("%s: class = %q, want %q", tc.name, got, tc.want)
		}
	}
}

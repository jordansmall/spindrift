package promptassembly

import "testing"

// TestGatesSignalCarrierBase: only the literal "socket" selects
// SIGNAL_CARRIER_SOCKET. Empty stays on the log arm deliberately: it only
// arrives from an older host launcher, even though the schema default is now
// socket.
func TestGatesSignalCarrierBase(t *testing.T) {
	cases := []struct {
		name          string
		signalCarrier string
		wantSocket    bool
	}{
		{name: "empty falls to log", signalCarrier: "", wantSocket: false},
		{name: "log explicit", signalCarrier: "log", wantSocket: false},
		{name: "socket", signalCarrier: "socket", wantSocket: true},
		{name: "unknown value falls to log", signalCarrier: "bogus", wantSocket: false},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			got := Gates(Env{SignalCarrier: tc.signalCarrier})
			if got["SIGNAL_CARRIER_SOCKET"] != tc.wantSocket {
				t.Errorf("Gates(SignalCarrier=%q)[SIGNAL_CARRIER_SOCKET] = %v, want %v", tc.signalCarrier, got["SIGNAL_CARRIER_SOCKET"], tc.wantSocket)
			}
		})
	}
}

// TestGatesSignalCarrierConjunctions: each pair member is on exactly when its
// base gate is on and the carrier matches.
func TestGatesSignalCarrierConjunctions(t *testing.T) {
	cases := []struct {
		base string
		env  Env
	}{
		{
			base: "FILER_FILE_RELAY",
			env:  Env{FilerEnabled: true},
		},
	}
	for _, tc := range cases {
		tc := tc
		t.Run(tc.base+"/base on, log", func(t *testing.T) {
			e := tc.env
			e.SignalCarrier = "log"
			got := Gates(e)
			if !got[tc.base] {
				t.Fatalf("Gates(...)[%q] = false, want true (test fixture bug: base gate not actually on)", tc.base)
			}
			if !got[tc.base+"_LOG"] {
				t.Errorf("Gates(...)[%q] = false, want true", tc.base+"_LOG")
			}
			if got[tc.base+"_SOCKET"] {
				t.Errorf("Gates(...)[%q] = true, want false", tc.base+"_SOCKET")
			}
		})
		t.Run(tc.base+"/base on, socket", func(t *testing.T) {
			e := tc.env
			e.SignalCarrier = "socket"
			got := Gates(e)
			if !got[tc.base] {
				t.Fatalf("Gates(...)[%q] = false, want true (test fixture bug: base gate not actually on)", tc.base)
			}
			if got[tc.base+"_LOG"] {
				t.Errorf("Gates(...)[%q] = true, want false", tc.base+"_LOG")
			}
			if !got[tc.base+"_SOCKET"] {
				t.Errorf("Gates(...)[%q] = false, want true", tc.base+"_SOCKET")
			}
		})
	}

	// base gate off: both members must be off regardless of carrier, per the
	// design's no-inverseOf note (both members off whenever the base is off).
	offCases := []struct {
		name string
		base string
		env  Env
	}{
		{name: "FILER_FILE_RELAY off", base: "FILER_FILE_RELAY", env: Env{FilerEnabled: false}},
	}
	for _, tc := range offCases {
		tc := tc
		for _, carrier := range []string{"log", "socket"} {
			t.Run(tc.name+"/"+carrier, func(t *testing.T) {
				e := tc.env
				e.SignalCarrier = carrier
				got := Gates(e)
				if got[tc.base] {
					t.Fatalf("Gates(...)[%q] = true, want false (test fixture bug: base gate should be off)", tc.base)
				}
				if got[tc.base+"_LOG"] {
					t.Errorf("Gates(...)[%q] = true, want false", tc.base+"_LOG")
				}
				if got[tc.base+"_SOCKET"] {
					t.Errorf("Gates(...)[%q] = true, want false", tc.base+"_SOCKET")
				}
			})
		}
	}
}

package connectorhost_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"spindrift.dev/launcher/internal/connectorhost"
	"spindrift.dev/launcher/internal/driver/driverkit"
)

func TestLimitsForScalesWithTheRequest(t *testing.T) {
	budget, memory, output := connectorhost.LimitsFor(0)
	if budget != connectorhost.CallBudget || memory != connectorhost.MemoryCapBytes || output != connectorhost.MaxOutput {
		t.Fatalf("LimitsFor(0) = %v, %d, %d, want the bases", budget, memory, output)
	}
	const mib = 1 << 20
	budget, memory, output = connectorhost.LimitsFor(mib)
	if want := connectorhost.CallBudget + connectorhost.BudgetPerMiB; budget != want {
		t.Errorf("budget at 1 MiB = %v, want %v", budget, want)
	}
	if want := uint64(connectorhost.MemoryCapBytes + mib*connectorhost.MemoryPerRequestByte); memory != want {
		t.Errorf("memory at 1 MiB = %d, want %d", memory, want)
	}
	if want := uint64(connectorhost.MaxOutput + mib*connectorhost.OutputPerRequestByte); output != want {
		t.Errorf("output at 1 MiB = %d, want %d", output, want)
	}
}

// CallBudget is the same constant the seam reads, so the test above cannot see
// it change: pin production's 5 s as a literal, through what a load gets.
func TestProductionCallBudgetIsFiveSeconds(t *testing.T) {
	if budget, _, _ := connectorhost.LimitsFor(0); budget != 5*time.Second {
		t.Fatalf("production call budget = %v, want 5s", budget)
	}
}

func TestCallBudgetForTestIsRefusedOutsideATestBinary(t *testing.T) {
	if _, err := connectorhost.SetCallBudgetIn(time.Minute, false); err == nil {
		t.Fatal("setting the call budget outside a test binary succeeded")
	}
	if budget, _, _ := connectorhost.LimitsFor(0); budget != connectorhost.CallBudget {
		t.Fatalf("base call budget after a refused set = %v, want %v", budget, connectorhost.CallBudget)
	}
	restore := connectorhost.CallBudgetForTest(time.Minute)
	if budget, _, _ := connectorhost.LimitsFor(0); budget != time.Minute {
		restore()
		t.Fatalf("base call budget in a test binary = %v, want 1m", budget)
	}
	restore()
	if budget, _, _ := connectorhost.LimitsFor(0); budget != connectorhost.CallBudget {
		t.Fatalf("base call budget after restore = %v, want %v", budget, connectorhost.CallBudget)
	}
}

// A correct Connector's decode time grows with the line, so a line the launcher
// legally reads (logscan takes up to 4 MiB) must not trip the base call budget
// and close the Connector under every later line.
func TestDriverDecodesALargeLineWithoutWedging(t *testing.T) {
	t.Parallel()
	s := strategy(t, "driver.wasm")
	d := s.NewDecoder()
	line := strings.Repeat("a", 2<<20)
	start := time.Now()
	evs := d(line)
	t.Logf("decoded 2 MiB in %v", time.Since(start))
	if len(evs) != 1 || evs[0].Kind != driverkit.KindText || evs[0].Text != "1:"+line {
		t.Fatalf("decode of a 2 MiB line = %d events, want one text event", len(evs))
	}
	if evs := d("y"); len(evs) != 1 || evs[0].Kind != driverkit.KindText || evs[0].Text != "2:y" {
		t.Fatalf("decode after the large line = %+v, want text 2:y", evs)
	}
}

// The guest is a Go wasip1 reactor that never finishes a GC cycle on its own,
// so the SDK must collect between connector_calls, or a long log decoded on one
// Connector grows past the memory cap and every later line goes undecoded.
//
// To show a missing reclaim within a few MiB, the guest runs with GOGC=off
// under a cap just above what the reclaim needs, so only the SDK's runtime.GC()
// ever collects. That proves the explicit reclaim bounds the heap; it does not
// exercise the production default, GOGC on, where a background cycle starts but
// never finishes. The reclaim fires every reclaimCalls calls or reclaimBytes
// (sdk/connector/reclaim.go), so 4 KiB lines pile up about 1 MiB of requests
// between collections and 1 MiB batches about 4 MiB: each shape gets its own
// base cap (a 1 MiB batch call runs under about 40 MiB, the cap plus 16 times
// the request), and a cap too low fails even a reclaiming guest. Each total
// runs past the first reclaim plus the traffic a guest that never collects
// again survives, so a collect-once regression fails too.
func TestDriverDecodesALongRunWithoutExhaustingMemory(t *testing.T) {
	t.Cleanup(connectorhost.SetGuestEnv(map[string]string{"GOGC": "off"}))
	line := strings.Repeat("a", 4<<10)
	// The cap goes in before the load: applyLimits only raises the guest's
	// allocator ceiling, so a cap lowered after the load never takes effect.
	load := func(t *testing.T, memoryCap uint64) (*connectorhost.Connector, driverkit.Strategy) {
		t.Helper()
		t.Cleanup(connectorhost.SetMemoryCap(memoryCap))
		c, err := connectorhost.LoadCompiled(context.Background(), fixture(t, "driver.wasm"), sharedCache)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close(context.Background()) })
		s, err := c.DriverStrategy()
		if err != nil {
			t.Fatal(err)
		}
		return c, s
	}
	t.Run("line by line", func(t *testing.T) {
		const total = 11 << 18
		c, s := load(t, 14<<20)
		d := s.NewDecoder()
		sent := 0
		for i := 1; sent < total; i++ {
			evs := d(line)
			if err := c.Err(); err != nil {
				t.Fatalf("call %d after %d MiB: Connector unusable: %v", i, sent>>20, err)
			}
			if len(evs) != 1 {
				t.Fatalf("call %d after %d MiB: %d events, want 1", i, sent>>20, len(evs))
			}
			sent += len(line)
		}
	})
	t.Run("1 MiB batches", func(t *testing.T) {
		const total = 10 << 20
		c, s := load(t, 24<<20)
		d := s.NewBatchDecoder()
		batch := make([]string, (1<<20)/len(line)) // the shadow's flushBytes
		for i := range batch {
			batch[i] = line
		}
		sent := 0
		for i := 1; sent < total; i++ {
			res := d(batch)
			if err := c.Err(); err != nil {
				t.Fatalf("call %d after %d MiB: Connector unusable: %v", i, sent>>20, err)
			}
			if len(res) != len(batch) {
				t.Fatalf("call %d after %d MiB: %d results for %d lines", i, sent>>20, len(res), len(batch))
			}
			sent += len(batch) * len(line)
		}
	})
}

// The guest's encoder writes each of <, > and & as a 6-byte \u00XX escape, so a
// correct decode of such a line answers with about 6 times the line, past the
// base cap. The host sends the line raw, so the request stays near 1.5 MiB.
func TestDriverDecodeOutputMayExceedTheBaseCap(t *testing.T) {
	t.Parallel()
	c, err := connectorhost.LoadCompiled(context.Background(), fixture(t, "driver.wasm"), sharedCache)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close(context.Background()) })
	s, err := c.DriverStrategy()
	if err != nil {
		t.Fatal(err)
	}
	line := strings.Repeat("<>&", 512<<10) // 1.5 MiB; its response is ~9 MB
	evs := s.NewDecoder()(line)
	if len(evs) != 1 || evs[0].Kind != driverkit.KindText || evs[0].Text != "1:"+line {
		t.Fatalf("decode = %d events, want one text event", len(evs))
	}
}

// Memory the guest grew for one large call stays grown, so a later small call's
// ceiling must not fall below it: the guest's allocator would then be refused
// even one page and the Connector marked dead.
func TestSmallCallAfterALargeOneKeepsItsGrowth(t *testing.T) {
	const resp = `{"result":5}`
	hs, fns := connectorFns(nil, allocOff, respOff<<32|int64(len(resp)))
	// connector_alloc(n) grows memory by (n>>12)+1 pages, about the 16 bytes per
	// request byte limitsFor allows, traps if the grow failed, and returns the
	// first new page. The parameter is reused as the local holding the grow result.
	fns[fnAlloc].body = []byte{
		0x20, 0x00, 0x41, 12, 0x76, 0x41, 1, 0x6a, // local.get 0; i32.const 12; i32.shr_u; i32.const 1; i32.add
		0x40, 0x00, 0x21, 0x00, // memory.grow; local.set 0
		0x20, 0x00, 0x41, 1, 0x6a, 0x45, 0x04, 0x40, unreachable, 0x0b, // trap if the grow returned -1
		0x20, 0x00, 0x41, 16, 0x74, // local.get 0; i32.const 16; i32.shl
	}
	c := loadWasm(t, guestModule(nil, []dataSeg{{0, hs}, {respOff, []byte(resp)}}, fns...))
	var out int
	if err := c.Call(context.Background(), "m", strings.Repeat("a", 4<<20+512<<10), &out); err != nil {
		t.Fatalf("large call: %v", err)
	}
	if err := c.Call(context.Background(), "m", nil, &out); err != nil || out != 5 {
		t.Fatalf("small call after the large one = %d, %v, want 5", out, err)
	}
}

// The host refuses an oversized request before the guest sees it, so the
// Connector is still usable and its scaled limits stay bounded.
func TestRequestOverMaxRequestIsRefusedAndTheConnectorSurvives(t *testing.T) {
	c := loadWasm(t, answeringGuest(nil, `{"result":5}`))
	start := time.Now()
	err := c.Call(context.Background(), "m", strings.Repeat("a", connectorhost.MaxRequest), nil)
	if !errors.Is(err, connectorhost.ErrCall) || !errors.Is(err, connectorhost.ErrRequestTooLarge) {
		t.Fatalf("oversized call = %v, want ErrCall and ErrRequestTooLarge", err)
	}
	assertOnlySentinel(t, err, connectorhost.ErrRequestTooLarge)
	if d := time.Since(start); d > connectorhost.CallBudget {
		t.Errorf("refusal took %v, want it before the guest runs", d)
	}
	var out int
	if err := c.Call(context.Background(), "m", nil, &out); err != nil || out != 5 {
		t.Fatalf("call after the refusal = %d, %v, want 5", out, err)
	}
}

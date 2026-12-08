package motordriver

import (
	"testing"
	"time"
)

func withResetClampEnabled(t *testing.T, enabled bool) {
	old := resetClampEnabled
	resetClampEnabled = func(string) bool { return enabled }
	t.Cleanup(func() { resetClampEnabled = old })
}

func TestHoldClampOnReset(t *testing.T) {
	withResetClampEnabled(t, true)
	d := &MasterDevice{Name: "A", PdoDigOutReady: true}

	d.desiredDigOutVal.Store(breakBit)
	if !holdClampOnReset(d) {
		t.Fatal("clamp commanded + cl_dl=1: must hold clamp")
	}
	d.desiredDigOutVal.Store(0)
	if holdClampOnReset(d) {
		t.Fatal("table declamped: nothing to hold")
	}
	d.desiredDigOutVal.Store(breakBit)
	resetClampEnabled = func(string) bool { return false }
	if holdClampOnReset(d) {
		t.Fatal("cl_dl=0: no clamp handling on reset")
	}
}

// The reported bug: Reset on a clamped, servo-off table turned the servo on.
func TestForceServoCycle_ClampedTableStaysServoOff(t *testing.T) {
	pdoActive.Store(true)
	t.Cleanup(func() { pdoActive.Store(false) })
	withResetClampEnabled(t, true)

	d := &MasterDevice{Name: "A", PdoRxReady: true, PdoDigOutReady: true}
	d.desiredDigOutVal.Store(breakBit | 0x00010000)
	d.pdoShutdownActive.Store(true)
	d.PDOStatus.Store(0x0221) // Ready To Switch On (clamped idle)

	start := time.Now()
	forceServoCycle([]*MasterDevice{d})

	if !d.pdoShutdownActive.Load() {
		t.Fatal("reset must keep a clamped table's servo OFF")
	}
	if d.pdoForcedServoCycleActive.Load() {
		t.Fatal("no servo cycle for a clamped table")
	}
	if d.desiredDigOutVal.Load()&breakBit == 0 {
		t.Fatal("clamp output must stay ON")
	}
	if time.Since(start) > 50*time.Millisecond {
		t.Fatal("held-clamped drive should be skipped immediately")
	}
}

func TestForceServoCycle_DeclampedTableStillEnabled(t *testing.T) {
	pdoActive.Store(true)
	t.Cleanup(func() { pdoActive.Store(false) })
	withResetClampEnabled(t, true)

	d := &MasterDevice{Name: "A", PdoRxReady: true, PdoDigOutReady: true}
	d.pdoShutdownActive.Store(true)
	d.PDOStatus.Store(0x0637) // already enabled
	forceServoCycle([]*MasterDevice{d})
	if d.pdoShutdownActive.Load() {
		t.Fatal("declamped table: reset behaves as before (shutdown cleared)")
	}
}

func TestHeldClampStateOK(t *testing.T) {
	ok := []uint16{0x0221, 0x0223, 0x0637}
	bad := []uint16{0x0240, 0x0208, 0x0617}
	for _, sw := range ok {
		if !heldClampStateOK(sw) {
			t.Errorf("0x%04X should be OK", sw)
		}
	}
	for _, sw := range bad {
		if heldClampStateOK(sw) {
			t.Errorf("0x%04X should not be OK", sw)
		}
	}
}

// Err 87 was not cleared by Reset on a held-clamped table: the Shutdown
// controlword overwrote the fault reset every cycle.
func TestHeldOffControlword_FaultResetWins(t *testing.T) {
	a6 := A6Minas{}
	if cw := heldOffControlword(0x06B8, true, a6); cw != a6.FaultResetControlword() {
		t.Fatalf("faulted + reset requested: want fault reset 0x%04X, got 0x%04X", a6.FaultResetControlword(), cw)
	}
	if cw := heldOffControlword(0x06B8, false, a6); cw != 0x0006 {
		t.Fatalf("faulted, no reset requested: want shutdown 0x0006, got 0x%04X", cw)
	}
	// Fault cleared (Switch On Disabled / Ready To Switch On): servo stays off.
	for _, sw := range []uint16{0x0240, 0x0221} {
		if cw := heldOffControlword(sw, true, a6); cw != 0x0006 {
			t.Fatalf("sw=0x%04X after fault reset: want shutdown 0x0006, got 0x%04X", sw, cw)
		}
	}
	// Quick Stop Active keeps its existing handling.
	if cw := heldOffControlword(0x0607, false, a6); cw != 0x0000 {
		t.Fatalf("quick stop active: want 0x0000, got 0x%04X", cw)
	}
}

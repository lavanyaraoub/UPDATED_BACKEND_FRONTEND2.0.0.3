// NOTE: deliberately untagged. The `unit`-tagged motordriver test files do not
// currently compile (drive_power_test.go calls an undefined setDirection), so a
// tagged test here could not run. This file depends only on production code.

package motordriver

import (
	"errors"
	"testing"
	"time"

	"EtherCAT/channels"
)

// While the emergency latch is set, every motion entry point must refuse to
// start, before touching the drive. Reset releases it.

func TestEmergencyGate_RunPositionMoveRejected(t *testing.T) {
	channels.ClearEmergency()
	t.Cleanup(channels.ClearEmergency)
	channels.TriggerEmergency()

	err := runPositionMove(&MasterDevice{}, positionMove{relative: true, value: 2700000, kind: "ABS"})
	if !errors.Is(err, errEmergencyActive) {
		t.Fatalf("runPositionMove during emergency = %v, want errEmergencyActive", err)
	}
}

func TestEmergencyGate_ManualJogRejected(t *testing.T) {
	channels.ClearEmergency()
	t.Cleanup(channels.ClearEmergency)
	channels.TriggerEmergency()

	err := ManualJog(&MasterDevice{}, 1)
	if !errors.Is(err, errEmergencyActive) {
		t.Fatalf("ManualJog during emergency = %v, want errEmergencyActive", err)
	}
}

func TestEmergencyGate_ClearedLatchDoesNotShortCircuit(t *testing.T) {
	channels.ClearEmergency()
	// With the latch clear the call proceeds to the normal PDO-ready check
	// and fails for that (unrelated) reason, not because of the gate.
	err := runPositionMove(&MasterDevice{}, positionMove{relative: true, value: 1, kind: "ABS"})
	if errors.Is(err, errEmergencyActive) {
		t.Fatal("gate must not trigger when no emergency is latched")
	}
}

// ─── Quick Stop recovery ──────────────────────────────────────────────────
// The emergency stop leaves the drive in Quick Stop Active (0x605A = 6). The
// state machine must be able to leave that state again after Reset.

func TestCia402_QuickStopActive_EnablesOperation(t *testing.T) {
	opEnabled := true
	cw := cia402NextControlword(0x0007, &opEnabled, false, nil)
	if cw != 0x000F {
		t.Fatalf("controlword in Quick Stop Active = 0x%04X, want 0x000F (Enable Operation)", cw)
	}
	if opEnabled {
		t.Fatal("Quick Stop Active is not Operation Enabled")
	}
}

func TestCia402_ExistingTransitionsUnchanged(t *testing.T) {
	cases := []struct {
		status uint16
		want   uint16
		opEn   bool
	}{
		{0x0000, 0x0006, false},
		{0x0040, 0x0006, false},
		{0x0021, 0x0007, false},
		{0x0023, 0x000F, false},
		{0x0027, 0x000F, true},
		{0x0001, 0x0006, false}, // unknown state: unchanged default
	}
	for _, c := range cases {
		opEnabled := false
		if got := cia402NextControlword(c.status, &opEnabled, false, nil); got != c.want || opEnabled != c.opEn {
			t.Errorf("status 0x%04X: cw=0x%04X opEnabled=%v, want cw=0x%04X opEnabled=%v",
				c.status, got, opEnabled, c.want, c.opEn)
		}
	}
}

func TestShutdownControlword_FromQuickStopActiveUsesDisableVoltage(t *testing.T) {
	if got := shutdownControlword(0x0007); got != 0x0000 {
		t.Fatalf("shutdown cw from Quick Stop Active = 0x%04X, want 0x0000", got)
	}
	// The mask ignores bits outside 0x006F (e.g. target-reached bit 10).
	if got := shutdownControlword(0x0407); got != 0x0000 {
		t.Fatalf("shutdown cw from 0x0407 = 0x%04X, want 0x0000", got)
	}
	for _, st := range []uint16{0x0027, 0x0023, 0x0021, 0x0040} {
		if got := shutdownControlword(st); got != 0x0006 {
			t.Errorf("shutdown cw from 0x%04X = 0x%04X, want 0x0006", st, got)
		}
	}
}

// ─── Reset after an emergency stop ────────────────────────────────────────
// forceServoCycle must recover a drive left in Quick Stop Active by waiting
// for Enable Operation, not by cycling the servo (which does not leave that
// state and needed a second Reset press).

func TestForceServoCycle_QuickStopActive_RecoversWithoutServoCycle(t *testing.T) {
	pdoActive.Store(true)
	t.Cleanup(func() { pdoActive.Store(false) })

	d := &MasterDevice{PdoRxReady: true}
	d.PDOStatus.Store(0x0617) // Quick Stop Active

	// The cyclic task answers Enable Operation after ~40 ms.
	go func() {
		time.Sleep(40 * time.Millisecond)
		d.PDOStatus.Store(0x0637)
	}()

	// The servo-cycle flag must never be raised on this path.
	cycled := make(chan struct{}, 1)
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
				if d.pdoForcedServoCycleActive.Load() {
					select {
					case cycled <- struct{}{}:
					default:
					}
				}
				time.Sleep(time.Millisecond)
			}
		}
	}()

	start := time.Now()
	forceServoCycle([]*MasterDevice{d})
	elapsed := time.Since(start)
	close(stop)

	if elapsed > 150*time.Millisecond {
		t.Fatalf("forceServoCycle took %v, want ~40 ms (it should wait for Enable Operation, not cycle the servo)", elapsed)
	}
	select {
	case <-cycled:
		t.Fatal("servo cycle was started although Quick Stop Active recovers via Enable Operation")
	default:
	}
}

func TestForceServoCycle_AlreadyOperationEnabled_ReturnsImmediately(t *testing.T) {
	pdoActive.Store(true)
	t.Cleanup(func() { pdoActive.Store(false) })

	d := &MasterDevice{PdoRxReady: true}
	d.PDOStatus.Store(0x0637)
	start := time.Now()
	forceServoCycle([]*MasterDevice{d})
	if time.Since(start) > 50*time.Millisecond {
		t.Fatalf("forceServoCycle on an Operation Enabled drive took %v, want immediate", time.Since(start))
	}
}

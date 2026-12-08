package motordriver

import (
	"testing"

	channels "EtherCAT/channels"
)

func newAlarmOutDev(mask uint32, onWhenHealthy bool) *MasterDevice {
	d := &MasterDevice{Name: "A", PdoDigOutReady: true}
	d.Device.AlarmOutputMask = mask
	d.Device.AlarmOutputOnWhenHealthy = onWhenHealthy
	d.desiredDigOutMask.Store(0xFFFFFFFF)
	d.desiredDigOutVal.Store(0x00000002) // brake bit set; must survive
	return d
}

func withPDOActive(t *testing.T) {
	prev := pdoActive.Load()
	pdoActive.Store(true)
	t.Cleanup(func() {
		pdoActive.Store(prev)
		channels.NoteAlarm("No Alarms")
		alarmOutputLast.Delete("A")
	})
}

func TestAlarmOutput_DisabledLeavesEverythingAlone(t *testing.T) {
	withPDOActive(t)
	d := newAlarmOutDev(0, true)
	channels.NoteAlarm("clamping error")
	if got := updateAlarmOutput(d, false); got != false {
		t.Fatal("disabled output must return the drive fault lamp unchanged")
	}
	if d.desiredDigOutVal.Load() != 0x2 {
		t.Fatal("disabled output must not touch 0x60FE")
	}
}

func TestAlarmOutput_HealthyOnPolarity(t *testing.T) {
	withPDOActive(t)
	const bit = uint32(0x00020000)
	d := newAlarmOutDev(bit, true)

	channels.NoteAlarm("No Alarms")
	if lamp := updateAlarmOutput(d, false); lamp {
		t.Fatal("lamp should be off when healthy")
	}
	if d.desiredDigOutVal.Load() != bit|0x2 {
		t.Fatalf("healthy: output should be ON, got 0x%08X", d.desiredDigOutVal.Load())
	}

	channels.NoteAlarm("clamping error")
	if lamp := updateAlarmOutput(d, false); !lamp {
		t.Fatal("lamp should show the HMI alarm")
	}
	if d.desiredDigOutVal.Load() != 0x2 {
		t.Fatalf("alarm: output should be OFF and brake kept, got 0x%08X", d.desiredDigOutVal.Load())
	}
}

func TestAlarmOutput_ActiveOnAlarmPolarityAndDriveFault(t *testing.T) {
	withPDOActive(t)
	const bit = uint32(0x00020000)
	d := newAlarmOutDev(bit, false)
	channels.NoteAlarm("No Alarms")

	updateAlarmOutput(d, false)
	if d.desiredDigOutVal.Load()&bit != 0 {
		t.Fatal("healthy: output should be OFF")
	}
	d.PDOStatus.Store(0x0008) // drive fault bit
	if !updateAlarmOutput(d, true) {
		t.Fatal("drive fault must count as alarm")
	}
	if d.desiredDigOutVal.Load()&bit == 0 {
		t.Fatal("drive fault: output should be ON")
	}
}

func TestAlarmOutput_ReassertedAfterOutputWordRewritten(t *testing.T) {
	withPDOActive(t)
	const bit = uint32(0x00020000)
	d := newAlarmOutDev(bit, true)
	channels.NoteAlarm("No Alarms")
	updateAlarmOutput(d, false)

	// Fault reset: narrow mask window — must not fight it.
	d.desiredDigOutMask.Store(0x2)
	d.desiredDigOutVal.Store(0x2)
	updateAlarmOutput(d, false)
	if d.desiredDigOutMask.Load() != 0x2 {
		t.Fatal("must not widen the mask during the fault-reset window")
	}
	// Reset done: full mask, our bit dropped — must be re-asserted.
	d.desiredDigOutMask.Store(0xFFFFFFFF)
	updateAlarmOutput(d, false)
	if d.desiredDigOutVal.Load() != bit|0x2 {
		t.Fatalf("output not re-asserted, got 0x%08X", d.desiredDigOutVal.Load())
	}
}

package motordriver

import (
	"fmt"
	"sync"

	channels "EtherCAT/channels"
	logger "EtherCAT/logger"
)

// Alarm output to the CNC (ALM_OUT).
//
// Before this change, the "ALM OUT" lamp on the HMI was only the drive fault
// bit (statusword bit 3) and the physical ALM wire to the CNC was switched by
// the drive firmware itself, so it only reacted to drive faults. Alarms raised
// by the software (clamp/declamp failure, RS232, ECS, limits, emergency ...)
// never reached the CNC.
//
// When device-configuration.yml sets alarm-output-mask, the software drives
// that 0x60FE output from:  drive fault  OR  any alarm shown on the HMI.
// It is enforced as a level on every I/O poll, not only on change, because
// other code (fault reset) rewrites the whole output word and would otherwise
// silently drop the bit.

// alarmOutputLast remembers the last logged state per drive so transitions
// are logged once instead of every poll cycle.
var alarmOutputLast sync.Map // drive name -> bool

// alarmConditionActive is true when the drive reports a fault or the HMI is
// showing any alarm.
func alarmConditionActive(dev *MasterDevice) bool {
	driveFault := (uint16(dev.PDOStatus.Load()&0xFFFF) & 0x0008) != 0
	return driveFault || channels.HMIAlarmActive()
}

// alarmOutputConfigured reports whether this device drives the CNC alarm output.
func alarmOutputConfigured(dev *MasterDevice) bool {
	return dev != nil && dev.Device.AlarmOutputMask != 0
}

// updateAlarmOutput drives the configured alarm output and returns the value
// to show as ALM OUT on the HMI. When no output is configured it changes
// nothing and returns driveFaultLamp unchanged (previous behaviour).
func updateAlarmOutput(dev *MasterDevice, driveFaultLamp bool) bool {
	if !alarmOutputConfigured(dev) {
		return driveFaultLamp
	}
	alarm := alarmConditionActive(dev)
	applyAlarmOutputBits(dev, alarm)
	return alarm
}

// applyAlarmOutputBits writes the alarm output for the given alarm state.
func applyAlarmOutputBits(dev *MasterDevice, alarm bool) {
	mask := dev.Device.AlarmOutputMask
	if !dev.PdoDigOutReady || !IsPDOActive() {
		return
	}

	// A fault reset deliberately narrows the output mask to the brake bit for
	// a short settle window. Do not fight it; re-assert once the full mask is back.
	if dev.desiredDigOutMask.Load()&mask != mask {
		return
	}

	wantOn := alarm
	if dev.Device.AlarmOutputOnWhenHealthy {
		wantOn = !alarm
	}

	if prev, ok := alarmOutputLast.Load(dev.Name); !ok || prev.(bool) != alarm {
		alarmOutputLast.Store(dev.Name, alarm)
		logger.Info(fmt.Sprintf("[ALM-OUT] drive=%s alarm=%t output=%t mask=0x%08X hmi=%q",
			dev.Name, alarm, wantOn, mask, channels.HMIAlarmText()))
	}

	cur := dev.desiredDigOutVal.Load() & mask
	if (wantOn && cur == mask) || (!wantOn && cur == 0) {
		return // already correct — avoid a log line per poll cycle
	}
	PDOUpdateDigitalOutputBits(dev, mask, wantOn)
}

package motordriver

import (
	"fmt"
	"time"

	logger "EtherCAT/logger"
	settings "EtherCAT/settings"
)

// Reset must not unclamp the table.
//
// A clamped, idle table has its servo OFF: hasClamped() commands the clamp and
// then FastPowerOff(), which keeps the drive in Ready To Switch On through
// pdoShutdownActive. Reset used to bring every drive back to Operation Enabled
// (forceServoCycle cleared pdoShutdownActive), i.e. servo ON. On machines where
// the clamp solenoid follows the servo state, that switched the solenoid and
// declamped the table on every Reset.
//
// Now a drive whose table is clamped (Clamp/Declamp enabled and the clamp
// output commanded) keeps its servo OFF and its clamp output unchanged through
// Reset. A drive fault is still cleared. The next move or jog turns the servo
// on and declamps through the normal hasDeclamped() sequence.

// resetClampEnabled reports whether Clamp/Declamp is enabled for a drive.
// A variable so tests can replace it.
var resetClampEnabled = func(name string) bool {
	return settings.GetDriverSettings(name).ClampDeclamp == 1
}

// holdClampOnReset reports whether this drive's table is clamped and must
// stay clamped (servo OFF) through Reset.
func holdClampOnReset(d *MasterDevice) bool {
	if d == nil || !d.PdoDigOutReady {
		return false
	}
	if d.desiredDigOutVal.Load()&breakBit == 0 {
		return false // clamp not commanded: table is declamped
	}
	return resetClampEnabled(d.Name)
}

// heldClampStateOK reports whether a held-clamped drive is in an acceptable
// state after Reset: no fault and servo OFF or ON without fault.
func heldClampStateOK(sw uint16) bool {
	if sw&0x0008 != 0 {
		return false
	}
	switch sw & 0x006F {
	case 0x0021, 0x0023, 0x0027: // Ready To Switch On, Switched On, Op Enabled
		return true
	}
	return false
}

// waitHeldClampReady gives a held-clamped drive time to settle in Ready To
// Switch On after a fault reset (Switch On Disabled -> Ready To Switch On).
func waitHeldClampReady(d *MasterDevice, timeout time.Duration) uint16 {
	deadline := time.Now().Add(timeout)
	for {
		sw := uint16(d.PDOStatus.Load() & 0xFFFF)
		if heldClampStateOK(sw) || time.Now().After(deadline) {
			return sw
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func logHoldClamp(d *MasterDevice) {
	logger.Info(fmt.Sprintf("[RESET] %s table clamped — keeping clamp ON and servo OFF through reset (sw=0x%04X)",
		d.Name, uint16(d.PDOStatus.Load()&0xFFFF)))
}

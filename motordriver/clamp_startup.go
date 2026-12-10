package motordriver

import (
	"fmt"
	"time"

	logger "EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	settings "EtherCAT/settings"
)

// Clamp sequence per ROTARY TABLE OPERATION sheet D1009474R00, on this
// machine's wiring: the clamp solenoid is on SO1 = BRK-OFF, which the A6
// switches together with the servo (servo ON = unclamp, servo OFF = clamp
// with the motor held for Pr4.37).
//
// Power ON (sheet): table clamped -> clamp confirmation (alarm within
// cldl_timing) -> servo OFF.
// Before this change the cyclic task enabled the servo at start-up, so
// BRK-OFF unclamped the table, and only a fake "Stop Jog" from the GPIO
// first reading clamped it again ~2 s later.

const (
	// clampServoOffWait bounds the wait for the drive to switch the servo
	// off after the clamp: covers Pr4.37 up to 10 s plus margin.
	clampServoOffWait = 12 * time.Second

	defaultClampHoldAfterConfirmMs = 500
	startupClampAlarm              = "Clamp not confirmed at power-on"
)

// startupClampHoldWanted reports whether this device must start with the
// servo OFF and the table clamped (Clamp/Declamp enabled, PDO ready).
func startupClampHoldWanted(dev *MasterDevice) bool {
	return dev != nil && dev.PdoReady && dev.PdoDigOutReady && resetClampEnabled(dev.Name)
}

// prepareStartupClampHold is called just before StartPDOCyclic. For each
// clamp-enabled device it keeps the servo OFF (Shutdown) so BRK-OFF stays off
// and the table stays clamped, and records the clamped state so Reset and
// the I/O loop treat the table as clamped.
func prepareStartupClampHold(devices []*MasterDevice) {
	for _, dev := range devices {
		if !startupClampHoldWanted(dev) {
			continue
		}
		dev.pdoShutdownActive.Store(true)
		// Owns all outputs (mask 0xFFFFFFFF) with only the clamp-state bit
		// set; the ALM output (if configured) is driven by the I/O loop.
		PDOUpdateDigitalOutputBits(dev, breakBit, true)
		logger.Info("[BRAKE-SEQ] phase=POWER_ON_HOLD drive=", dev.Name,
			" — servo kept OFF, table stays clamped (ROTARY sheet power-on)")
	}
}

// verifyStartupClamp confirms the clamp at power-on (sheet: alarm within
// cldl_timing if not confirmed) and arms the clamp-feedback monitor. Runs in
// the background so start-up is not delayed.
func verifyStartupClamp(devices []*MasterDevice) {
	for _, dev := range devices {
		if !startupClampHoldWanted(dev) || dev.Driver == nil {
			continue
		}
		go func(d *MasterDevice) {
			beginSequence(d)
			// The first complete EtherCAT exchange can take a few seconds
			// (DC sync); before it the statusword reads 0.
			deadline := time.Now().Add(10 * time.Second)
			for !d.pdoWKCSeenComplete.Load() && time.Now().Before(deadline) {
				time.Sleep(10 * time.Millisecond)
			}
			if !waitForServoOff(d, 2*time.Second) {
				logger.Warn(fmt.Sprintf("[BRAKE-SEQ] phase=POWER_ON_SERVO_STATE drive=%s sw=0x%04X — not in Ready To Switch On",
					d.Name, uint16(d.PDOStatus.Load()&0xFFFF)))
			}
			timing := settings.GetDriverSettings(d.Name).ClampDeclampTiming
			ok, err := d.Driver.readClampSignal(d, timing)
			if err != nil || !ok {
				logger.Error("[BRAKE-SEQ] phase=POWER_ON_CLAMP_FAILED drive=", d.Name,
					" — CL not confirmed within ", timing, "ms")
				statusnotifier.Alarm(startupClampAlarm)
				return
			}
			logger.Info("[BRAKE-SEQ] phase=POWER_ON_CLAMP_CONFIRMED drive=", d.Name)
			armClampMonitor(d)
		}(dev)
	}
}

// clampHoldAfterConfirm returns the required servo hold after clamp
// confirmation for this device.
func clampHoldAfterConfirm(dev *MasterDevice) time.Duration {
	ms := dev.Device.ClampHoldAfterConfirmMs
	if ms <= 0 {
		ms = defaultClampHoldAfterConfirmMs
	}
	return time.Duration(ms) * time.Millisecond
}

// clampHoldVerdict classifies how long the servo kept holding after the
// clamp was confirmed. Pure function for tests.
//
//	"ok"        servo held at confirmation and for >= required after it
//	"short"     servo held at confirmation but went off too early
//	"notheld"   servo was already off when the clamp was confirmed
//	"stillon"   drive did not switch the servo off within the wait
func clampHoldVerdict(heldAtConfirm, servoOff bool, heldFor, required time.Duration) string {
	switch {
	case !heldAtConfirm:
		return "notheld"
	case !servoOff:
		return "stillon"
	case heldFor < required:
		return "short"
	default:
		return "ok"
	}
}

// checkClampHold logs whether the clamp/servo-off timing met the sheet. It
// only warns: the hold time is set in the drive (Pr4.37), not by software.
func checkClampHold(dev *MasterDevice, heldAtConfirm, servoOff bool, heldFor time.Duration) {
	required := clampHoldAfterConfirm(dev)
	switch clampHoldVerdict(heldAtConfirm, servoOff, heldFor, required) {
	case "ok":
		logger.Info("[BRAKE-SEQ] phase=CLAMP_HOLD_OK drive=", dev.Name,
			" servo held ", heldFor.Milliseconds(), "ms after clamp confirmation (min ", required.Milliseconds(), "ms)")
	case "short":
		logger.Warn("[BRAKE-SEQ] phase=CLAMP_HOLD_SHORT drive=", dev.Name,
			" servo held only ", heldFor.Milliseconds(), "ms after clamp confirmation (sheet: ",
			required.Milliseconds(), "ms) — increase drive Pr4.37")
	case "notheld":
		logger.Warn("[BRAKE-SEQ] phase=CLAMP_HOLD_NONE drive=", dev.Name,
			" servo was already OFF when the clamp was confirmed — increase drive Pr4.37 to cldl_timing + ",
			required.Milliseconds(), "ms")
	case "stillon":
		logger.Warn(fmt.Sprintf("[BRAKE-SEQ] phase=SERVO_OFF_TIMEOUT_WARN drive=%s sw=0x%04X — drive did not switch servo off within %v",
			dev.Name, uint16(dev.PDOStatus.Load()&0xFFFF), clampServoOffWait))
	}
}

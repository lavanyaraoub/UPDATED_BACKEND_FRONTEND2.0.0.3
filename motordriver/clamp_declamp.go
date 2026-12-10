package motordriver

import (
	channels "EtherCAT/channels"
	logger "EtherCAT/logger"
	settings "EtherCAT/settings"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
)

// waitForServoOff waits until the CiA-402 power stage is de-energised.
// FastPowerOff is asynchronous while PDO is active, so polling CL before
// this state is reached can produce a false clamp timeout.
func waitForServoOff(dev *MasterDevice, timeout time.Duration) bool {
	if !IsPDOActive() {
		return true
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if seqAborted(dev) {
			logger.Warn("[BRAKE-SEQ] phase=SERVO_OFF_WAIT_ABORTED drive=", dev.Name, " reason=emergency/reset")
			return false
		}
		sw := uint16(dev.PDOStatus.Load() & 0xFFFF)
		state := sw & 0x006F
		if state == 0x0021 || state == 0x0040 {
			logger.Info("[BRAKE-SEQ] phase=SERVO_OFF_CONFIRMED drive=", dev.Name,
				" sw=", fmt.Sprintf("0x%04X", sw))
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}

	sw := uint16(dev.PDOStatus.Load() & 0xFFFF)
	logger.Warn("[BRAKE-SEQ] phase=SERVO_OFF_TIMEOUT drive=", dev.Name,
		" sw=", fmt.Sprintf("0x%04X", sw),
		" — continuing to CL feedback check")
	return false
}

// waitForServoOn waits until the drive is Operation Enabled before the brake
// is released and before a position/velocity command is allowed to start.
func waitForServoOn(dev *MasterDevice, timeout time.Duration) bool {
	if !IsPDOActive() {
		return true
	}

	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if seqAborted(dev) {
			logger.Warn("[BRAKE-SEQ] phase=SERVO_ON_WAIT_ABORTED drive=", dev.Name, " reason=emergency/reset")
			return false
		}
		sw := uint16(dev.PDOStatus.Load() & 0xFFFF)
		if sw&0x006F == 0x0027 {
			logger.Info("[BRAKE-SEQ] phase=SERVO_ON_CONFIRMED drive=", dev.Name,
				" sw=", fmt.Sprintf("0x%04X", sw))
			return true
		}
		time.Sleep(2 * time.Millisecond)
	}

	sw := uint16(dev.PDOStatus.Load() & 0xFFFF)
	logger.Warn("[BRAKE-SEQ] phase=SERVO_ON_TIMEOUT drive=", dev.Name,
		" sw=", fmt.Sprintf("0x%04X", sw),
		" — continuing to DCL feedback check")
	return false
}

// hasDeclamped verifies whether declamping happened.
//
// FIX (Bug 2a): Changed signature from (MasterDevice) to (*MasterDevice).
//
// The old value-copy signature had two problems:
//  1. masterDevice.Driver is an interface pointer. When the struct is copied,
//     the interface value is copied correctly — but any method that inspects
//     the pointer identity of the device (e.g. to match against masterDevices[])
//     would see a different address. More importantly it signals intent wrongly:
//     this function reads live PDO state from the device which must be the
//     real struct, not a snapshot.
//  2. The GetMotorDriver() fallback returned the global driver — always the
//     last drive type configured via SetMotorDriver(). On a mixed-axis setup
//     (A6 on Axis A, Delta on Axis B) this routed Axis A's declamp signal
//     read through Delta's bit-mapping, giving wrong HIGH/LOW results.
//
// FIX (Bug 2b): Replace GetMotorDriver() fallback with a hard error.
//
//	The fallback silently masked the real problem (Driver not set at InitMaster).
//	A clear error forces the bug to surface immediately instead of producing
//	wrong clamp/declamp readings that are impossible to diagnose in the field.
func hasDeclamped(masterDevice *MasterDevice, envSettings settings.DriverSettings) (bool, error) {
	if masterDevice == nil {
		return false, errors.New("hasDeclamped: nil device")
	}
	if masterDevice.Driver == nil {
		return false, fmt.Errorf("hasDeclamped: Driver not initialised for device %s — check InitMaster", masterDevice.Name)
	}

	// CL is expected to go OFF from here on: stop watching it.
	disarmClampMonitor(masterDevice, "declamp")
	beginSequence(masterDevice)

	if envSettings.ClampDeclamp == 0 {
		logger.Info("[BRAKE-SEQ] phase=DECLAMP_BYPASS drive=", masterDevice.Name)
		return true, nil
	}

	logger.Info("[BRAKE-SEQ] phase=DECLAMP_START drive=", masterDevice.Name,
		" timeout=", envSettings.ClampDeclampTiming, "ms")

	// Servo ON. The A6 switches BRK-OFF (SO1) on together with the servo, so
	// the solenoid unclamps the table here, with the servo already holding.
	// (The ROTARY sheet unclamps before servo ON; with the solenoid on
	// BRK-OFF the drive fixes this order.)
	if err := FastPowerOn(masterDevice); err != nil {
		return false, fmt.Errorf("declamp servo-on failed: %w", err)
	}
	if !waitForServoOn(masterDevice, time.Second) {
		logger.Warn("[BRAKE-SEQ] phase=SERVO_ON_TIMEOUT_WARN drive=", masterDevice.Name,
			" — releasing brake; cyclic state machine is still transitioning")
	}

	if err := breakOff(masterDevice); err != nil {
		return false, fmt.Errorf("declamp command failed: %w", err)
	}

	ok, err := masterDevice.Driver.readDeclampSignal(masterDevice, envSettings.ClampDeclampTiming)
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("declamping error")
	}

	logger.Info("[BRAKE-SEQ] phase=DECLAMP_COMPLETE drive=", masterDevice.Name)

	// Dwell after declamp is confirmed, before motion is allowed to start.
	// An emergency during the dwell aborts the move.
	if !clampDwell(masterDevice, "DECLAMP_DELAY", masterDevice.Device.DeclampDelayMs, true) {
		return false, errors.New("declamp delay aborted: emergency active")
	}
	return true, nil
}

// hasClamped verifies whether clamping happened.
// Returns true if clamped successfully, false with error if not clamped.
//
// FIX (Bug 2a): Changed signature from (MasterDevice) to (*MasterDevice).
// FIX (Bug 2b): Replace GetMotorDriver() fallback with a hard error.
// See hasDeclamped above for the full explanation.
func hasClamped(masterDevice *MasterDevice, envSettings settings.DriverSettings) (bool, error) {
	if masterDevice == nil {
		return false, errors.New("hasClamped: nil device")
	}
	if masterDevice.Driver == nil {
		return false, fmt.Errorf("hasClamped: Driver not initialised for device %s — check InitMaster", masterDevice.Name)
	}

	// Watch CL again only once this clamp has been confirmed below.
	disarmClampMonitor(masterDevice, "clamp sequence start")
	beginSequence(masterDevice)

	if envSettings.ClampDeclamp == 0 {
		logger.Info("[BRAKE-SEQ] phase=CLAMP_BYPASS drive=", masterDevice.Name)
		return false, nil
	}

	logger.Info("[BRAKE-SEQ] phase=CLAMP_START drive=", masterDevice.Name,
		" timeout=", envSettings.ClampDeclampTiming, "ms")

	// Dwell after the table has stopped, before the clamp is commanded.
	// Not aborted by an emergency: clamping is the safe direction.
	clampDwell(masterDevice, "CLAMP_DELAY", masterDevice.Device.ClampDelayMs, false)

	// Record the clamped state (output bit 1 = software clamp state; no pin
	// is assigned to it). The physical clamp is done by the drive's BRK-OFF
	// output (SO1), which follows the servo.
	if err := breakOn(masterDevice); err != nil {
		return false, fmt.Errorf("clamp command failed: %w", err)
	}

	// Servo OFF request. The A6 drops BRK-OFF at once (solenoid OFF -> table
	// clamps) and keeps the motor energised for Pr4.37 before switching the
	// servo off. So the clamp happens while the servo still holds, as the
	// ROTARY sheet requires.
	if err := FastPowerOff(masterDevice); err != nil {
		return false, fmt.Errorf("clamp servo-off failed: %w", err)
	}
	logger.Info("[BRAKE-SEQ] phase=SERVO_OFF_REQUESTED drive=", masterDevice.Name,
		" — drive releases BRK-OFF (clamp) and holds for Pr4.37")

	// Confirm CL while the drive is still holding (sheet: within cldl_timing,
	// 2 s). readClampSignal requires CL stable for the settle time.
	ok, err := masterDevice.Driver.readClampSignal(masterDevice, envSettings.ClampDeclampTiming)
	clConfirmedAt := time.Now()
	heldAtConfirm := uint16(masterDevice.PDOStatus.Load()&0xFFFF)&0x006F == 0x0027
	if err != nil {
		return false, err
	}
	if !ok {
		return false, errors.New("clamping error")
	}
	logger.Info("[BRAKE-SEQ] phase=CLAMP_CONFIRMED drive=", masterDevice.Name,
		" servo_holding=", heldAtConfirm)

	// Wait for the drive to finish its brake delay and switch the servo off
	// (sheet: last step "SERVO ENABLE OFF", >= 500 ms after confirmation).
	servoOff := waitForServoOff(masterDevice, clampServoOffWait)
	checkClampHold(masterDevice, heldAtConfirm, servoOff, time.Since(clConfirmedAt))

	// When the motor loses torque, the table settles (backlash after a
	// reversed move) and CL drops for ~0.5 s before the clamp re-seats
	// (log 2026-12-05 12:51:55 and 16:30:43). Wait for a stable clamp again
	// before FIN and before the clamp monitor is armed, so this settling is
	// not reported as "Clamp feedback lost". If the clamp does not come back
	// within cldl_timing, the move fails with "clamp failed".
	ok, err = masterDevice.Driver.readClampSignal(masterDevice, envSettings.ClampDeclampTiming)
	if err != nil {
		return false, fmt.Errorf("clamp not stable after servo off: %w", err)
	}
	if !ok {
		return false, errors.New("clamp not stable after servo off")
	}
	logger.Info("[BRAKE-SEQ] phase=CLAMP_SETTLED_AFTER_SERVO_OFF drive=", masterDevice.Name)

	logger.Info("[BRAKE-SEQ] phase=CLAMP_COMPLETE drive=", masterDevice.Name)
	// Clamp confirmed by CL feedback: from now on, losing CL is an alarm.
	armClampMonitor(masterDevice)
	return true, nil
}

// applyClampIfSettingsChanged applies clamping when settings change and
// clamp/declamp is enabled, provided the motor is not currently running.
func applyClampIfSettingsChanged() {
	for _, dev := range masterDevices {
		if dev == nil {
			continue
		}
		devSetting := settings.GetDriverSettings(dev.Name)
		stat := getCurrentDriverStatus(dev.Name)
		if stat.isMotorRunning {
			logger.Warn("[BRAKE-SEQ] settings change deferred; motor running drive=", dev.Name)
			continue
		}
		beginSequence(dev)

		if devSetting.ClampDeclamp == 1 {
			logger.Info("[BRAKE-SEQ] settings cl_dl=1; applying clamp drive=", dev.Name)
			if err := breakOn(dev); err != nil {
				logger.Error("[BRAKE-SEQ] settings brake-on failed drive=", dev.Name, " error=", err)
				continue
			}
			if err := FastPowerOff(dev); err != nil {
				logger.Error("[BRAKE-SEQ] settings servo-off failed drive=", dev.Name, " error=", err)
				continue
			}
			waitForServoOff(dev, 2*time.Second)
		} else {
			logger.Info("[BRAKE-SEQ] settings cl_dl=0; releasing brake drive=", dev.Name)
			disarmClampMonitor(dev, "clamp/declamp disabled in settings")
			if err := FastPowerOn(dev); err != nil {
				logger.Error("[BRAKE-SEQ] settings servo-on failed drive=", dev.Name, " error=", err)
				continue
			}
			waitForServoOn(dev, time.Second)
			if err := breakOff(dev); err != nil {
				logger.Error("[BRAKE-SEQ] settings declamp failed drive=", dev.Name, " error=", err)
			}
		}
	}
}
// MaxClampDelayMs caps clamp-delay-ms / declamp-delay-ms so a typo in
// device-configuration.yml (e.g. 50000 instead of 500) cannot stall a cycle.
const MaxClampDelayMs = 10000

// clampDelayFor returns the configured delay, clamped to 0..MaxClampDelayMs.
func clampDelayFor(ms int) time.Duration {
	if ms <= 0 {
		return 0
	}
	if ms > MaxClampDelayMs {
		ms = MaxClampDelayMs
	}
	return time.Duration(ms) * time.Millisecond
}

// clampDwell waits the configured clamp/declamp delay in short slices.
// When abortOnEmergency is true it returns false as soon as an emergency is
// latched; otherwise it always waits the full time and returns true.
func clampDwell(dev *MasterDevice, phase string, ms int, abortOnEmergency bool) bool {
	d := clampDelayFor(ms)
	if d == 0 {
		return true
	}
	if ms > MaxClampDelayMs {
		logger.Warn("[BRAKE-SEQ] phase=", phase, " drive=", dev.Name,
			" configured=", ms, "ms exceeds max, using ", MaxClampDelayMs, "ms")
	}
	logger.Info("[BRAKE-SEQ] phase=", phase, " drive=", dev.Name, " delay=", d.Milliseconds(), "ms")
	deadline := time.Now().Add(d)
	for {
		if abortOnEmergency && (channels.EmergencyActive() || seqAborted(dev)) {
			logger.Warn("[BRAKE-SEQ] phase=", phase, "_ABORTED drive=", dev.Name, " reason=emergency/reset")
			return false
		}
		if !abortOnEmergency && seqAborted(dev) {
			// Clamp delay: clamping is the safe direction, so skip the rest
			// of the delay and clamp now.
			logger.Warn("[BRAKE-SEQ] phase=", phase, "_SKIPPED drive=", dev.Name, " reason=emergency/reset")
			return true
		}
		left := time.Until(deadline)
		if left <= 0 {
			return true
		}
		if left > 10*time.Millisecond {
			left = 10 * time.Millisecond
		}
		time.Sleep(left)
	}
}

// Emergency and Reset take priority over everything else.
//
// Normal operator commands (jog press/release, step, zero ref, moves) go
// through channels.DriverActionChannel and are processed one at a time, so a
// command is never lost while a clamp/declamp sequence is still running.
// But each of those can block for seconds (DCL/CL waits up to cldl_timing,
// the drive's Pr4.37 servo-off delay, ...). Before this change Emergency and
// Reset were queued behind them: Reset only ran after every queued jog had
// been processed (HMI frozen meanwhile), and the queued jogs replayed their
// clamp/declamp sequences when the fault was gone.
//
// Now:
//   - EmergencyNow / ResetNow are called directly by the HMI socket and CMM
//     handlers, never through the queue.
//   - Both bump sequenceAbortGen. Every blocking wait inside a clamp/declamp
//     sequence checks it and returns at once.
//   - Emergency: the latch (channels.TriggerEmergency) makes the 1 ms cyclic
//     task issue Quick Stop on its next cycle and makes every queued motion
//     command refuse to start. The rest of the emergency handling runs at
//     once in its own goroutine.
//   - Reset: discards every pending queued command, aborts the running
//     sequence, then runs the normal system reset.

// sequenceAbortGen changes whenever Emergency or Reset is requested.
var sequenceAbortGen atomic.Uint64

// errSequenceAborted is returned by waits that were cut short.
type sequenceAbortedError struct{}

func (sequenceAbortedError) Error() string { return "sequence aborted by emergency/reset" }

var errSequenceAborted error = sequenceAbortedError{}

// sequenceToken returns the current generation; pass it to sequenceAborted.
func sequenceToken() uint64 { return sequenceAbortGen.Load() }

// sequenceAborted reports whether Emergency or Reset happened since tok.
func sequenceAborted(tok uint64) bool { return sequenceAbortGen.Load() != tok }

// beginSequence marks the start of a clamp/declamp sequence on dev. Waits in
// that sequence end early once Emergency or Reset is requested after this.
func beginSequence(dev *MasterDevice) { dev.seqToken.Store(sequenceAbortGen.Load()) }

// seqAborted reports whether Emergency or Reset was requested since the
// current sequence on dev began.
func seqAborted(dev *MasterDevice) bool { return sequenceAbortGen.Load() != dev.seqToken.Load() }

func abortSequences(reason string) {
	sequenceAbortGen.Add(1)
	logger.Warn("[PRIORITY] ", reason, " — aborting running clamp/declamp sequence")
}

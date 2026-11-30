package motordriver

import (
	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	"EtherCAT/settings"
	"fmt"
	"strings"
)

// ============================================================================
// Panasonic MINAS A6 — absolute encoder "infinite rotation" mode (Pr0.15 = 4)
// ============================================================================
//
// Enabled per drive model by the motion.absolute_encoder block of the drive
// YAML (configs/a6minas.yml, configs/a6minas_bf.yml). Without that block the
// axis keeps the previous linear behaviour unchanged.
//
// What changes in mode 4 (see package rotaryabs for the maths):
//   - 0x6064 is tracked as a continuous 64-bit position every PDO cycle.
//   - Absolute program moves and Zero Ref are sent as RELATIVE Profile
//     Position moves (controlword bit 6) computed from that position, so no
//     32-bit target can overflow however long the table runs one way.
//   - The home calibration records the absolute setup it was captured in, and
//     a calibration from Pr0.15 = 2 is rejected until Multiturn Reset + Home
//     Offset has been done once in mode 4.
//
// Startup verification (before PDO activation, SDO is allowed):
//   Pr0.15 (0x3015) must equal absolute_encoder.mode
//   Pr6.88 (0x3688) must equal absolute_encoder.multiturn_upper_limit
//   0x60F2          must equal absolute_encoder.positioning_option
// A mismatch or read failure blocks absolute positioning on that axis (jog,
// multiturn reset and Error-40 recovery stay available) and raises an alarm.
// verify_parameters: false skips the reads after the values have been
// confirmed manually (PANATERM / front panel).

// A6 parameter object indices: Pr<class>.<no> -> 0x3000 + class*0x100 + no,
// with the parameter number written in decimal digits (Pr0.15 -> 0x3015).
// CONFIRM against the A6B object dictionary for your firmware.
const (
	a6ObjAbsEncoderSetup     = 0x3015 // Pr0.15 Absolute encoder setup
	a6ObjMultiTurnUpperLimit = 0x3688 // Pr6.88 Absolute encoder multi-turn data upper-limit
	cia402ObjPositioningOpt  = 0x60F2 // Positioning option code
)

// applyAbsoluteEncoderConfig validates the YAML block for one axis. Must run
// before PDO activation. Returns a message (empty if OK) describing why
// absolute positioning must be blocked.
func applyAbsoluteEncoderConfig(dev *MasterDevice) string {
	cfg := dev.AbsCfg
	if cfg.Mode == 0 {
		return ""
	}
	if err := cfg.Validate(dev.Device.DriveXRatio); err != nil {
		return "absolute_encoder config invalid: " + err.Error()
	}
	if dev.Device.DriveType != "a6_minas" {
		return fmt.Sprintf("absolute_encoder mode %d is only implemented for Panasonic A6 (drive type %q)",
			cfg.Mode, dev.Device.DriveType)
	}
	if !cfg.VerifyParameters {
		logger.Warn("[ABS-MODE4] ", dev.Name, ": verify_parameters=false — drive parameters NOT read back; "+
			"you are responsible for Pr0.15/Pr6.88/0x60F2 being correct")
		return ""
	}
	return verifyA6AbsoluteParameters(dev)
}

// verifyA6AbsoluteParameters reads the three objects by blocking SDO.
// Pre-activation only.
func verifyA6AbsoluteParameters(dev *MasterDevice) string {
	if IsPDOActive() {
		return "internal: absolute parameter verification called after PDO activation"
	}
	cfg := dev.AbsCfg
	type check struct {
		name  string
		index int
		want  int
	}
	checks := []check{
		{"Pr0.15 absolute encoder setup", a6ObjAbsEncoderSetup, cfg.Mode},
		{"Pr6.88 multi-turn upper limit", a6ObjMultiTurnUpperLimit, cfg.MultiTurnUpperLimit},
		{"0x60F2 positioning option code", cia402ObjPositioningOpt, cfg.ExpectedPositioningOption},
	}
	var problems []string
	for _, c := range checks {
		// I32 buffer: IgH accepts a smaller object (U16/I16) into a larger,
		// zero-initialised buffer, so the exact object size need not be known.
		v, err := SDOUpload(dev.Master, dev.Position, ethercatDevice.Step{
			Name: c.name, Address: c.index, SubIndex: 0, DataType: "I32",
		})
		if err != nil {
			problems = append(problems, fmt.Sprintf("%s (0x%04X) could not be read: %v", c.name, c.index, err))
			continue
		}
		logger.Info(fmt.Sprintf("[ABS-MODE4] %s: %s (0x%04X) = %d (expected %d)",
			dev.Name, c.name, c.index, v, c.want))
		if int(v) != c.want {
			problems = append(problems, fmt.Sprintf("%s is %d, expected %d", c.name, v, c.want))
		}
	}
	if len(problems) == 0 {
		return ""
	}
	return strings.Join(problems, "; ")
}

// reportAbsoluteEncoderState raises operator alarms after startup for axes
// whose absolute positioning is blocked or whose home must be redone.
func reportAbsoluteEncoderState(devices []*MasterDevice) {
	for _, dev := range devices {
		if !dev.moduloMode() && dev.AbsCfg.Mode == 0 {
			continue
		}
		if msg := dev.AbsSetupError(); msg != "" {
			alarm := fmt.Sprintf("Axis %s absolute mode 4 setup not verified — positioning blocked: %s", dev.Name, msg)
			logger.Error("[ABS-MODE4] ", alarm)
			statusnotifier.Alarm(alarm)
			continue
		}
		ds := settings.GetDriverSettings(dev.Name)
		if !homeCalibrationValid(dev, ds) {
			alarm := fmt.Sprintf("Axis %s: drive is in absolute mode 4 — perform Multiturn Reset and apply Home Offset once before running programs", dev.Name)
			logger.Warn("[ABS-MODE4] ", alarm)
			statusnotifier.Alarm(alarm)
			continue
		}
		logger.Info("[ABS-MODE4] ", dev.Name, ": absolute mode 4 active, modulo=", dev.AbsCfg.Modulo(),
			" counts, home=", ds.HomingApos, " frame=", ds.HomingAbsFrame)
	}
}

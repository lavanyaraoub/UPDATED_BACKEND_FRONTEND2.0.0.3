package motordriver

import (
	"EtherCAT/channels"
	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	"EtherCAT/settings"
	"fmt"
)

func motionPeriod(d *MasterDevice) int64 {
	if d.Device.ContinuousRotation {
		return d.continuousPeriod
	}
	return 0
}

func positionResidual(
	d *MasterDevice,
	target, actual int32,
) int64 {
	if period := motionPeriod(d); period > 0 {
		return rotaryDifference(
			int64(target),
			int64(actual),
			period,
		)
	}

	return int64(target) - int64(actual)
}

// Detect the supported continuous path from drive readback.
// No continuous-rotation or motor-turn-count YAML input is used.
func configureContinuousAxis(d *MasterDevice) error {
	if d == nil {
		return fmt.Errorf(
			"configureContinuousAxis: nil device",
		)
	}

	// Clear previously detected state before initialization.
	// Failed reads or validation must not leave continuous mode enabled.
	d.Device.ContinuousRotation = false
	d.Device.MotorTurnsPerTableRev = 0
	d.continuousPeriod = 0
	d.homingGeometry = ""

	// Automatic mode-4 detection applies to the existing A6 profile.
	// Other profiles retain their existing non-continuous path.
	if d.Device.DriveType != "a6_minas" {
		return checkSavedHomeGeometry(d)
	}

	read := func(
		index, sub int,
		dataType string,
	) (int64, error) {
		value, err := SDOUpload(
			d.Master,
			d.Position,
			ethercatDevice.Step{
				Address:  index,
				SubIndex: sub,
				DataType: dataType,
			},
		)
		if err != nil {
			return 0, fmt.Errorf(
				"axis %s: read 0x%04X:%02X: %w",
				d.Name,
				index,
				sub,
				err,
			)
		}

		if dataType == "U32" {
			return int64(uint32(value)), nil
		}

		return int64(value), nil
	}

	// Panasonic Pr0.15 readback.
	// This is separate from the CiA-402 operation mode at 0x6060.
	mode, err := read(0x3015, 0, "I16")
	if err != nil {
		return err
	}

	if mode != 4 {
		logger.Info(
			"[CONTINUOUS] detected axis=",
			d.Name,
			" driveMode=",
			mode,
			" continuous=false",
		)

		return checkSavedHomeGeometry(d)
	}

	g := ContinuousGeometry{
		Mode: mode,
	}

	for _, item := range []struct {
		index, sub int
		kind       string
		out        *int64
	}{
		{0x3688, 0, "I32", &g.Upper},
		{0x6092, 1, "U32", &g.Feed},
		{0x6092, 2, "U32", &g.FeedTurns},
		{0x6091, 1, "U32", &g.MotorTurns},
		{0x6091, 2, "U32", &g.ShaftTurns},
		{0x608F, 1, "U32", &g.Encoder},
		{0x608F, 2, "U32", &g.EncoderTurns},
		{0x607B, 1, "I32", &g.Minimum},
		{0x607B, 2, "I32", &g.Maximum},
		{0x607C, 0, "I32", &g.Offset},
		{0x60F2, 0, "U16", &g.RelativeOption},
		{0x607E, 0, "U8", &g.Polarity},
		{0x607D, 1, "I32", &g.LimitMin},
		{0x607D, 2, "I32", &g.LimitMax},
	} {
		value, err := read(
			item.index,
			item.sub,
			item.kind,
		)
		if err != nil {
			return err
		}

		*item.out = value
	}

	ratio := int64(d.Device.DriveXRatio)

	if ratio <= 0 || ratio > (1<<31-1)/360 {
		return fmt.Errorf(
			"axis %s: invalid drive_x_ratio=%d "+
				"for continuous rotation",
			d.Name,
			ratio,
		)
	}

	softwarePeriod := ratio * 360

	if g.Feed <= 0 || softwarePeriod%g.Feed != 0 {
		return fmt.Errorf(
			"axis %s: cannot derive integral motor turn count: "+
				"period=%d feed=%d",
			d.Name,
			softwarePeriod,
			g.Feed,
		)
	}

	turns := softwarePeriod / g.Feed

	if turns < 2 || turns > 65535 {
		return fmt.Errorf(
			"axis %s: derived motor turn count "+
				"outside supported range: %d",
			d.Name,
			turns,
		)
	}

	// Preserve all existing geometry checks.
	// The derived count must match Upper+1.
	// The pulse scale must also match the drive position range.
	period, geometry, err := g.validate(
		d.Device.DriveXRatio,
		int(turns),
	)
	if err != nil {
		return fmt.Errorf(
			"axis %s: %w",
			d.Name,
			err,
		)
	}

	// Publish detected state only after successful validation.
	d.continuousPeriod = period
	d.homingGeometry = geometry
	d.Device.MotorTurnsPerTableRev = int(turns)
	d.Device.ContinuousRotation = true

	logger.Info(
		"[CONTINUOUS] auto-detected axis=",
		d.Name,
		" driveMode=",
		mode,
		" continuous=true period=",
		period,
		" Feed=",
		g.Feed,
		" upper=",
		g.Upper,
		" motorTurns=",
		turns,
		" source=drive_readback_and_yaml_scale",
	)

	return checkSavedHomeGeometry(d)
}

func checkSavedHomeGeometry(d *MasterDevice) error {
	ds := settings.GetDriverSettings(d.Name)

	if !ds.HomingValid {
		return nil
	}

	if ds.HomingDriveXRatio != d.Device.DriveXRatio ||
		ds.HomingGeometry != d.homingGeometry {
		if err := settings.InvalidateHomingCalibration(
			d.Name,
		); err != nil {
			return err
		}

		message := fmt.Sprintf(
			"axis %s: home calibration no longer matches "+
				"drive geometry; perform successful multiturn "+
				"reset and Home Offset calibration",
			d.Name,
		)

		logger.Warn(message)
		statusnotifier.Alarm(message)
	}

	return nil
}

func (d *MasterDevice) SetRelativeMovePDO(command PPCommand) error {
	if channels.MotionInterlocked() { return fmt.Errorf("position command blocked by emergency/reset") }
	if !d.PdoPosReady ||
		!d.Device.ContinuousRotation ||
		d.continuousPeriod <= 0 {
		return fmt.Errorf(
			"axis %s: continuous PDO position mode not ready",
			d.Name,
		)
	}

	if d.posMoveAborted.Load() ||
		systemResetInProgress.Load() {
		return fmt.Errorf(
			"axis %s: position command cancelled by stop/reset",
			d.Name,
		)
	}

	if d.IsPosEnabled() {
		return fmt.Errorf(
			"axis %s: cannot replace an active PP command",
			d.Name,
		)
	}

	ds := settings.GetDriverSettings(d.Name)

	if !ds.HomingValid ||
		ds.HomingGeometry != d.homingGeometry ||
		ds.HomingDriveXRatio != d.Device.DriveXRatio {
		return fmt.Errorf(
			"axis %s: continuous rotation requires "+
				"a matching home calibration",
			d.Name,
		)
	}

	if command.Expected < 0 ||
		int64(command.Expected) >= d.continuousPeriod {
		return fmt.Errorf(
			"axis %s: expected endpoint outside continuous range",
			d.Name,
		)
	}

	d.ppPrepareError.Store(nil)
	d.ppLatchRecord.Store(nil)
	d.desiredTargetPosition.Store(command.Expected)
	d.ppRelativeCommand.Store(&command)
	d.ppSetpointPending.Store(true)

	return nil
}
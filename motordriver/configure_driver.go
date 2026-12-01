package motordriver

import (
	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	logger "EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	"fmt"
	"time"
)

// configureDriver runs only before PDO activation. Sumit's legacy write path
// is retained for other drives and command-like steps. A6 ordinary profile
// parameters are read first and skipped only when the read confirms a match.
func configureDriver(device *MasterDevice) error {
	if device == nil {
		return fmt.Errorf("configureDriver: nil device")
	}
	if IsPDOActive() {
		return fmt.Errorf("configureDriver: startup SDO configuration is forbidden after PDO activation")
	}

	operation, err := GetEtherCATOperation(
		"configure",
		device.Device.AddressConfigName,
	)
	if err != nil {
		return err
	}

	logger.Info("configuring master driver: ", device.Name)

	for _, step := range operation.Steps {
		kind := startupConfigDataType(step.Address, step.SubIndex)

		if device.Device.DriveType == "a6_minas" && kind != "" {
			if err := configureA6StartupParameter(device, step, kind); err != nil {
				// The selected A6 profile explicitly requires this value.
				message := fmt.Sprintf(
					"[CONFIG] axis=%s startup parameter not verified: %v",
					device.Name,
					err,
				)
				logger.Error(message)
				statusnotifier.Alarm(message)
				return fmt.Errorf("%s", message)
			}
			continue
		}

		// Existing Sumit behavior for non-allowlisted configuration steps.
		// No equality skip is applied to commands here.
		if err := SDODownload(
			device.Master,
			device.Position,
			step,
		); err != nil {
			logger.Warn(
				"[CONFIG] Step \""+step.Name+
					"\" failed — continuing legacy configuration path:",
				err,
			)
		}
	}

	return nil
}

// Only ordinary, readable A6 configuration values are eligible. Controlword,
// mode command, targets, outputs, encoder reset and save-to-NVM stay excluded.
func startupConfigDataType(index, subindex int) string {
	if subindex != 0 {
		return ""
	}

	switch index {
	case 0x6081, 0x6083, 0x6084, 0x6085:
		return "U32"
	case 0x605A:
		return "I16"
	case 0x60F2:
		return "U16"
	default:
		return ""
	}
}

func startupRequestedValue(value int64, kind string) (int64, error) {
	switch kind {
	case "U32":
		if value >= 0 && value <= 4294967295 {
			return value, nil
		}
	case "U16":
		if value >= 0 && value <= 65535 {
			return value, nil
		}
	case "I16":
		if value >= -32768 && value <= 32767 {
			return value, nil
		}
	}

	return 0, fmt.Errorf("value %d does not fit %s", value, kind)
}

func startupReadbackValue(raw int32, kind string) int64 {
	if kind == "U32" {
		// SDOUpload's int32 return carries the unsigned bit pattern.
		return int64(uint32(raw))
	}
	return int64(raw)
}

func configureA6StartupParameter(
	device *MasterDevice,
	step ethercatDevice.Step,
	kind string,
) error {
	if step.DataType != kind {
		return fmt.Errorf(
			"0x%04X:%02X expects %s, YAML specifies %s",
			step.Address,
			step.SubIndex,
			kind,
			step.DataType,
		)
	}

	value, err := step.GetValue()
	if err != nil {
		return err
	}

	expected, err := startupRequestedValue(value, kind)
	if err != nil {
		return err
	}

	readStep := step
	readStep.Action = "read"
	readStep.Delay = 0 // Apply the configured delay once, not per read.

	read := func() (int64, error) {
		raw, err := SDOUpload(
			device.Master,
			device.Position,
			readStep,
		)
		if err != nil {
			logger.Warn(fmt.Sprintf(
				"[CONFIG READ] axis=%s index=0x%04X:%02X error=%v",
				device.Name,
				step.Address,
				step.SubIndex,
				err,
			))
			return 0, err
		}
		return startupReadbackValue(raw, kind), nil
	}

	write := func() error {
		return downloadSDOWithReporting(
			device.Master,
			device.Position,
			step,
			false,
		)
	}

	outcome, err := verifyStartupParameter(expected, read, write)

	if outcome == "SKIP_MATCH" && step.Delay > 0 {
		time.Sleep(time.Duration(step.Delay) * time.Microsecond)
	}

	if err != nil {
		return fmt.Errorf(
			"0x%04X:%02X requested=%d: %w",
			step.Address,
			step.SubIndex,
			expected,
			err,
		)
	}

	logger.Info(fmt.Sprintf(
		"[CONFIG %s] axis=%s index=0x%04X:%02X value=%d",
		outcome,
		device.Name,
		step.Address,
		step.SubIndex,
		expected,
	))

	return nil
}

// The readback verdict applies only to allowlisted idempotent configuration.
// It never turns a failed controlword/trigger transaction into success.
func verifyStartupParameter(
	expected int64,
	read func() (int64, error),
	write func() error,
) (string, error) {
	if actual, err := read(); err == nil && actual == expected {
		return "SKIP_MATCH", nil
	}

	writeErr := write()
	actual, readErr := read()

	if readErr != nil {
		return "", fmt.Errorf(
			"readback failed: %w; write_result=%v",
			readErr,
			writeErr,
		)
	}

	if actual != expected {
		return "", fmt.Errorf(
			"readback mismatch expected=%d actual=%d; write_result=%v",
			expected,
			actual,
			writeErr,
		)
	}

	if writeErr != nil {
		// Preserve the failed transaction in the log; accept only the
		// independently confirmed required parameter state.
		logger.Warn(
			"[CONFIG VERIFIED_AFTER_WRITE_ERROR] "+
				"required value confirmed by readback; transaction_error=",
			writeErr,
		)
		return "VERIFIED_AFTER_WRITE_ERROR", nil
	}

	return "WRITE_VERIFIED", nil
}
package motordriver

import (
	"fmt"
	"os"

	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/helper"

	"gopkg.in/yaml.v2"
)

type MotionConfig struct {
	RPMConst    int `yaml:"rpm_const"`
	DriveXRatio int `yaml:"drive_x_ratio"`
}

type motionConfigFile struct {
	Motion MotionConfig `yaml:"motion"`
}

func ParseMotionConfig(filePath string) (MotionConfig, error) {
	fullPath := helper.AppendWDPath(filePath)

	data, err := os.ReadFile(fullPath)
	if err != nil {
		return MotionConfig{}, fmt.Errorf(
			"ParseMotionConfig: cannot read %s: %w",
			fullPath,
			err,
		)
	}

	var cf motionConfigFile

	if err := yaml.Unmarshal(data, &cf); err != nil {
		return MotionConfig{}, fmt.Errorf(
			"ParseMotionConfig: cannot parse %s: %w",
			fullPath,
			err,
		)
	}

	if cf.Motion.RPMConst <= 0 ||
		cf.Motion.DriveXRatio <= 0 {
		return cf.Motion, fmt.Errorf(
			"ParseMotionConfig: %s requires positive "+
				"rpm_const and drive_x_ratio "+
				"(rpm_const=%d drive_x_ratio=%d)",
			filePath,
			cf.Motion.RPMConst,
			cf.Motion.DriveXRatio,
		)
	}

	return cf.Motion, nil
}

// Load scale settings only.
// Continuous operation is detected separately from drive readback.
func applyMotionConfig(
	device *ethercatDevice.Device,
	motion MotionConfig,
) error {
	if device == nil {
		return fmt.Errorf("applyMotionConfig: nil device")
	}

	if motion.RPMConst <= 0 ||
		motion.DriveXRatio <= 0 {
		return fmt.Errorf(
			"motion: requires positive rpm_const and drive_x_ratio",
		)
	}

	device.RPMConst = motion.RPMConst
	device.DriveXRatio = motion.DriveXRatio

	return nil
}

type AutoDiscoveryProfile struct {
	DriveType         string
	AddressConfigName string
	AddressConfigFile string
	Motion            MotionConfig
}

// Preserve the existing vendor-based profile selection.
func IdentifyDrive(
	vendorID, productCode uint32,
) (AutoDiscoveryProfile, error) {
	var profile AutoDiscoveryProfile

	switch vendorID {
	case 0x0000066F:
		profile = AutoDiscoveryProfile{
			DriveType:         "a6_minas",
			AddressConfigName: "a6minas_bf",
			AddressConfigFile: "/configs/a6minas_bf.yml",
		}

	case 0x000001DD:
		profile = AutoDiscoveryProfile{
			DriveType:         "delta_asda2e",
			AddressConfigName: "delta_asda2e",
			AddressConfigFile: "/configs/delta_asda2e.yml",
		}

	case 0x000000F9:
		profile = AutoDiscoveryProfile{
			DriveType:         "Nidec",
			AddressConfigName: "M700",
			AddressConfigFile: "/configs/M700.yml",
		}

	case 0x00850104:
		profile = AutoDiscoveryProfile{
			DriveType:         "sd710",
			AddressConfigName: "sd710",
			AddressConfigFile: "/configs/sd710.yml",
		}

	default:
		return AutoDiscoveryProfile{}, fmt.Errorf(
			"IdentifyDrive: unsupported Vendor=0x%08X "+
				"Product=0x%08X; register a compatible "+
				"vendor profile in auto_discovery.go",
			vendorID,
			productCode,
		)
	}

	motion, err := ParseMotionConfig(
		profile.AddressConfigFile,
	)
	if err != nil {
		return profile, fmt.Errorf(
			"IdentifyDrive: profile %s selected for "+
				"Vendor=0x%08X Product=0x%08X, "+
				"but motion config failed: %w",
			profile.AddressConfigName,
			vendorID,
			productCode,
			err,
		)
	}

	profile.Motion = motion

	return profile, nil
}
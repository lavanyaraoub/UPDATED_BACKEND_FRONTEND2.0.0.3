package ethercatdevicedatatypes

import "EtherCAT/rotaryabs"

// Device struct holds the details of the connected device.
type Device struct {
	Name              string `yaml:"name"`
	VendorID          int    `yaml:"vendor-id"`
	ProductCode       int    `yaml:"product-code"`
	Alias             int    `yaml:"alias"`
	ID                int    `yaml:"id"`
	IsReady           bool
	AddressConfigName string  `yaml:"address-config-name"`
	AddressConfigFile string  `yaml:"address-config-file"`
	PotNotThreshold   float64 `yaml:"pot-not-threshold"`
	StopWhenHWPOTNOT  bool    `yaml:"stop-when-hardware-potnot"`
	IOPollingInterval int     `yaml:"io-poll-interval"`
	DriveType         string  `yaml:"drive-type"`

	// ClampDelayMs is a dwell, in milliseconds, after the table has stopped
	// and before the clamp is commanded. DeclampDelayMs is a dwell after the
	// declamp has been confirmed and before motion starts. They depend on the
	// table size (larger tables need longer), so they are set per table here
	// in device-configuration.yml. 0 = no delay. Values above
	// MaxClampDelayMs are capped.
	ClampDelayMs   int `yaml:"clamp-delay-ms"`
	DeclampDelayMs int `yaml:"declamp-delay-ms"`

	// ClampFeedbackDebounceMs: while the table is clamped, the clamp feedback
	// (CL) must stay OFF this long before "Clamp feedback lost" is raised.
	// 0 = default (200 ms).
	ClampFeedbackDebounceMs int `yaml:"clamp-feedback-debounce-ms"`

	// ClampHoldAfterConfirmMs: minimum time the servo must still be holding
	// after the clamp is confirmed (ROTARY sheet D1009474R00: 500 ms). The
	// drive provides this hold through Pr4.37; the software checks it and
	// warns if Pr4.37 is too short. 0 = default (500 ms).
	ClampHoldAfterConfirmMs int `yaml:"clamp-hold-after-confirm-ms"`

	// AlarmOutputMask selects the 0x60FE digital output bit(s) wired to the
	// CNC alarm input (ALM_OUT). When non-zero, the software drives that
	// output from "drive fault OR any alarm shown on the HMI". 0 = disabled
	// (the output is left to the drive, as before).
	// AlarmOutputOnWhenHealthy: true = output ON while healthy and OFF on
	// alarm (fail-safe: a broken wire also reads as an alarm on the CNC).
	AlarmOutputMask          uint32 `yaml:"alarm-output-mask"`
	AlarmOutputOnWhenHealthy bool   `yaml:"alarm-output-on-when-healthy"`

	// RPMConst and DriveXRatio are NOT read from device-configuration.yml.
	// They are injected at runtime by auto-discovery from the drive YAML
	// motion: section. Do not add yaml tags here — values set in YAML will
	// be silently overwritten by the injection and cause confusion.
	RPMConst    int // encoder counts per RPM — drive-specific, from drive YAML
	DriveXRatio int // encoder counts per output shaft revolution — drive-specific, from drive YAML

	// AbsEncoder is the expected absolute-encoder setup (Pr0.15 / Pr6.88),
	// injected from the drive YAML motion.absolute_encoder block. Zero value
	// = legacy linear behaviour.
	AbsEncoder rotaryabs.Config `yaml:"-"`
}

// Devices holds the array of device configured
type Devices struct {
	Device []Device `yaml:"devices"`
}

// DeviceConfig holds the Devices Array
type DeviceConfig struct {
	Devices Devices
}

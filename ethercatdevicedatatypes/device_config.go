package ethercatdevicedatatypes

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

	// Runtime results only.
	// YAML cannot set these fields.
	ContinuousRotation   bool `yaml:"-"`
	MotorTurnsPerTableRev int  `yaml:"-"`

	// Loaded from the selected drive YAML's motion section.
	RPMConst    int
	DriveXRatio int
}

type Devices struct {
	Device []Device `yaml:"devices"`
}

type DeviceConfig struct {
	Devices Devices
}
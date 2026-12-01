package motordriver

/*
#include <ecrt.h>
#include "ethercatinterface.h"
*/
import "C"

import (
	parser "EtherCAT/configparser"
	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	settings "EtherCAT/settings"
	"fmt"
	"strings"
	"time"
)

var driverConnectionStatus = "SUCCESS"

// Pointers keep PDO flags visible to all users of each device.
var masterDevices []*MasterDevice

var ethercatAddressMapping map[string]ethercatDevice.Ethercat

// Parsed PDO layouts, keyed by AddressConfigName.
var pdoLayoutMap map[string]*PDOLayout

type SlaveOnBus struct {
	Position    int
	Alias       int
	VendorID    uint32
	ProductCode uint32
	Name        string
}

// ScanBus queries the physical slaves before master activation.
func ScanBus(master *C.ec_master_t) ([]SlaveOnBus, error) {
	const maxSlaves = 32

	buf := make([]C.BusSlaveInfo, maxSlaves)

	count := int(C.scan_bus(
		master,
		&buf[0],
		C.int(maxSlaves),
	))
	if count < 0 {
		return nil, fmt.Errorf(
			"ScanBus: scan_bus returned error %d",
			count,
		)
	}

	result := make([]SlaveOnBus, count)

	for i := 0; i < count; i++ {
		result[i] = SlaveOnBus{
			Position:    int(buf[i].position),
			Alias:       int(buf[i].alias),
			VendorID:    uint32(buf[i].vendor_id),
			ProductCode: uint32(buf[i].product_code),
			Name:        C.GoString(&buf[i].name[0]),
		}
	}

	return result, nil
}

// ValidateBusConfig checks hardware identity after automatic discovery.
func ValidateBusConfig(
	scanned []SlaveOnBus,
	configured []ethercatDevice.Device,
) string {
	var errs []string

	for idx, dev := range configured {
		expectedPos := dev.ID

		if expectedPos >= len(scanned) {
			errs = append(errs, fmt.Sprintf(
				"Axis %s (pos %d): NOT FOUND on bus "+
					"vendor=0x%08X product=0x%08X",
				dev.Name,
				expectedPos,
				uint32(dev.VendorID),
				uint32(dev.ProductCode),
			))
			continue
		}

		found := scanned[expectedPos]

		if found.VendorID != uint32(dev.VendorID) ||
			found.ProductCode != uint32(dev.ProductCode) {
			errs = append(errs, fmt.Sprintf(
				"Axis %s (pos %d): MISMATCH "+
					"config=0x%08X/0x%08X "+
					"bus=0x%08X/0x%08X name=%q",
				dev.Name,
				expectedPos,
				uint32(dev.VendorID),
				uint32(dev.ProductCode),
				found.VendorID,
				found.ProductCode,
				found.Name,
			))
		} else {
			logger.Info(fmt.Sprintf(
				"[BUS-SCAN] Axis %s (pos %d): OK "+
					"vendor=0x%08X product=0x%08X name=%q",
				dev.Name,
				idx,
				uint32(dev.VendorID),
				uint32(dev.ProductCode),
				found.Name,
			))
		}
	}

	for i := len(configured); i < len(scanned); i++ {
		slave := scanned[i]

		logger.Warn(fmt.Sprintf(
			"[BUS-SCAN] Extra slave pos=%d "+
				"vendor=0x%08X product=0x%08X name=%q",
			slave.Position,
			slave.VendorID,
			slave.ProductCode,
			slave.Name,
		))
	}

	return strings.Join(errs, "; ")
}

func InitMaster() error {
	LoadFaultHistory()

	ethercatAddressMapping = make(
		map[string]ethercatDevice.Ethercat,
	)
	pdoLayoutMap = make(map[string]*PDOLayout)

	// Read the generic device configuration.
	devices, err := parser.ParseDeviceConfig()
	if err != nil {
		return err
	}

	if len(devices.Device) == 0 {
		return fmt.Errorf("InitMaster: no devices configured")
	}

	// Request the master before discovering physical hardware.
	master0, reqErr := RequestMaster(devices.Device[0])
	if reqErr != nil {
		logger.Error("RequestMaster error:", reqErr)
		return reqErr
	}

	if master0 == nil {
		return fmt.Errorf(
			"InitMaster: RequestMaster returned nil master",
		)
	}

	// Discover hardware before selecting the drive YAML.
	scanned, scanErr := ScanBus(master0)
	if scanErr != nil {
		logger.Warn(
			"[BUS-SCAN] Could not scan bus:",
			scanErr,
			"— proceeding anyway",
		)
	} else {
		for i, dev := range devices.Device {
			if dev.DriveType == "auto" || dev.VendorID == 0 {
				if dev.ID >= len(scanned) {
					return fmt.Errorf(
						"InitMaster: configured Axis %s "+
							"at position %d but no "+
							"physical drive found there",
						dev.Name,
						dev.ID,
					)
				}

				found := scanned[dev.ID]

				logger.Info(fmt.Sprintf(
					"[AUTO-DISCOVER] Axis %s (pos %d): "+
						"Found hardware Vendor=0x%08X "+
						"Product=0x%08X",
					dev.Name,
					dev.ID,
					found.VendorID,
					found.ProductCode,
				))

				profile, err := IdentifyDrive(
					found.VendorID,
					found.ProductCode,
				)
				if err != nil {
					return fmt.Errorf(
						"InitMaster: Auto-Discovery "+
							"failed for Axis %s: %v",
						dev.Name,
						err,
					)
				}

				// Inject the discovered hardware identity and profile.
				devices.Device[i].VendorID = int(found.VendorID)
				devices.Device[i].ProductCode = int(found.ProductCode)
				devices.Device[i].DriveType = profile.DriveType
				devices.Device[i].AddressConfigName = profile.AddressConfigName
				devices.Device[i].AddressConfigFile = profile.AddressConfigFile
				devices.Device[i].Alias = int(found.Alias)

				// Load only rpm_const and drive_x_ratio from drive YAML.
				// Continuous operation is detected later from hardware.
				if err := applyMotionConfig(
					&devices.Device[i],
					profile.Motion,
				); err != nil {
					return fmt.Errorf(
						"InitMaster: Axis %s "+
							"motion config in %s: %w",
						dev.Name,
						profile.AddressConfigFile,
						err,
					)
				}

				logger.Info(fmt.Sprintf(
					"[AUTO-DISCOVER] Axis %s "+
						"motion params injected — "+
						"rpm_const=%d drive_x_ratio=%d "+
						"continuous_detection=drive_readback",
					dev.Name,
					devices.Device[i].RPMConst,
					devices.Device[i].DriveXRatio,
				))

				logger.Info(fmt.Sprintf(
					"[AUTO-DISCOVER] Successfully "+
						"mapped Axis %s to driver type: %s",
					dev.Name,
					profile.DriveType,
				))
			}
		}

		if mismatches := ValidateBusConfig(
			scanned,
			devices.Device,
		); mismatches != "" {
			return fmt.Errorf(
				"InitMaster: bus mismatch: %s",
				mismatches,
			)
		}
	}

	// Parse the selected drive address and PDO configuration.
	for _, dev := range devices.Device {
		address, parseErr := parser.ParseEthercatAddressConfig(
			dev.AddressConfigFile,
		)
		if parseErr != nil {
			return parseErr
		}

		ethercatAddressMapping[dev.AddressConfigName] = address

		pdoLayout, layoutErr := ParsePDOLayout(
			dev.AddressConfigFile,
		)
		if layoutErr != nil {
			logger.Warn(
				"[PDO-LAYOUT] Could not parse pdo: section for",
				dev.AddressConfigName,
				":",
				layoutErr,
				"— will use legacy hardcoded C PDO path",
			)
		} else {
			if unknowns := ValidatePDOLayout(pdoLayout); len(unknowns) > 0 {
				for _, unknown := range unknowns {
					logger.Warn(
						"[PDO-LAYOUT] Unknown entry name in",
						dev.AddressConfigName,
						":",
						unknown,
					)
				}
			}

			pdoLayoutMap[dev.AddressConfigName] = pdoLayout

			logger.Info(
				"[PDO-LAYOUT] Stored layout for",
				dev.AddressConfigName,
				"— RxPDO:",
				len(pdoLayout.RxEntries()),
				"entries",
				"TxPDO:",
				len(pdoLayout.TxEntries()),
				"entries",
			)
		}
	}

	// Configure drives before master activation.
	for _, deviceConfig := range devices.Device {
		SetMotorDriver(deviceConfig.DriveType)

		masterDevice := &MasterDevice{
			Master:   master0,
			Position: deviceConfig.ID,
			Name:     deviceConfig.Name,
			Device:   deviceConfig,
			Driver:   GetDriverForType(deviceConfig.DriveType),
		}

		masterDevices = append(masterDevices, masterDevice)

		configErr := configureDriver(masterDevice)
		if configErr != nil {
			driverConnectionStatus = "ERROR"

			statusnotifier.DriverStatus(
				deviceConfig.Name,
				"0",
			)

			return configErr
		}

		drvSettings := settings.GetDriverSettings(
			masterDevice.Name,
		)

		if drvSettings.MotorDirection == 1 {
			nonReverseDir(masterDevice)
		} else {
			reverseDir(masterDevice)
		}

		// Detect continuous operation from drive readback and validate
		// geometry before PowerOn and master activation.
		//
		// No continuous_rotation YAML parameter is used.
		if err := configureContinuousAxis(masterDevice); err != nil {
			statusnotifier.Alarm(err.Error())
			return err
		}

		statusnotifier.DriverStatus(
			deviceConfig.Name,
			"1",
		)

		time.Sleep(500 * time.Millisecond)
		PowerOn(masterDevice)
		time.Sleep(500 * time.Millisecond)

		if pdoErr := SetupPDOPosition(masterDevice); pdoErr != nil {
			logger.Warn(
				"PDO setup failed for",
				deviceConfig.Name,
				"— will fall back to SDO polling:",
				pdoErr,
			)
		} else {
			logger.Info(
				"PDO setup successful for",
				deviceConfig.Name,
				"PdoJogReady:",
				masterDevice.PdoJogReady,
				"PdoPosReady:",
				masterDevice.PdoPosReady,
			)
		}
	}

	setupDrivers(masterDevices)

	// Start cyclic PDO only when every configured device is ready.
	allPdoReady := len(masterDevices) > 0

	for _, dev := range masterDevices {
		if !dev.PdoReady {
			allPdoReady = false

			logger.Warn(
				"[INIT] PDO not ready for device:",
				dev.Name,
				"— skipping cyclic start",
			)

			break
		}
	}

	pdoOK := false

	if allPdoReady {
		if startErr := StartPDOCyclic(masterDevices); startErr != nil {
			logger.Warn(
				"PDO cyclic start failed — falling back to SDO polling:",
				startErr,
			)
		} else {
			pdoOK = true

			logger.Info(
				"[PDO] Cyclic task running. SDO access is now DISABLED.",
			)
		}
	}

	// Run after cyclic startup so PDO position feedback is available.
	for _, dev := range masterDevices {
		if dev.PdoReady {
			InitAposCorrection(dev.Name)
		}
	}

	initListeners(masterDevices, pdoOK)
	notifyStartupDriveFaults(masterDevices)

	time.Sleep(500 * time.Millisecond)

	driverConnectionStatus = "SUCCESS"

	return nil
}

func ForceReleaseMaster() {
	if len(masterDevices) > 0 {
		master := masterDevices[0].Master

		if master != nil {
			logger.Warn(
				"[FORCE] Emergency deactivation of EtherCAT master...",
			)

			C.ecrt_master_deactivate(master)
			C.ecrt_release_master(master)
		}
	}
}

// Poll the drive fault bit before master activation.
func waitForFaultClearSDO(
	dev *MasterDevice,
	timeout time.Duration,
) bool {
	operation, err := GetEtherCATOperation(
		"readStatusword",
		dev.Device.AddressConfigName,
	)
	if err != nil {
		logger.Warn(
			"[SETUP] waitForFaultClearSDO: no readStatusword operation configured for",
			dev.Device.AddressConfigName,
			"— using 600ms fallback sleep",
		)

		time.Sleep(600 * time.Millisecond)
		return true
	}

	step := operation.Steps[0]
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		sw, sdoErr := SDOUpload2(
			dev.Master,
			dev.Position,
			step,
		)

		if sdoErr == nil && (uint16(sw)&0x0008) == 0 {
			logger.Info(fmt.Sprintf(
				"[SETUP] Fault bit cleared — sw=0x%04X device:%s",
				uint16(sw),
				dev.Name,
			))

			return true
		}

		time.Sleep(20 * time.Millisecond)
	}

	sw, _ := SDOUpload2(
		dev.Master,
		dev.Position,
		step,
	)

	logger.Warn(fmt.Sprintf(
		"[SETUP] waitForFaultClearSDO: timeout after %v — "+
			"fault bit still set sw=0x%04X device:%s",
		timeout,
		uint16(sw),
		dev.Name,
	))

	return false
}

// Poll the drive PDS state before master activation.
func waitForReadyToSwitchOnSDO(
	dev *MasterDevice,
	timeout time.Duration,
) bool {
	operation, err := GetEtherCATOperation(
		"readStatusword",
		dev.Device.AddressConfigName,
	)
	if err != nil {
		logger.Warn(
			"[SETUP] waitForReadyToSwitchOnSDO: no readStatusword operation configured for",
			dev.Device.AddressConfigName,
			"— using 500ms fallback sleep",
		)

		time.Sleep(500 * time.Millisecond)
		return true
	}

	step := operation.Steps[0]
	deadline := time.Now().Add(timeout)

	for time.Now().Before(deadline) {
		sw, sdoErr := SDOUpload2(
			dev.Master,
			dev.Position,
			step,
		)

		if sdoErr == nil {
			state := uint16(sw) & 0x006F

			if state == 0x0021 || state == 0x0040 {
				logger.Info(fmt.Sprintf(
					"[SETUP] Drive confirmed safe PDS state "+
						"before activation — sw=0x%04X device:%s",
					uint16(sw),
					dev.Name,
				))

				return true
			}
		}

		time.Sleep(20 * time.Millisecond)
	}

	sw, _ := SDOUpload2(
		dev.Master,
		dev.Position,
		step,
	)

	logger.Warn(fmt.Sprintf(
		"[SETUP] waitForReadyToSwitchOnSDO: timeout after %v — "+
			"drive did not confirm safe state sw=0x%04X device:%s",
		timeout,
		uint16(sw),
		dev.Name,
	))

	return false
}

// Existing pre-activation fault-reset and shutdown sequence.
func setupDrivers(devices []*MasterDevice) {
	for _, dev := range devices {
		if operation, err := GetEtherCATOperation(
			"faultReset",
			dev.Device.AddressConfigName,
		); err == nil {
			logger.Info(
				"[SETUP] Issuing pre-activation fault reset to clear any stale drive fault:",
				dev.Name,
			)

			for _, step := range operation.Steps {
				if step.Action == "read" {
					SDOUpload2(
						dev.Master,
						dev.Position,
						step,
					)
				} else {
					SDODownload(
						dev.Master,
						dev.Position,
						step,
					)
				}
			}

			if !waitForFaultClearSDO(dev, 1*time.Second) {
				logger.Warn(
					"[SETUP] Fault did not clear within 1s after faultReset SDO —",
					"drive may need power cycle:",
					dev.Name,
				)

				notifySetupDriveFault(dev)
			}
		} else {
			logger.Warn(
				"[SETUP] No faultReset operation configured — skipping pre-activation fault clear:",
				err,
			)
		}

		FastPowerOff(dev)

		if !waitForReadyToSwitchOnSDO(dev, 2*time.Second) {
			logger.Error(
				"[SETUP] Drive did not confirm Ready To Switch On before activation —",
				"Error 80 risk. Check drive hardware and previous fault history:",
				dev.Name,
			)
		}
	}
}

func initListeners(
	devices []*MasterDevice,
	pdoOK bool,
) {
	if len(devices) == 0 {
		return
	}

	initDriverActionListener()
	initDriverStatusKeeperListener()
	listenSystemReset()

	pollDrivePosition(devices)
	pollDriveError(masterDevices)
	pollIOStat(masterDevices)

	StartBPFPoller()
}

// Existing graceful shutdown sequence.
func ShutdownMasters() {
	if !IsPDOActive() {
		return
	}

	logger.Info(
		"[SHUTDOWN] Starting 3-phase graceful shutdown to prevent Error 80",
	)

	// Phase 1: halt motion and request shutdown through the cyclic loop.
	for _, dev := range masterDevices {
		dev.EnableJogPDO(false)
		dev.EnablePosPDO(false)
		dev.desiredTargetVelocity.Store(0)
		dev.pdoShutdownActive.Store(true)
	}

	logger.Info(
		"[SHUTDOWN] pdoShutdownActive=true — cyclic now sends CW=0x0006 every tick",
	)

	// Phase 2: wait for all drives to reach a safe state.
	deadline := time.Now().Add(3 * time.Second)

	for time.Now().Before(deadline) {
		allSafe := true

		for _, dev := range masterDevices {
			sw := uint16(dev.PDOStatus.Load() & 0xFFFF)
			state := sw & 0x006F

			if !(state == 0x0021 ||
				state == 0x0040 ||
				(sw&0x0008) != 0) {
				allSafe = false
				break
			}
		}

		if allSafe {
			logger.Info(
				"[SHUTDOWN] All drives at safe PDS state — proceeding to StopPDOCyclic",
			)

			break
		}

		time.Sleep(10 * time.Millisecond)
	}

	for _, dev := range masterDevices {
		finalSW := uint16(dev.PDOStatus.Load() & 0xFFFF)

		if finalSW&0x006F == 0x0027 {
			logger.Error(fmt.Sprintf(
				"[SHUTDOWN] Drive %s still at Operation Enabled "+
					"(sw=0x%04X) after 3s. "+
					"pdoStopCh handler will attempt a final "+
					"2s CW=0x0006 burst before releasing master. "+
					"If Error 80 occurs, inspect hardware "+
					"preventing servo-off.",
				dev.Name,
				finalSW,
			))
		}
	}

	// Phase 3: stop cyclic communication and release the master.
	StopPDOCyclic()
}

func PowerOnMasters() {
	for _, device := range masterDevices {
		PowerOn(device)
	}
}

func GetEtherCATOperation(
	operation string,
	deviceAddressConfigName string,
) (ethercatDevice.Operation, error) {
	addressMapping := getEtherCATAddress(
		deviceAddressConfigName,
	)

	return addressMapping.GetOperation(operation)
}

func HasDriverConnected() bool {
	return driverConnectionStatus == "SUCCESS"
}

func getMasterDevices() []*MasterDevice {
	return masterDevices
}

func getEtherCATAddress(
	deviceAddressConfigName string,
) ethercatDevice.Ethercat {
	return ethercatAddressMapping[deviceAddressConfigName]
}
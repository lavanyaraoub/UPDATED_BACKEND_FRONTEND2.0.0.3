package motordriver

/*
#cgo CFLAGS:  -I/home/pi/gosrc/src/EtherCAT -I/opt/etherlab/include
#cgo LDFLAGS: /home/pi/gosrc/src/EtherCAT/libethercatinterface.so -L/opt/etherlab/lib -lethercat -ldl -lpthread
#include <stdlib.h>
#include <string.h>
#include "ethercatinterface.h"
*/
import "C"

import (
	"EtherCAT/channels"
	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"
)

// MasterDevice holds the EtherCAT master handle and PDO state for one drive.
type MasterDevice struct {
	Master *C.ec_master_t

	Domain      *C.ec_domain_t
	SlaveConfig *C.ec_slave_config_t

	FaultResetMu sync.Mutex
	SDOExclusive atomic.Bool

	PDOPos    atomic.Int32
	PDOStatus atomic.Uint32

	// Motion decisions use a coherent snapshot.
	pdoFeedback pdoFeedbackCache

	// Tracking state is owned by the cyclic task.
	positionTracker positionTracker64
	trackingEpoch   atomic.Uint64

	// Generation captured by the motion caller.
	commandEmergencySeq atomic.Uint64

	PDOFollowingError atomic.Int32

	AposCorrection atomic.Int32
	PDOErr         atomic.Uint32
	PDODI          atomic.Uint32

	PDOOpModeDisplay atomic.Int32
	PDODebugLog      atomic.Int64

	Driver   IMotorDriver
	DomainPD *C.uint8_t

	// TxPDO offsets: drive to master.
	OffPos            C.uint
	OffStatus         C.uint
	OffErrorCode      C.uint
	OffDigitalInputs  C.uint
	OffOpModeDisplay  C.uint
	OffFollowingError C.uint

	// RxPDO offsets: master to drive.
	// Output offsets retain the supplied layout's existing naming.
	OffControlWord C.uint
	OffOpMode      C.uint
	OffTargetPos   C.uint
	OffTargetVel   C.uint
	OffDigOutMask  C.uint
	OffDigOutVal   C.uint

	MTSdoReady bool
	PdoMTReady bool

	pdoMTResetActive          atomic.Bool
	pdoFaultResetActive       atomic.Bool
	pdoForcedServoCycleActive atomic.Bool
	pdoShutdownActive         atomic.Bool

	PdoVelSdoReady bool
	PdoVelSdoReq   unsafe.Pointer

	// PDO readiness flags.
	PdoReady               bool
	PdoStatusReady         bool
	PdoErrorReady          bool
	PdoDIReady             bool
	PdoOpModeDisplayReady  bool
	PdoFollowingErrorReady bool
	PdoDigOutReady         bool
	PdoRxReady             bool
	PdoJogReady            bool
	PdoPosReady            bool

	pdoJogEnabled atomic.Bool
	pdoPosEnabled atomic.Bool

	// Desired RxPDO values.
	desiredTargetVelocity atomic.Int32
	desiredControlWord    atomic.Uint32
	desiredDigOutMask     atomic.Uint32
	desiredDigOutVal      atomic.Uint32
	desiredOpMode         atomic.Int32

	continuousPeriod int64
	homingGeometry   string

	ppRelativeCommand atomic.Pointer[PPCommand]
	ppPrepareError    atomic.Pointer[ppCommandError]
	ppLatchRecord     atomic.Pointer[ppLatchRecord]

	desiredTargetPosition atomic.Int32
	currentTargetPosition atomic.Int32
	ppSetpointPending     atomic.Bool

	// Position failures stay latched until Reset.
	posMoveAborted atomic.Bool

	Position int
	Name     string
	Device   ethercatDevice.Device
}

// ReadPDOFeedback returns a coherent copy without locking the cyclic writer.
func (d *MasterDevice) ReadPDOFeedback() (PDOFeedbackSnapshot, bool) {
	return d.pdoFeedback.load()
}

// RequestMaster requests IgH master 0.
// Device.ID identifies slave ring position, not the master index.
func RequestMaster(device ethercatDevice.Device) (*C.ec_master_t, error) {
	master0 := C.ecrt_request_master(0)
	if master0 == nil {
		return nil, errors.New("unable to find EtherCAT master")
	}
	return master0, nil
}

// SDODownload preserves the existing five-attempt write sequence for commands.
// Startup read-before-write is owned by configureDriver.
func SDODownload(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
) error {
	return downloadSDOWithReporting(master, position, step, true)
}

// reportFailure=false lets verified startup configuration decide the outcome
// after readback. Runtime/controlword callers publish final failures normally.
func downloadSDOWithReporting(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
	reportFailure bool,
) error {
	valueToWrite, errValue := step.GetValue()
	if errValue != nil {
		return errValue
	}

	var abortCode C.uint32_t
	dataSize := getSize(step)

	logger.Trace(
		"SDODownload →",
		step.Name,
		fmt.Sprintf(
			"Addr:0x%04X Sub:0x%02X Val:%d Type:%s",
			step.Address,
			step.SubIndex,
			valueToWrite,
			step.DataType,
		),
	)

	var writeErr error

	for attempt := 1; attempt <= 5; attempt++ {
		abortCode = 0

		result, callErr := C.sdo_download(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&valueToWrite)),
			dataSize,
			&abortCode,
		)

		if result >= 0 && abortCode == 0 {
			if attempt > 1 {
				logger.Info(fmt.Sprintf(
					"[SDO-WRITE RECOVERED] "+
						"slave=%d index=0x%04X:%02X "+
						"attempt=%d/5 value=%d",
					position,
					step.Address,
					step.SubIndex,
					attempt,
					valueToWrite,
				))
			}

			writeErr = nil
			break
		}

		// A C function may leave errno set on success.
		// Inspect it only after a failed transaction.
		writeErr = fmt.Errorf(
			"SDO download step=%q slave=%d "+
				"index=0x%04X:%02X value=%d type=%s "+
				"attempt=%d/5 rc=%d call_errno=%v abort=0x%08X",
			step.Name,
			position,
			step.Address,
			step.SubIndex,
			valueToWrite,
			step.DataType,
			attempt,
			int(result),
			callErr,
			uint32(abortCode),
		)

		logger.Warn("[SDO-WRITE RETRY] ", writeErr)

		if attempt < 5 {
			time.Sleep(2 * time.Millisecond)
		}
	}

	if step.Delay > 0 {
		time.Sleep(time.Duration(step.Delay) * time.Microsecond)
	}

	if writeErr != nil && reportFailure {
		logger.Error(writeErr)
		statusnotifier.Alarm(
			"Error sending command to driver, step " + step.Name,
		)
	}

	return writeErr
}

// runSDOOperation executes the existing named SDO sequence.
func runSDOOperation(
	master *C.ec_master_t,
	position int,
	operation ethercatDevice.Operation,
) {
	for _, step := range operation.Steps {
		if step.Action == "read" {
			SDOUpload2(master, position, step)
		} else {
			SDODownload(master, position, step)
		}
	}
}

// sdoUploadFailure preserves the OS error and the drive's CoE abort.
type sdoUploadFailure struct {
	DataType          string
	Address, SubIndex int
	Errno             syscall.Errno
	AbortCode         uint32
}

func (e *sdoUploadFailure) Error() string {
	return fmt.Sprintf(
		"SDOUpload %s failed at 0x%04X:%02X: %s (abort=0x%08X)",
		e.DataType,
		e.Address,
		e.SubIndex,
		e.Errno,
		e.AbortCode,
	)
}

func (e *sdoUploadFailure) Unwrap() error {
	return e.Errno
}

// retryStartupSDORead retries only interrupted startup reads.
// Drive aborts and active-PDO reads are not repeated.
func retryStartupSDORead(
	position int,
	step ethercatDevice.Step,
	read func() (int32, error),
) (int32, error) {
	const attempts = 5
	const delay = 50 * time.Millisecond

	for attempt := 1; attempt <= attempts; attempt++ {
		value, err := read()
		if err == nil {
			return value, nil
		}

		var failure *sdoUploadFailure
		if errors.As(err, &failure) && failure.AbortCode != 0 {
			return 0, err
		}

		if IsPDOActive() || !errors.Is(err, syscall.EINTR) {
			return 0, err
		}

		if attempt == attempts {
			return 0, fmt.Errorf(
				"%w; startup read exhausted %d attempts",
				err,
				attempts,
			)
		}

		logger.Warn(
			"[SDO-READ RETRY] slave=",
			position,
			" index=",
			fmt.Sprintf("0x%04X:%02X", step.Address, step.SubIndex),
			" type=",
			step.DataType,
			" attempt=",
			attempt,
			"/",
			attempts,
			" error=",
			err,
		)

		time.Sleep(delay)

		if IsPDOActive() {
			return 0, err
		}
	}

	return 0, errors.New("startup SDO read exhausted")
}

// SDOUpload performs typed reads and retries only interrupted startup reads.
func SDOUpload(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
) (int32, error) {
	return retryStartupSDORead(position, step, func() (int32, error) {
		return sdoUploadOnce(master, position, step)
	})
}

// sdoUploadOnce performs exactly one typed read.
func sdoUploadOnce(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
) (int32, error) {
	var abortCode C.uint32_t
	var toReturn int32

	switch step.DataType {
	case "U32":
		var v C.uint32_t
		ret := C.sdo_upload(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&v)),
			C.uint32Size(),
			&abortCode,
		)
		if ret < 0 {
			return 0, &sdoUploadFailure{
				DataType: "U32",
				Address:  step.Address,
				SubIndex: step.SubIndex,
				Errno:    syscall.Errno(-ret),
				AbortCode: uint32(abortCode),
			}
		}
		toReturn = int32(v)

	case "U16":
		var v C.uint16_t
		ret := C.sdo_upload(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&v)),
			C.uint16Size(),
			&abortCode,
		)
		if ret < 0 {
			return 0, &sdoUploadFailure{
				DataType: "U16",
				Address:  step.Address,
				SubIndex: step.SubIndex,
				Errno:    syscall.Errno(-ret),
				AbortCode: uint32(abortCode),
			}
		}
		toReturn = int32(v)

	case "I32":
		var v C.int32_t
		ret := C.sdo_upload(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&v)),
			C.int32Size(),
			&abortCode,
		)
		if ret < 0 {
			return 0, &sdoUploadFailure{
				DataType: "I32",
				Address:  step.Address,
				SubIndex: step.SubIndex,
				Errno:    syscall.Errno(-ret),
				AbortCode: uint32(abortCode),
			}
		}
		toReturn = int32(v)

	case "I16":
		var v C.int16_t
		ret := C.sdo_upload(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&v)),
			C.int16Size(),
			&abortCode,
		)
		if ret < 0 {
			return 0, &sdoUploadFailure{
				DataType: "I16",
				Address:  step.Address,
				SubIndex: step.SubIndex,
				Errno:    syscall.Errno(-ret),
				AbortCode: uint32(abortCode),
			}
		}
		toReturn = int32(v)

	default:
		var v C.uint8_t
		ret := C.sdo_upload(
			master,
			C.uint16_t(position),
			C.uint16_t(step.Address),
			C.uint8_t(step.SubIndex),
			(*C.uint8_t)(unsafe.Pointer(&v)),
			C.uint8Size(),
			&abortCode,
		)
		if ret < 0 {
			return 0, &sdoUploadFailure{
				DataType: "U8",
				Address:  step.Address,
				SubIndex: step.SubIndex,
				Errno:    syscall.Errno(-ret),
				AbortCode: uint32(abortCode),
			}
		}
		toReturn = int32(v)
	}

	if step.Delay > 0 {
		time.Sleep(time.Duration(step.Delay) * time.Microsecond)
	}

	return toReturn, nil
}

// DrivePosition reads a parameter through the legacy drivePosition wrapper.
func DrivePosition(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
) (int32, error) {
	valueToWrite, errValue := step.GetValue()
	if errValue != nil {
		return 0, errValue
	}

	pos := C.drivePosition(
		master,
		C.uint16_t(position),
		C.uint16_t(step.Address),
		C.uint8_t(step.SubIndex),
		C.uint8_t(valueToWrite),
	)

	return int32(pos), nil
}

// SDOUpload2 preserves the existing convenience wrapper.
func SDOUpload2(
	master *C.ec_master_t,
	position int,
	step ethercatDevice.Step,
) (int, error) {
	v, err := SDOUpload(master, position, step)
	if err != nil {
		return 0, err
	}

	if step.Delay > 0 {
		time.Sleep(time.Duration(step.Delay) * time.Microsecond)
	}

	return int(v), nil
}

func getSize(step ethercatDevice.Step) C.size_t {
	switch step.DataType {
	case "U32":
		return C.uint32Size()
	case "U16":
		return C.uint16Size()
	case "U8":
		return C.uint8Size()
	case "UINT":
		return C.unintSize()
	case "I16":
		return C.int16Size()
	case "I32":
		return C.int32Size()
	case "I8":
		return C.int8Size()
	default:
		return C.uint8Size()
	}
}

// IsJogEnabled returns the cyclic jog enable state.
func (d *MasterDevice) IsJogEnabled() bool {
	return d.pdoJogEnabled.Load()
}

// IsPosEnabled returns the cyclic position enable state.
func (d *MasterDevice) IsPosEnabled() bool {
	return d.pdoPosEnabled.Load()
}

// EnableJogPDO enables jog only for the current emergency generation.
func (d *MasterDevice) EnableJogPDO(
	enabled bool,
	generation ...uint64,
) {
	if enabled {
		seq := channels.EmergencySeq()
		if len(generation) != 0 {
			seq = generation[0]
		}

		if channels.MotionInterlocked() || seq != channels.EmergencySeq() {
			return
		}

		d.commandEmergencySeq.Store(seq)
	}

	d.pdoJogEnabled.Store(enabled)

	if enabled {
		d.pdoPosEnabled.Store(false)
	}
}

// SetJogPDOSetpoints prepares the existing jog output fields.
func (d *MasterDevice) SetJogPDOSetpoints(
	controlWord uint16,
	opMode int8,
	targetVelocity int32,
) error {
	if channels.MotionInterlocked() {
		return fmt.Errorf("jog blocked by emergency/reset")
	}

	if !d.PdoJogReady {
		return fmt.Errorf(
			"SetJogPDOSetpoints: PdoJogReady=false — RxPDO not configured",
		)
	}

	d.desiredControlWord.Store(uint32(controlWord))
	d.desiredOpMode.Store(int32(opMode))
	d.desiredTargetVelocity.Store(targetVelocity)

	return nil
}

// SetTargetVelocityPDO updates the velocity target.
func (d *MasterDevice) SetTargetVelocityPDO(targetVelocity int32) error {
	if !d.PdoJogReady {
		return fmt.Errorf(
			"SetTargetVelocityPDO: PdoJogReady=false — RxPDO not configured",
		)
	}

	d.desiredTargetVelocity.Store(targetVelocity)
	return nil
}

// EnablePosPDO enables position output only for the current generation.
func (d *MasterDevice) EnablePosPDO(
	enabled bool,
	generation ...uint64,
) {
	if enabled {
		seq := channels.EmergencySeq()
		if len(generation) != 0 {
			seq = generation[0]
		}

		if channels.MotionInterlocked() || seq != channels.EmergencySeq() {
			return
		}

		d.commandEmergencySeq.Store(seq)
	}

	d.pdoPosEnabled.Store(enabled)

	if !enabled {
		d.ppRelativeCommand.Store(nil)
	}

	if enabled {
		d.pdoJogEnabled.Store(false)
		d.ppSetpointPending.Store(true)
	}
}

// SetTargetPositionPDO prepares the existing PP position target.
func (d *MasterDevice) SetTargetPositionPDO(targetPosition int32) error {
	// Reset also uses this setter to prepare a position hold.
	if !d.PdoPosReady {
		return fmt.Errorf("SetTargetPositionPDO: PdoPosReady=false — RxPDO not configured")
	}

	d.ppPrepareError.Store(nil)
	d.ppLatchRecord.Store(nil)
	d.ppRelativeCommand.Store(nil)
	d.desiredTargetPosition.Store(targetPosition)
	d.ppSetpointPending.Store(true)

	return nil
}

// sdoReadStatusword is for pre-activation use only.
func sdoReadStatusword(
	master *C.ec_master_t,
	position int,
) (uint16, error) {
	var v C.uint16_t
	var abortCode C.uint32_t

	ret := C.sdo_upload(
		master,
		C.uint16_t(position),
		0x6041,
		0x00,
		(*C.uint8_t)(unsafe.Pointer(&v)),
		C.uint16Size(),
		&abortCode,
	)

	if ret < 0 {
		return 0, fmt.Errorf(
			"sdoReadStatusword: sdo_upload failed ret=%d abort=0x%08X",
			int(ret),
			uint32(abortCode),
		)
	}

	return uint16(v), nil
}

// sdoWriteControlword is for pre-activation use only.
func sdoWriteControlword(
	master *C.ec_master_t,
	position int,
	cw uint16,
) error {
	v := C.uint16_t(cw)
	var abortCode C.uint32_t

	ret := C.sdo_download(
		master,
		C.uint16_t(position),
		0x6040,
		0x00,
		(*C.uint8_t)(unsafe.Pointer(&v)),
		C.uint16Size(),
		&abortCode,
	)

	if ret < 0 {
		return fmt.Errorf(
			"sdoWriteControlword: sdo_download 0x%04X failed ret=%d abort=0x%08X",
			cw,
			int(ret),
			uint32(abortCode),
		)
	}

	return nil
}
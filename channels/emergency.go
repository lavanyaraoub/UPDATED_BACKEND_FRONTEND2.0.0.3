package channels

import "sync/atomic"

// The low bit is the emergency latch; the remaining bits are its generation.
// One atomic word prevents a reader observing a cleared latch with an old
// generation. Runtime cancellation does not replace the hardware safety chain.
var emergencyState atomic.Uint64
var emergencyResetActive atomic.Bool
var emergencyRecoveryState atomic.Uint64
var programEmergencyScope atomic.Uint64

func init() { emergencyRecoveryState.Store(^uint64(0)) }

func TriggerEmergency() {
	for {
		old := emergencyState.Load()
		// Duplicate entry points are idempotent, except during Reset: a new
		// emergency then must revoke any recovery permission immediately.
		if old&1 != 0 && !emergencyResetActive.Load() {
			return
		}
		next := ((old >> 1) + 1) << 1 | 1
		if emergencyState.CompareAndSwap(old, next) {
			return
		}
	}
}

func EmergencyActive() bool { return emergencyState.Load()&1 != 0 }
func EmergencySeq() uint64 { return emergencyState.Load() >> 1 }
// The executor serializes program runs. A handler entering late must use the
// run's immutable scope, not capture a new generation after a fast Reset.
func CaptureProgramEmergencyScope() uint64 {
	seq := EmergencySeq()
	programEmergencyScope.Store(seq)
	return seq
}
func ProgramEmergencyScope() uint64 { return programEmergencyScope.Load() }
func MotionInterlocked() bool {
	return EmergencyActive() || emergencyResetActive.Load()
}

// BeginEmergencyReset blocks commands and invalidates the current execution
// generation even when Reset was pressed without a preceding emergency.
// Return the exact state token; a later emergency makes that token obsolete.
func BeginEmergencyReset() uint64 {
	emergencyResetActive.Store(true)
	for {
		old := emergencyState.Load()
		next := ((old >> 1) + 1) << 1 | 1
		if emergencyState.CompareAndSwap(old, next) {
			return next
		}
	}
}

// AuthorizeEmergencyRecovery permits only the cyclic state machine to recover.
// MotionInterlocked remains true throughout recovery.
func AuthorizeEmergencyRecovery(token uint64) bool {
	if !emergencyResetActive.Load() || emergencyState.Load() != token {
		return false
	}
	emergencyRecoveryState.Store(token)
	return emergencyState.Load() == token
}

func EmergencyQuickStopRequired() bool {
	state := emergencyState.Load()
	return state&1 != 0 && !(emergencyResetActive.Load() && emergencyRecoveryState.Load() == state)
}

// FinishEmergencyReset clears the latch only for this exact successful reset.
// A failed reset, or an emergency received during recovery, remains latched.
func FinishEmergencyReset(token uint64, successful bool) bool {
	cleared := successful && emergencyState.CompareAndSwap(token, token &^ 1)
	emergencyRecoveryState.Store(^uint64(0))
	emergencyResetActive.Store(false)
	return cleared
}

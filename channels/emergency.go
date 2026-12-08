package channels

import "sync/atomic"

// Emergency latch.
//
// An emergency stop must cancel ALL motion immediately and keep it cancelled
// until the operator explicitly resets the system. The original design relied
// on several asynchronous messages (reset / stop_prog_exec / driver action)
// arriving in a particular order. The in-flight move was aborted first, which
// woke the program executor, and the executor then saw StopExecution=false
// (ExecutionContext.Reset() clears it) and started the NEXT program line a few
// milliseconds before the stop message arrived.
//
// The latch below is set synchronously, from the very first line of every
// emergency entry point, before anything that could unblock a waiting move.
// Both the executor and the motion entry points consult it directly, so no
// message ordering can let a new move start while an emergency is active.
//
// emergencySeq counts emergencies. A program run records the value when it
// starts; if the counter has changed the run is dead even after the latch has
// been cleared by Reset, so a late-waking goroutine can never resume it.
var (
	emergencyActive atomic.Bool
	emergencySeq    atomic.Uint64
)

// TriggerEmergency latches the emergency state. It is safe to call from any
// goroutine and is idempotent for a single press: only the transition from
// "clear" to "latched" advances the sequence number.
func TriggerEmergency() {
	if emergencyActive.CompareAndSwap(false, true) {
		emergencySeq.Add(1)
	}
}

// ClearEmergency releases the latch. Only the operator Reset path calls this.
func ClearEmergency() { emergencyActive.Store(false) }

// EmergencyActive reports whether an emergency is currently latched.
func EmergencyActive() bool { return emergencyActive.Load() }

// EmergencySeq returns the number of emergencies triggered so far.
func EmergencySeq() uint64 { return emergencySeq.Load() }

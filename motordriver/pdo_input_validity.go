package motordriver

import (
	"fmt"
	"time"

	logger "EtherCAT/logger"
)

// Process-data validity.
//
// When the control program stalls (seen: ~600 ms on 2026-12-05 12:50:28,
// followed by drive Err 80), the first EtherCAT exchanges afterwards are not
// complete and the drive's inputs arrive as zeros. The software used to take
// them as real: position 0 (a false multi-turn seam jump) and digital inputs
// 0, which reads as NOT and POT both triggered (they are active-low).
//
// The cyclic task now checks the domain working counter every cycle. When it
// is not COMPLETE for wkcBadThreshold cycles in a row, position and digital
// inputs keep their last good value.
// The statusword and error code are still read, so a drive fault is still
// detected and alarmed.
//
// Safety net: until a COMPLETE exchange has been seen at least once for a
// device, inputs are always accepted (old behaviour), so a setup whose
// working counter never reports COMPLETE is not frozen by this check.

// Working counter states, as ec_wc_state_t in ecrt.h.
const (
	wcZero       = 0
	wcIncomplete = 1
	wcComplete   = 2
)

const wkcLogInterval = time.Second

// wkcBadThreshold: a single missed frame is harmless (the EtherCAT master
// leaves the previous data in place) and happens about once a second on this
// machine. Inputs are held only when the exchange fails for this many cycles
// in a row (a real communication problem, as after the 12:50:28 stall).
const wkcBadThreshold = 3

const wkcSummaryInterval = 10 * time.Second

// inputsUsableForWC decides whether this cycle's inputs may be used.
func inputsUsableForWC(wcState int, seenComplete bool, badRun int32) bool {
	return wcState == wcComplete || !seenComplete || badRun < wkcBadThreshold
}

// notePDOWorkingCounter records this cycle's working-counter state for d and
// returns whether its inputs may be used. Called from the 1 ms cyclic task:
// it logs only when validity changes (at most once per second) plus a
// missed-frame summary every 10 s.
func (d *MasterDevice) notePDOWorkingCounter(wcState int) bool {
	var badRun int32
	if wcState == wcComplete {
		d.pdoWKCSeenComplete.Store(true)
		d.pdoWKCBadRun.Store(0)
	} else {
		badRun = d.pdoWKCBadRun.Add(1)
		if d.pdoWKCSeenComplete.Load() {
			d.pdoWKCMissed.Add(1)
		}
	}
	ok := inputsUsableForWC(wcState, d.pdoWKCSeenComplete.Load(), badRun)
	was := d.pdoInputsValid.Swap(ok)
	d.pdoWKCLastState.Store(int32(wcState))

	now := time.Now().UnixNano()
	if was != ok && d.pdoWKCSeenComplete.Load() &&
		now-d.pdoWKCLastLogNanos.Load() >= int64(wkcLogInterval) {
		d.pdoWKCLastLogNanos.Store(now)
		if ok {
			go logger.Info(fmt.Sprintf("[PDO-WKC] %s EtherCAT exchange OK again — inputs used", d.Name))
		} else {
			go logger.Warn(fmt.Sprintf("[PDO-WKC] %s EtherCAT exchange failed %d cycles in a row (%s) — inputs held at last good value",
				d.Name, badRun, wcName(wcState)))
		}
	}

	last := d.pdoWKCSummaryNanos.Load()
	if last == 0 {
		d.pdoWKCSummaryNanos.Store(now)
	} else if now-last >= int64(wkcSummaryInterval) {
		d.pdoWKCSummaryNanos.Store(now)
		if n := d.pdoWKCMissed.Swap(0); n > 0 {
			go logger.Warn(fmt.Sprintf("[PDO-WKC] %s %d missed EtherCAT frames in the last %v (cyclic timing — check real-time priority)",
				d.Name, n, wkcSummaryInterval))
		}
	}
	return ok
}

func wcName(s int) string {
	switch s {
	case wcZero:
		return "ZERO"
	case wcIncomplete:
		return "INCOMPLETE"
	case wcComplete:
		return "COMPLETE"
	}
	return fmt.Sprintf("?%d", s)
}

// inputSampleUsable is used by the I/O listeners: reject samples taken while
// the exchange is incomplete, and all-zero A6 input words.
func inputSampleUsable(d *MasterDevice, di int) bool {
	if d.pdoWKCSeenComplete.Load() && !d.pdoInputsValid.Load() {
		return false
	}
	return di != 0
}

package motordriver

import "time"

// positionTracker64 adapts Sumit's adjacent-sample unwrap algorithm. Only the
// cyclic owner calls observe. It is diagnostic: the fixed wrapped endpoint
// planner and its 25-pulse acceptance remain the authority for motion.
// Epoch changes explicitly re-seed the origin; continuity is never silently
// restored across a long gap, drive fault or implausible jump.
type positionTracker64 struct {
	last               int32
	logical, crossings int64
	lastValid          time.Time
	epoch              uint64
	seeded, lost       bool
}

type positionTrackingResult struct {
	LogicalPosition int64
	WrapCrossings   int64
	TrackingEpoch   uint64
	TrackingValid   bool
}

func (t *positionTracker64) observe(raw int32, at time.Time, valid bool, period int64, epoch uint64) positionTrackingResult {
	if epoch != t.epoch {
		*t = positionTracker64{epoch: epoch}
	}
	result := func(ready bool) positionTrackingResult {
		return positionTrackingResult{t.logical, t.crossings, t.epoch, ready}
	}
	if !valid || at.IsZero() {
		return result(false)
	}
	if t.lost {
		return result(false)
	}
	if !t.seeded {
		t.last, t.logical, t.lastValid, t.seeded = raw, int64(raw), at, true
		return result(true)
	}
	gap := at.Sub(t.lastValid)
	if gap <= 0 || gap > 20*time.Millisecond {
		t.lost = true
		return result(false)
	}
	rawJump := int64(raw) - int64(t.last)
	delta := int64(int32(uint32(raw) - uint32(t.last)))
	wrapped := rawJump != delta
	if period > 0 {
		// Adjacent movement must be less than half the configured range.
		// Reject quarter-range jumps rather than interpreting gross changes
		// (for example an encoder reset) as normal motion.
		r := delta % period
		if r < 0 {
			r += period
		}
		if r > period/2 {
			r -= period
		}
		wrapped = wrapped || r != delta
		delta = r
		if delta > period/4 || delta < -period/4 {
			t.lost = true
			return result(false)
		}
	}
	// Explicitly reject the otherwise ambiguous half-int32-range jump.
	if delta == -2147483648 {
		t.lost = true
		return result(false)
	}
	const maximum = int64(9223372036854775807)
	const minimum = -maximum - 1
	if (delta > 0 && t.logical > maximum-delta) || (delta < 0 && t.logical < minimum-delta) {
		t.lost = true
		return result(false)
	}
	if wrapped {
		t.crossings++
	}
	t.logical += delta
	t.last, t.lastValid = raw, at
	return result(true)
}

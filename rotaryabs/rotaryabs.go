// Package rotaryabs holds the position arithmetic for a rotary table driven
// by a Panasonic MINAS A6 in "infinite rotation absolute" mode (Pr0.15 = 4).
//
// Background
//
//	In Pr0.15 = 2 (absolute, multi-turn overflow ignored) the drive reports
//	0x6064 as an ever-growing signed 32-bit count. With 120000 counts/degree
//	(43,200,000 counts per table revolution) the count leaves the int32 range
//	after ~49.7 table revolutions in one direction, and the multi-turn counter
//	wraps at a motor-revolution count that is not a multiple of the 1:300
//	gearbox, so the power-up position is wrong after an overflow.
//
//	In Pr0.15 = 4 the multi-turn data wraps at Pr6.88 (upper limit). With
//	Pr6.88 = gear ratio - 1 (299 for 1:300) one wrap of the multi-turn counter is
//	exactly one table revolution, so the absolute position is always valid
//	after power-up and the reported position stays inside [0, ModuloCounts).
//
// Design rules used by the motordriver package
//
//  1. The raw 0x6064 value is converted every PDO cycle into a continuous
//     64-bit logical position (Tracker). All motion maths in modulo mode uses
//     the logical position, so there is no seam and no 32-bit limit.
//  2. Targets are never sent as absolute 0x607A values in modulo mode. The
//     goal is planned in the logical frame and sent to the drive as a
//     RELATIVE Profile Position move (controlword bit 6). A relative delta is
//     bounded by the move length, so it can never overflow, whichever way the
//     drive wraps 0x6064 internally.
//  3. The angle is (logical - home) reduced modulo one table revolution.
//     ModuloCounts must be a whole number of table revolutions so this stays
//     exact across power cycles.
//  4. Everything here is pure integer math with no cgo so it can be unit
//     tested on a development machine.
package rotaryabs

import (
	"errors"
	"fmt"
	"math"
)

// InfiniteRotationMode is the Pr0.15 value for the A6 infinite rotation
// absolute function.
const InfiniteRotationMode = 4

// Config is the absolute-encoder setup expected for one axis. It is read from
// the motion.absolute_encoder block of the drive YAML.
type Config struct {
	// Mode is the expected Pr0.15 value. 0 means "not managed": the legacy
	// linear behaviour is used and nothing in this package is applied.
	Mode int
	// MultiTurnUpperLimit is the expected Pr6.88 value (gear ratio - 1).
	MultiTurnUpperLimit int
	// ModuloCounts is the range of 0x6064 in command units:
	// (Pr6.88 + 1) x command units per motor revolution.
	ModuloCounts int64
	// VerifyParameters reads Pr0.15, Pr6.88 and 0x60F2 back from the drive at
	// startup and blocks absolute positioning if they do not match.
	VerifyParameters bool
	// ExpectedPositioningOption is the expected 0x60F2 value. 2 = relative
	// moves are measured from the position actual value (0x6064).
	ExpectedPositioningOption int
}

// Enabled reports whether the infinite-rotation (modulo) behaviour applies.
func (c Config) Enabled() bool {
	return c.Mode == InfiniteRotationMode && c.ModuloCounts > 0
}

// Modulo returns ModuloCounts when enabled, otherwise 0 (= linear).
func (c Config) Modulo() int64 {
	if !c.Enabled() {
		return 0
	}
	return c.ModuloCounts
}

// Validate checks that the configuration is internally consistent with the
// degree scaling used by the application.
func (c Config) Validate(driveXRatio int) error {
	if c.Mode == 0 {
		return nil
	}
	if c.Mode != InfiniteRotationMode {
		return fmt.Errorf("absolute_encoder.mode=%d is not supported; use %d or remove the block",
			c.Mode, InfiniteRotationMode)
	}
	if driveXRatio <= 0 {
		return errors.New("absolute_encoder: drive_x_ratio must be positive")
	}
	if c.ModuloCounts <= 0 {
		return errors.New("absolute_encoder.modulo_counts must be positive in mode 4")
	}
	if c.ModuloCounts > math.MaxInt32 {
		return fmt.Errorf("absolute_encoder.modulo_counts=%d does not fit the 32-bit position object",
			c.ModuloCounts)
	}
	if c.MultiTurnUpperLimit <= 0 {
		return errors.New("absolute_encoder.multiturn_upper_limit (Pr6.88) must be positive in mode 4")
	}
	// (Pr6.88 + 1) motor revolutions must be a whole number of command units
	// each; otherwise multiturn_upper_limit does not match the gearbox that
	// modulo_counts was computed for.
	if c.ModuloCounts%int64(c.MultiTurnUpperLimit+1) != 0 {
		return fmt.Errorf(
			"absolute_encoder.modulo_counts=%d is not divisible by Pr6.88+1=%d; "+
				"multiturn_upper_limit must be gearbox ratio - 1 for this modulo",
			c.ModuloCounts, c.MultiTurnUpperLimit+1)
	}
	perTableRev := int64(360) * int64(driveXRatio)
	if c.ModuloCounts%perTableRev != 0 {
		return fmt.Errorf(
			"absolute_encoder.modulo_counts=%d is not a whole number of table revolutions "+
				"(%d counts each); the angle would drift after every wrap. "+
				"Set Pr6.88 so (Pr6.88+1) motor revolutions = whole table revolutions",
			c.ModuloCounts, perTableRev)
	}
	return nil
}

// Frame identifies the coordinate frame a home calibration was captured in.
// A calibration captured in a different frame (for example in Pr0.15 = 2
// before the switch) is meaningless in this one and must be redone.
func (c Config) Frame() string {
	if !c.Enabled() {
		return ""
	}
	return fmt.Sprintf("pr0.15=%d;pr6.88=%d;modulo=%d", c.Mode, c.MultiTurnUpperLimit, c.ModuloCounts)
}

// Mod returns v reduced into [0, m). With m <= 0 it returns v unchanged.
func Mod(v, m int64) int64 {
	if m <= 0 {
		return v
	}
	r := v % m
	if r < 0 {
		r += m
	}
	return r
}

// ShortestDiff returns a-b as the shortest signed distance on a circle of m
// counts, in (-m/2, m/2]. With m <= 0 it returns the plain difference.
//
// Use it for "how far is the axis from X" questions (tolerance checks,
// settle checks, stability checks). Never use it to derive a move delta:
// a planned 300-degree move would be turned into a -60-degree one.
func ShortestDiff(a, b, m int64) int64 {
	d := a - b
	if m <= 0 {
		return d
	}
	d = Mod(d, m)
	if d > m/2 {
		d -= m
	}
	return d
}

// Abs64 returns |v|.
func Abs64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

// Tracker turns the raw 32-bit 0x6064 value into a continuous 64-bit
// "logical" position. It is fed once per PDO cycle by a single goroutine.
//
// It is correct whichever way the drive wraps 0x6064 in mode 4:
//   - wrap at the modulo (expected for Pr0.15 = 4): a jump of +-modulo
//     between two 1 ms samples is recognised as a seam crossing;
//   - wrap at 2^32 (plain two's-complement overflow): removed by doing the
//     sample-to-sample difference in 32-bit arithmetic;
//   - a jump of a whole number of modulos (for example the drive re-reporting
//     its absolute position after its own restart) is also absorbed.
//
// A real movement between two 1 ms samples is many orders of magnitude
// smaller than modulo/2 (21,600,000 counts = 180 degrees of table), so it is
// never mistaken for a wrap.
type Tracker struct {
	modulo  int64
	last    int32
	logical int64
	seeded  bool
	// Wraps counts seam crossings observed (for diagnostics).
	Wraps int64
	// LastJump is the raw jump of the last seam crossing (for diagnostics:
	// tells whether the drive wraps at modulo or at 2^32).
	LastJump int64
}

// NewTracker returns a tracker for the given modulo (0 = linear).
func NewTracker(modulo int64) *Tracker { return &Tracker{modulo: modulo} }

// Reset forgets the history; the next Update re-seeds from the raw value.
func (t *Tracker) Reset() { t.seeded = false }

// Update feeds one raw sample and returns the logical position and whether a
// seam crossing was absorbed.
func (t *Tracker) Update(raw int32) (int64, bool) {
	if !t.seeded {
		t.last = raw
		t.logical = int64(raw)
		t.seeded = true
		return t.logical, false
	}
	rawJump := int64(raw) - int64(t.last)
	d := int64(int32(uint32(raw) - uint32(t.last))) // removes 2^32 wraps
	wrapped := d != rawJump
	if t.modulo > 0 {
		if r := ShortestDiff(d, 0, t.modulo); r != d { // removes k*modulo jumps
			d = r
			wrapped = true
		}
	}
	if wrapped {
		t.Wraps++
		t.LastJump = rawJump
	}
	t.last = raw
	t.logical += d
	return t.logical, wrapped
}

// FitsInt32 reports whether v can be sent in a 32-bit PDO object.
func FitsInt32(v int64) bool {
	return v >= math.MinInt32 && v <= math.MaxInt32
}

// NearestIntegerQuotient returns the integer closest to num/den (den > 0).
func NearestIntegerQuotient(num, den int64) int64 {
	if den <= 0 {
		return 0
	}
	if num >= 0 {
		return (num + den/2) / den
	}
	return -((-num + den/2) / den)
}

// GoalPlan is a planned absolute-indexing target.
type GoalPlan struct {
	// Goal is the encoder target. In linear mode it is the absolute 0x607A
	// value. In modulo mode it is in the Tracker's logical frame and must only
	// be sent to the drive as a relative move (Goal - logical position now).
	Goal int64
	// PlanRaw is the position (raw in linear mode, logical in modulo mode)
	// the plan was built from.
	PlanRaw int64
	// Modulo is 0 for linear mode.
	Modulo int64
}

// Travel returns the planned signed travel in counts.
func (p GoalPlan) Travel() int64 { return p.Goal - p.PlanRaw }

// ResidualFrom returns goal - actual, where actual is in the same frame as
// the plan (raw in linear mode, logical in modulo mode).
func (p GoalPlan) ResidualFrom(actual int64) int64 {
	return p.Goal - actual
}

// PlanAbsoluteGoal builds the encoder target for an absolute angle.
//
//	homeRaw            raw count representing machine 0 degrees
//	currentRaw         raw count now (linear) or logical position (modulo)
//	countsPerDegree    drive_x_ratio
//	compDestination    destination + pitch - backlash, in degrees
//	compPath           signed planned path + pitch - backlash, in degrees
//	modulo             0 for linear mode
//
// The target is the calibrated count for the destination, shifted by whole
// table revolutions to the copy closest to currentRaw + compPath. This keeps
// the CW/CCW decision of the existing path planner and gives the same
// encoder count for the same angle every time.
func PlanAbsoluteGoal(homeRaw, currentRaw int64, countsPerDegree int64,
	compDestination, compPath float64, modulo int64) (GoalPlan, error) {

	if countsPerDegree <= 0 {
		return GoalPlan{}, errors.New("countsPerDegree must be positive")
	}
	for _, v := range []float64{compDestination, compPath} {
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return GoalPlan{}, errors.New("non-finite motion value")
		}
	}
	perRev := 360 * countsPerDegree
	if modulo > 0 {
		// Bring home into the same frame as the current reading so the
		// revolution selection below works on small numbers.
		homeRaw = currentRaw + ShortestDiff(homeRaw, currentRaw, perRev)
	}
	canonical := homeRaw + int64(math.Round(compDestination*float64(countsPerDegree)))
	approx := currentRaw + int64(math.Round(compPath*float64(countsPerDegree)))
	rev := NearestIntegerQuotient(approx-canonical, perRev)
	goal := canonical + rev*perRev

	plan := GoalPlan{Goal: goal, PlanRaw: currentRaw, Modulo: modulo}
	if modulo > 0 {
		if !FitsInt32(plan.Travel()) {
			return plan, fmt.Errorf("relative travel %d does not fit int32", plan.Travel())
		}
	} else if !FitsInt32(goal) {
		return plan, fmt.Errorf("absolute target overflow: goal=%d allowed=[%d,%d]",
			goal, int64(math.MinInt32), int64(math.MaxInt32))
	}
	return plan, nil
}

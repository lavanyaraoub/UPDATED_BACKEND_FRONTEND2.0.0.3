//go:build unit

package motordriver

import (
	"math"
	"strings"
	"testing"

	ethercatDevice "EtherCAT/ethercatdevicedatatypes"
	"EtherCAT/rotaryabs"
	"EtherCAT/settings"
)

const (
	m4Ratio  = 120000                 // counts per degree, configs/a6minas.yml
	m4PerRev = int64(360 * m4Ratio)   // 43,200,000
	m4Modulo = m4PerRev               // Pr6.88 = 299, 1:300 gearbox
	m4Name   = "M4TEST"
)

func m4Config() rotaryabs.Config {
	return rotaryabs.Config{
		Mode: 4, MultiTurnUpperLimit: 299, ModuloCounts: m4Modulo,
		VerifyParameters: true, ExpectedPositioningOption: 2,
	}
}

// m4Device returns a mode-4 axis whose logical tracker has been seeded with raw.
func m4Device(raw int32) *MasterDevice {
	d := &MasterDevice{
		Name:   m4Name,
		Device: ethercatDevice.Device{Name: m4Name, DriveXRatio: m4Ratio},
		AbsCfg: m4Config(),
	}
	d.PdoPosReady = true
	d.PDOPos.Store(raw)
	d.updateLogicalPosition(raw)
	return d
}

func m4Settings(home int32, frame string) {
	settings.SetDriverSettings(m4Name, settings.DriverSettings{
		HomingValid:    true,
		HomingApos:     home,
		HomingAbsFrame: frame,
	})
}

// feed simulates the PDO loop: the drive moves by delta, wrapping 0x6064 at
// the modulo, sampled in 1 ms steps of at most 48,000 counts.
func feed(d *MasterDevice, delta int64) {
	step := int64(48000)
	if delta < 0 {
		step = -step
	}
	for moved := int64(0); moved != delta; {
		s := step
		if rotaryabs.Abs64(delta-moved) < rotaryabs.Abs64(step) {
			s = delta - moved
		}
		raw := int32(rotaryabs.Mod(int64(d.PDOPos.Load())+s, m4Modulo))
		d.PDOPos.Store(raw)
		d.updateLogicalPosition(raw)
		moved += s
	}
}

// ── Legacy axes are untouched ────────────────────────────────────────────

// The legacy formula, copied from the original calculateFixedAbsoluteGoal.
func legacyGoal(home, current int64, ratio int64, dest, path, pitch, backlash float64) int64 {
	perRev := 360 * ratio
	canonical := home + int64(math.Round((dest+pitch-backlash)*float64(ratio)))
	approx := current + int64(math.Round((path+pitch-backlash)*float64(ratio)))
	return canonical + nearestIntegerQuotient(approx-canonical, perRev)*perRev
}

func TestMode4_LegacyAxisGoalUnchanged(t *testing.T) {
	d := &MasterDevice{Name: m4Name, Device: ethercatDevice.Device{DriveXRatio: m4Ratio}}
	restore := setMasterDevicesForTest(d)
	defer restore()
	const home = int32(302379)
	m4Settings(home, "")

	cases := []struct {
		raw              int32
		dest, path, p, b float64
	}{
		{home, 30, 30, 0, 0},
		{home + 10*int32(m4Ratio), 300, -70, 0.002, 0.004},
		{-500_000_000, 359.9, -0.3, 0, 0},
		{1_900_000_000, 90, 45, 0, 0.004},
	}
	for _, c := range cases {
		d.PDOPos.Store(c.raw)
		got, err := calculateFixedAbsoluteGoal(d, c.dest, c.path, c.p, c.b)
		if err != nil {
			t.Fatalf("raw=%d: %v", c.raw, err)
		}
		want := legacyGoal(int64(home), int64(c.raw), m4Ratio, c.dest, c.path, c.p, c.b)
		if int64(got) != want {
			t.Fatalf("raw=%d dest=%v: got %d want %d", c.raw, c.dest, got, want)
		}
	}
}

func TestMode4_LegacyAxisStillOverflowsAsBefore(t *testing.T) {
	d := &MasterDevice{Name: m4Name, Device: ethercatDevice.Device{DriveXRatio: m4Ratio}}
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(0, "")
	d.PDOPos.Store(math.MaxInt32 - 1000)
	if _, err := calculateFixedAbsoluteGoal(d, 30, 30, 0, 0); err == nil ||
		!strings.Contains(err.Error(), "overflow") {
		t.Fatalf("expected overflow on a linear axis, got %v", err)
	}
}

// ── Mode 4 ───────────────────────────────────────────────────────────────

func TestMode4_RejectsHomeFromOtherFrame(t *testing.T) {
	d := m4Device(1000)
	restore := setMasterDevicesForTest(d)
	defer restore()

	m4Settings(500, "") // calibrated while the drive was in Pr0.15 = 2
	if _, err := calculateAbsoluteGoalPlan(d, 10, 10, 0, 0); err == nil ||
		!strings.Contains(err.Error(), "different absolute-encoder setup") {
		t.Fatalf("expected frame rejection, got %v", err)
	}
	m4Settings(500, d.AbsCfg.Frame())
	if _, err := calculateAbsoluteGoalPlan(d, 10, 10, 0, 0); err != nil {
		t.Fatalf("matching frame rejected: %v", err)
	}
}

func TestMode4_SetupErrorBlocksPositioning(t *testing.T) {
	d := m4Device(1000)
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(500, d.AbsCfg.Frame())
	d.setAbsSetupError("Pr0.15 is 2, expected 4")
	if _, err := calculateAbsoluteGoalPlan(d, 10, 10, 0, 0); err == nil ||
		!strings.Contains(err.Error(), "blocked") {
		t.Fatalf("expected block, got %v", err)
	}
	if _, _, err := captureAndSaveHomingCalibration(d); err == nil {
		t.Fatal("home capture must be refused while setup is unverified")
	}
}

func TestMode4_LegacyInt32APIRefusesMode4(t *testing.T) {
	d := m4Device(1000)
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(500, d.AbsCfg.Frame())
	if _, err := calculateFixedAbsoluteGoal(d, 10, 10, 0, 0); err == nil {
		t.Fatal("int32 API must refuse a mode-4 axis")
	}
}

func TestMode4_HomeOffsetNormalisedIntoWindow(t *testing.T) {
	d := m4Device(0)
	restore := setMasterDevicesForTest(d)
	defer restore()
	settings.SetDriverSettings(m4Name, settings.DriverSettings{HomingOffset: -10}) // -10 deg
	home, err := homingAposFromOffset(d, 100)
	if err != nil {
		t.Fatal(err)
	}
	if want := int32(m4Modulo + 100 - 10*m4Ratio); home != want {
		t.Fatalf("home=%d want %d", home, want)
	}
}

func TestMode4_PackedTargetNeverMixesFlagAndValue(t *testing.T) {
	d := m4Device(0)
	if err := d.SetRelativeTargetPDO(-5000); err != nil {
		t.Fatal(err)
	}
	if v, rel := d.loadPPTarget(); v != -5000 || !rel {
		t.Fatalf("relative: v=%d rel=%v", v, rel)
	}
	// Any reset/fault "hold at actual" call must clear the relative flag.
	_ = d.SetTargetPositionPDO(123456)
	if v, rel := d.loadPPTarget(); v != 123456 || rel {
		t.Fatalf("absolute: v=%d rel=%v", v, rel)
	}
}

func TestMode4_AngleAcrossSeamAndLogicalGrowth(t *testing.T) {
	d := m4Device(int32(m4Modulo - 6000)) // 0.05 deg before the seam
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(0, d.AbsCfg.Frame())

	deg, _ := currentPositionFromCounts(devicePositionCounts(d), m4Ratio, m4Name)
	if !almostEqual(deg, 359.95) {
		t.Fatalf("before seam: %v", deg)
	}
	feed(d, 12000) // cross the seam forwards by 0.1 deg
	deg, _ = currentPositionFromCounts(devicePositionCounts(d), m4Ratio, m4Name)
	if !almostEqual(deg, 0.05) {
		t.Fatalf("after seam: %v (raw=%d logical=%d)", deg, d.PDOPos.Load(), d.LogicalPos.Load())
	}
	if d.LogicalPos.Load() <= int64(d.PDOPos.Load()) {
		t.Fatal("logical position should have continued past the modulo")
	}
}

// The field failure: index 30 deg CW for 1000 table revolutions. Every plan
// succeeds, every relative set-point is exactly 30 deg, the axis lands
// exactly on target, and the displayed angle is right.
func TestMode4_ThousandRevolutionsOneDirection(t *testing.T) {
	const home = int32(302379)
	d := m4Device(home)
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(home, d.AbsCfg.Frame())

	want := int64(30 * m4Ratio)
	for i := 1; i <= 12*1000; i++ {
		dest := math.Mod(float64(i)*30, 360)
		plan, err := calculateAbsoluteGoalPlan(d, dest, 30, 0, 0)
		if err != nil {
			t.Fatalf("move %d: %v", i, err)
		}
		delta := plan.Goal - d.positionForMath()
		if delta != want {
			t.Fatalf("move %d: delta=%d want %d", i, delta, want)
		}
		feed(d, delta)
		if r := plan.ResidualFrom(d.positionForMath()); r != 0 {
			t.Fatalf("move %d: residual=%d", i, r)
		}
		deg, _ := currentPositionFromCounts(devicePositionCounts(d), m4Ratio, m4Name)
		if !almostEqual(deg, dest) && !(dest == 0 && almostEqual(deg, 360)) {
			t.Fatalf("move %d: display=%v want %v", i, deg, dest)
		}
		if raw := int64(d.PDOPos.Load()); raw < 0 || raw >= m4Modulo {
			t.Fatalf("move %d: simulated raw left window: %d", i, raw)
		}
	}
}

// Reversing after a long one-way run must use the short path and land
// exactly, including the CCW backlash compensation.
func TestMode4_ReverseAfterLongRunWithBacklash(t *testing.T) {
	d := m4Device(0)
	restore := setMasterDevicesForTest(d)
	defer restore()
	m4Settings(0, d.AbsCfg.Frame())
	feed(d, 500*m4PerRev+90*m4Ratio) // 500 revs + 90 deg, way past int32

	plan, err := calculateAbsoluteGoalPlan(d, 45, -45, 0, 0.004)
	if err != nil {
		t.Fatal(err)
	}
	want := -int64(math.Round((45 + 0.004) * m4Ratio))
	if plan.Travel() != want {
		t.Fatalf("travel=%d want %d", plan.Travel(), want)
	}
	feed(d, plan.Goal-d.positionForMath())
	if r := plan.ResidualFrom(d.positionForMath()); r != 0 {
		t.Fatalf("residual=%d", r)
	}
}

// Validation of the YAML block catches a modulo that is not a whole number
// of table revolutions, and a non-A6 drive.
func TestMode4_ApplyConfigValidation(t *testing.T) {
	d := m4Device(0)
	d.Device.DriveType = "a6_minas"
	d.AbsCfg.VerifyParameters = false
	if msg := applyAbsoluteEncoderConfig(d); msg != "" {
		t.Fatalf("valid config rejected: %s", msg)
	}
	d.AbsCfg.ModuloCounts = m4Modulo + 1 // not a whole table revolution, not divisible by 300
	if msg := applyAbsoluteEncoderConfig(d); !strings.Contains(msg, "modulo_counts") {
		t.Fatalf("bad modulo accepted: %q", msg)
	}
	d.AbsCfg = m4Config()
	d.AbsCfg.VerifyParameters = false
	d.AbsCfg.MultiTurnUpperLimit = 89 // 1:90 value on a 1:300 machine
	if msg := applyAbsoluteEncoderConfig(d); msg != "" {
		// 43,200,000 / 90 is whole, so this one is NOT detectable in software;
		// only the drive read-back of Pr6.88 vs the YAML catches it.
		t.Logf("note: %s", msg)
	}
	d.AbsCfg = m4Config()
	d.AbsCfg.VerifyParameters = false
	d.Device.DriveType = "delta_asda2e"
	if msg := applyAbsoluteEncoderConfig(d); !strings.Contains(msg, "only implemented") {
		t.Fatalf("non-A6 accepted: %q", msg)
	}
}

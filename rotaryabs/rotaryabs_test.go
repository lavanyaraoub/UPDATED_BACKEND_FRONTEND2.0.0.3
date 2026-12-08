package rotaryabs

import (
	"math"
	"testing"
)

const (
	ratio  = int64(120000)        // counts per degree (a6minas.yml)
	perRev = 360 * ratio          // 43,200,000 counts per table revolution
	modulo = perRev               // Pr6.88 = 299 with a 1:300 gearbox
	maxI32 = int64(math.MaxInt32) // 2,147,483,647
)

func TestModAndShortestDiff(t *testing.T) {
	cases := []struct{ a, b, m, want int64 }{
		{10, 5, 100, 5},
		{5, 10, 100, -5},
		{2, 98, 100, 4},  // across the seam forwards
		{98, 2, 100, -4}, // across the seam backwards
		{50, 0, 100, 50}, // exactly half: positive side
		{7, 3, 0, 4},     // linear
	}
	for _, c := range cases {
		if got := ShortestDiff(c.a, c.b, c.m); got != c.want {
			t.Errorf("ShortestDiff(%d,%d,%d)=%d want %d", c.a, c.b, c.m, got, c.want)
		}
	}
	if Mod(-1, 100) != 99 || Mod(100, 100) != 0 || Mod(-201, 100) != 99 {
		t.Fatal("Mod wrong")
	}
}

func TestValidate(t *testing.T) {
	ok := Config{Mode: 4, MultiTurnUpperLimit: 299, ModuloCounts: modulo}
	if err := ok.Validate(int(ratio)); err != nil {
		t.Fatalf("valid config rejected: %v", err)
	}
	bad := ok
	bad.ModuloCounts = modulo + 1
	if err := bad.Validate(int(ratio)); err == nil {
		t.Fatal("non-integer table revolutions accepted")
	}
	bad = ok
	bad.Mode = 2
	if err := bad.Validate(int(ratio)); err == nil {
		t.Fatal("mode 2 accepted")
	}
	bad = ok
	bad.MultiTurnUpperLimit = 298 // 43,200,000 / 299 is not whole
	if err := bad.Validate(int(ratio)); err == nil {
		t.Fatal("Pr6.88 not matching the modulo accepted")
	}
	if err := (Config{}).Validate(int(ratio)); err != nil {
		t.Fatal("legacy (no block) must validate")
	}
	if (Config{}).Enabled() || (Config{}).Frame() != "" {
		t.Fatal("legacy config must be disabled")
	}
}

// The seam: target 359.9 deg from 0.1 deg, shortest path = -0.2 deg.
func TestPlanAcrossSeam(t *testing.T) {
	home := int64(1000)
	current := home + int64(0.1*float64(ratio)) // 0.1 deg
	p, err := PlanAbsoluteGoal(home, current, ratio, 359.9, -0.2, modulo)
	if err != nil {
		t.Fatal(err)
	}
	if p.Travel() != -int64(0.2*float64(ratio)) {
		t.Fatalf("travel=%d want %d", p.Travel(), -int64(0.2*float64(ratio)))
	}
}

// A planned long move must keep its length: 300 deg CW is not -60 deg.
func TestPlanKeepsLongPath(t *testing.T) {
	p, err := PlanAbsoluteGoal(0, 0, ratio, 300, 300, modulo)
	if err != nil {
		t.Fatal(err)
	}
	if p.Travel() != 300*ratio {
		t.Fatalf("travel=%d want %d", p.Travel(), 300*ratio)
	}
}

// Home captured in another revolution copy (or another wrap) still resolves
// to the same physical angle.
func TestHomeInAnyCopy(t *testing.T) {
	current := int64(5 * ratio) // 5 deg
	for _, home := range []int64{0, perRev, 3 * perRev, -7 * perRev, 900 * perRev} {
		p, err := PlanAbsoluteGoal(home, current, ratio, 90, 85, modulo)
		if err != nil {
			t.Fatal(err)
		}
		if p.Travel() != 85*ratio {
			t.Fatalf("home=%d travel=%d", home, p.Travel())
		}
	}
}

func TestTrackerModuloWrap(t *testing.T) {
	tr := NewTracker(modulo)
	tr.Update(int32(modulo - 3))
	l, w := tr.Update(2) // moved +5 across the seam
	if !w || l != modulo+2 {
		t.Fatalf("logical=%d wrapped=%v", l, w)
	}
	l, w = tr.Update(int32(modulo - 1)) // moved -3 back across
	if !w || l != modulo-1 {
		t.Fatalf("logical=%d wrapped=%v", l, w)
	}
}

func TestTracker32BitWrap(t *testing.T) {
	tr := NewTracker(modulo)
	tr.Update(math.MaxInt32 - 1)
	l, w := tr.Update(math.MinInt32 + 1) // +3 across 2^32
	if !w || l != maxI32+2 {
		t.Fatalf("logical=%d wrapped=%v", l, w)
	}
}

// The drive restarting and re-reporting its absolute position (raw jumps by
// a whole number of modulos) must not move the logical angle.
func TestTrackerAbsorbsWholeModuloJump(t *testing.T) {
	tr := NewTracker(modulo)
	tr.Update(int32(3*modulo + 777))
	l, _ := tr.Update(777)
	if Mod(l, perRev) != 777 {
		t.Fatalf("angle moved: logical=%d", l)
	}
}

func TestTrackerNormalMotionNotAWrap(t *testing.T) {
	tr := NewTracker(modulo)
	tr.Update(1000)
	// 6000 rpm motor = 100 rev/s; per 1 ms = 0.1 motor rev = 48000 counts.
	l, w := tr.Update(1000 + 48000)
	if w || l != 49000 {
		t.Fatalf("logical=%d wrapped=%v", l, w)
	}
}

type driveSim interface {
	move(delta int64)
	raw() int32
}

// Drive wraps 0x6064 at the modulo (expected Pr0.15 = 4 behaviour).
type wrapAtModulo struct{ p int64 }

func (d *wrapAtModulo) move(x int64) { d.p = Mod(d.p+x, modulo) }
func (d *wrapAtModulo) raw() int32   { return int32(d.p) }

// Drive lets 0x6064 run and overflow at 2^32.
type wrapAt32 struct{ p int32 }

func (d *wrapAt32) move(x int64) { d.p += int32(x) }
func (d *wrapAt32) raw() int32   { return d.p }

// The failure that motivated the change: index 30 deg CW forever.
// In linear mode the 32-bit target overflows before 50 revolutions; in
// modulo mode 1000 revolutions run with exact targets for either drive
// wrap behaviour, and every relative delta is a small, constant number.
func TestLongOneDirectionRun(t *testing.T) {
	const step = 30.0
	const moves = 12 * 1000 // 1000 table revolutions

	// Linear (today's code path): must fail before 50 revolutions.
	{
		raw := int64(0)
		failedAt := -1
		for i := 1; i <= moves; i++ {
			dest := math.Mod(float64(i)*step, 360)
			p, err := PlanAbsoluteGoal(0, raw, ratio, dest, step, 0)
			if err != nil {
				failedAt = i
				break
			}
			raw = p.Goal
		}
		revs := float64(failedAt) * step / 360
		if failedAt < 0 || revs > 50 {
			t.Fatalf("linear mode should overflow before 50 revs, failedAt=%d (%.1f revs)", failedAt, revs)
		}
		t.Logf("linear (Pr0.15=2) path overflows at move %d = %.1f table revolutions", failedAt, revs)
	}

	for name, drv := range map[string]driveSim{
		"drive wraps at modulo": &wrapAtModulo{p: 12345},
		"drive wraps at 2^32":   &wrapAt32{p: 12345},
	} {
		t.Run(name, func(t *testing.T) {
			home := int64(12345)
			tr := NewTracker(modulo)
			want := int64(step * float64(ratio))
			for i := 1; i <= moves; i++ {
				logical, _ := tr.Update(drv.raw())
				dest := math.Mod(float64(i)*step, 360)
				p, err := PlanAbsoluteGoal(home, logical, ratio, dest, step, modulo)
				if err != nil {
					t.Fatalf("move %d: %v", i, err)
				}
				delta := p.Goal - logical
				if delta != want {
					t.Fatalf("move %d: delta=%d want %d", i, delta, want)
				}
				// The drive executes the relative move; feed the tracker
				// in small 1 ms steps like the real PDO loop would.
				for moved := int64(0); moved < delta; moved += 48000 {
					s := int64(48000)
					if delta-moved < s {
						s = delta - moved
					}
					drv.move(s)
					tr.Update(drv.raw())
				}
				logical, _ = tr.Update(drv.raw())
				if r := p.ResidualFrom(logical); r != 0 {
					t.Fatalf("move %d: residual=%d", i, r)
				}
				angle := float64(Mod(logical-home, perRev)) / float64(ratio)
				if math.Abs(angle-dest) > 1e-9 {
					t.Fatalf("move %d: angle=%f want %f", i, angle, dest)
				}
			}
			t.Logf("1000 revolutions OK, seam crossings absorbed=%d lastJump=%d", tr.Wraps, tr.LastJump)
		})
	}
}

// The live BF drive (configs/a6minas_bf.yml, drive_x_ratio 30000) running
// the gm_codes/90 program B90; B180; B270; B0; M99 (G90, CW).
func TestBFDriveProgram90(t *testing.T) {
	const bfRatio = int64(30000)
	const bfPerRev = 360 * bfRatio // 10,800,000
	// 1:300 gearbox: Pr6.88 = 299, 36,000 command units per motor revolution.
	cfg := Config{Mode: 4, MultiTurnUpperLimit: 299, ModuloCounts: bfPerRev}
	if err := cfg.Validate(int(bfRatio)); err != nil {
		t.Fatal(err)
	}
	program := []float64{90, 180, 270, 0}

	// Today's linear maths: fails just before 199 revolutions.
	{
		raw, angle, failedAt := int64(302379), 0.0, -1
		for i := 0; i < 4*1000; i++ {
			dest := program[i%4]
			path := math.Mod(dest-angle+360, 360)
			p, err := PlanAbsoluteGoal(302379, raw, bfRatio, dest, path, 0)
			if err != nil {
				failedAt = i
				break
			}
			raw, angle = p.Goal, dest
		}
		revs := float64(failedAt) / 4
		if failedAt < 0 || revs < 198 || revs > 199 {
			t.Fatalf("expected linear overflow at ~198.8 revs, got move %d (%.2f revs)", failedAt, revs)
		}
		t.Logf("BF linear (Pr0.15=2) path overflows at move %d = %.2f table revolutions", failedAt, revs)
	}

	// Mode 4: 2000 revolutions, drive wraps 0x6064 at one table revolution.
	home := int64(302379)
	drv := int64(home)
	tr := NewTracker(bfPerRev)
	angle := 0.0
	for i := 0; i < 4*2000; i++ {
		logical, _ := tr.Update(int32(drv))
		dest := program[i%4]
		path := math.Mod(dest-angle+360, 360)
		p, err := PlanAbsoluteGoal(home, logical, bfRatio, dest, path, bfPerRev)
		if err != nil {
			t.Fatalf("move %d: %v", i, err)
		}
		delta := p.Goal - logical
		if delta != 90*bfRatio {
			t.Fatalf("move %d: delta=%d want %d", i, delta, 90*bfRatio)
		}
		for moved := int64(0); moved < delta; moved += 20000 {
			s := min(int64(20000), delta-moved)
			drv = Mod(drv+s, bfPerRev)
			tr.Update(int32(drv))
		}
		logical, _ = tr.Update(int32(drv))
		if r := p.ResidualFrom(logical); r != 0 {
			t.Fatalf("move %d: residual=%d", i, r)
		}
		got := float64(Mod(logical-home, bfPerRev)) / float64(bfRatio)
		if math.Abs(got-dest) > 1e-9 {
			t.Fatalf("move %d: angle=%f want %f", i, got, dest)
		}
		angle = dest
	}
}

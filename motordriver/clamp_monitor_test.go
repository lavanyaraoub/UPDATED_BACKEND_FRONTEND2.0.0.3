package motordriver

import (
	"testing"
	"time"
)

type clampMonHarness struct {
	now     time.Time
	enabled bool
	hmi     bool
	raised  int
}

func newClampMonHarness(t *testing.T) (*clampMonHarness, *MasterDevice) {
	h := &clampMonHarness{now: time.Unix(1000, 0), enabled: true}
	oldNow, oldEn, oldHMI, oldRaise := clampMonNow, clampMonEnabled, clampMonHMIAlarm, clampMonRaiseAlarm
	clampMonNow = func() time.Time { return h.now }
	clampMonEnabled = func(string) bool { return h.enabled }
	clampMonHMIAlarm = func() bool { return h.hmi }
	clampMonRaiseAlarm = func(string) { h.raised++; h.hmi = true }
	dev := &MasterDevice{Name: "CLMON"}
	t.Cleanup(func() {
		clampMonNow, clampMonEnabled, clampMonHMIAlarm, clampMonRaiseAlarm = oldNow, oldEn, oldHMI, oldRaise
		clampWatches.Delete(dev.Name)
	})
	return h, dev
}

func (h *clampMonHarness) step(d time.Duration) { h.now = h.now.Add(d) }

func TestClampMon_NotArmedNoAlarm(t *testing.T) {
	h, dev := newClampMonHarness(t)
	checkClampFeedback(dev, false)
	h.step(time.Second)
	checkClampFeedback(dev, false)
	if h.raised != 0 {
		t.Fatal("must not alarm before a clamp has been confirmed")
	}
}

func TestClampMon_LossAfterDebounceRaisesOnce(t *testing.T) {
	h, dev := newClampMonHarness(t)
	armClampMonitor(dev)
	checkClampFeedback(dev, true)

	checkClampFeedback(dev, false)
	h.step(150 * time.Millisecond)
	checkClampFeedback(dev, false)
	if h.raised != 0 {
		t.Fatal("within debounce: no alarm yet")
	}
	h.step(100 * time.Millisecond)
	checkClampFeedback(dev, false)
	if h.raised != 1 {
		t.Fatalf("expected 1 alarm after 250ms, got %d", h.raised)
	}
	h.step(5 * time.Second)
	checkClampFeedback(dev, false)
	if h.raised != 1 {
		t.Fatal("must not repeat while the HMI still shows the alarm")
	}
}

func TestClampMon_ShortGlitchIgnored(t *testing.T) {
	h, dev := newClampMonHarness(t)
	armClampMonitor(dev)
	for i := 0; i < 10; i++ {
		checkClampFeedback(dev, false)
		h.step(100 * time.Millisecond)
		checkClampFeedback(dev, true)
		h.step(10 * time.Millisecond)
	}
	if h.raised != 0 {
		t.Fatal("blips shorter than the debounce must not alarm")
	}
}

func TestClampMon_ReRaisedAfterResetWhileStillLost(t *testing.T) {
	h, dev := newClampMonHarness(t)
	armClampMonitor(dev)
	checkClampFeedback(dev, false)
	h.step(300 * time.Millisecond)
	checkClampFeedback(dev, false)
	h.hmi = false // operator Reset
	h.step(3 * time.Second)
	checkClampFeedback(dev, false)
	if h.raised != 2 {
		t.Fatalf("expected re-raise after Reset, got %d", h.raised)
	}
}

func TestClampMon_DeclampDisarms(t *testing.T) {
	h, dev := newClampMonHarness(t)
	armClampMonitor(dev)
	disarmClampMonitor(dev, "declamp")
	checkClampFeedback(dev, false)
	h.step(time.Second)
	checkClampFeedback(dev, false)
	if h.raised != 0 {
		t.Fatal("CL OFF during declamp/motion must not alarm")
	}
}

func TestClampMon_DisabledInSettingsDisarms(t *testing.T) {
	h, dev := newClampMonHarness(t)
	armClampMonitor(dev)
	h.enabled = false
	checkClampFeedback(dev, false)
	h.step(time.Second)
	h.enabled = true
	checkClampFeedback(dev, false)
	if h.raised != 0 {
		t.Fatal("cl_dl=0 must stop monitoring")
	}
}

func TestClampMon_CustomDebounce(t *testing.T) {
	h, dev := newClampMonHarness(t)
	dev.Device.ClampFeedbackDebounceMs = 1000
	armClampMonitor(dev)
	checkClampFeedback(dev, false)
	h.step(500 * time.Millisecond)
	checkClampFeedback(dev, false)
	if h.raised != 0 {
		t.Fatal("custom 1000ms debounce: no alarm at 500ms")
	}
	h.step(600 * time.Millisecond)
	checkClampFeedback(dev, false)
	if h.raised != 1 {
		t.Fatal("custom debounce: alarm expected after 1100ms")
	}
}

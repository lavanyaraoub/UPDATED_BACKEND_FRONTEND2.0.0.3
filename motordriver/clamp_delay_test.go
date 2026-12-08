package motordriver

import (
	"testing"
	"time"

	channels "EtherCAT/channels"
)

func TestClampDelayFor_ClampsRange(t *testing.T) {
	cases := map[int]time.Duration{
		-5:     0,
		0:      0,
		250:    250 * time.Millisecond,
		999999: MaxClampDelayMs * time.Millisecond,
	}
	for in, want := range cases {
		if got := clampDelayFor(in); got != want {
			t.Errorf("clampDelayFor(%d)=%v want %v", in, got, want)
		}
	}
}

func TestClampDwell_WaitsConfiguredTime(t *testing.T) {
	channels.ClearEmergency()
	dev := &MasterDevice{Name: "A"}
	start := time.Now()
	if !clampDwell(dev, "CLAMP_DELAY", 60, false) {
		t.Fatal("dwell should complete")
	}
	if el := time.Since(start); el < 60*time.Millisecond {
		t.Fatalf("dwell returned too early: %v", el)
	}
}

func TestClampDwell_DeclampAbortsOnEmergency(t *testing.T) {
	channels.ClearEmergency()
	t.Cleanup(channels.ClearEmergency)
	dev := &MasterDevice{Name: "A"}
	go func() {
		time.Sleep(30 * time.Millisecond)
		channels.TriggerEmergency()
	}()
	start := time.Now()
	if clampDwell(dev, "DECLAMP_DELAY", 2000, true) {
		t.Fatal("declamp dwell must abort on emergency")
	}
	if el := time.Since(start); el > 500*time.Millisecond {
		t.Fatalf("abort too slow: %v", el)
	}
}

func TestClampDwell_ClampNotAbortedByEmergency(t *testing.T) {
	channels.ClearEmergency()
	channels.TriggerEmergency()
	t.Cleanup(channels.ClearEmergency)
	dev := &MasterDevice{Name: "A"}
	if !clampDwell(dev, "CLAMP_DELAY", 20, false) {
		t.Fatal("clamp dwell must not abort: clamping is the safe direction")
	}
}

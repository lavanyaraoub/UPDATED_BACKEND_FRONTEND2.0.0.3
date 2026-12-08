package motordriver

import (
	"testing"
	"time"
)

func TestClampHoldVerdict(t *testing.T) {
	req := 500 * time.Millisecond
	cases := []struct {
		held, off bool
		heldFor   time.Duration
		want      string
	}{
		{true, true, 1500 * time.Millisecond, "ok"},
		{true, true, 500 * time.Millisecond, "ok"},
		{true, true, 200 * time.Millisecond, "short"},
		{false, true, 0, "notheld"},
		{true, false, 12 * time.Second, "stillon"},
	}
	for _, c := range cases {
		if got := clampHoldVerdict(c.held, c.off, c.heldFor, req); got != c.want {
			t.Errorf("held=%v off=%v heldFor=%v: got %q want %q", c.held, c.off, c.heldFor, got, c.want)
		}
	}
}

func TestClampHoldAfterConfirm_Default(t *testing.T) {
	d := &MasterDevice{}
	if clampHoldAfterConfirm(d) != 500*time.Millisecond {
		t.Fatal("default hold must be 500 ms (ROTARY sheet)")
	}
	d.Device.ClampHoldAfterConfirmMs = 800
	if clampHoldAfterConfirm(d) != 800*time.Millisecond {
		t.Fatal("configured hold not used")
	}
}

func TestPrepareStartupClampHold(t *testing.T) {
	withResetClampEnabled(t, true)
	d := &MasterDevice{Name: "A", PdoReady: true, PdoDigOutReady: true}
	prepareStartupClampHold([]*MasterDevice{d})
	if !d.pdoShutdownActive.Load() {
		t.Fatal("clamp enabled: servo must be held OFF at start-up")
	}
	if d.desiredDigOutVal.Load()&breakBit == 0 || d.desiredDigOutMask.Load() != 0xFFFFFFFF {
		t.Fatal("clamped state must be recorded and outputs owned")
	}
	if !holdClampOnReset(d) {
		t.Fatal("Reset must treat the start-up table as clamped")
	}
}

func TestPrepareStartupClampHold_DisabledKeepsOldBehaviour(t *testing.T) {
	withResetClampEnabled(t, false)
	d := &MasterDevice{Name: "A", PdoReady: true, PdoDigOutReady: true}
	prepareStartupClampHold([]*MasterDevice{d})
	if d.pdoShutdownActive.Load() || d.desiredDigOutVal.Load() != 0 {
		t.Fatal("cl_dl=0: start-up must be unchanged (servo enabled)")
	}
}

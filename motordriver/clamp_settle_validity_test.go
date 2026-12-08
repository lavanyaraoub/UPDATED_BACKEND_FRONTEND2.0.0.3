package motordriver

import (
	"testing"
	"time"
)

func newClampTestDev() *MasterDevice {
	d := &MasterDevice{Name: "CLSET", PdoDIReady: true}
	d.Device.ClampFeedbackDebounceMs = 100
	return d
}

// Reproduces the 12:51:55 log: CL ON ~10 ms, OFF ~480 ms, then stable.
// The clamp must be confirmed only after the stable period.
func TestA6_ReadClampSignal_WaitsOutBounce(t *testing.T) {
	a6 := A6Minas{}
	d := newClampTestDev()
	d.PDODI.Store(1 << 6)
	go func() {
		time.Sleep(10 * time.Millisecond)
		d.PDODI.Store(0)
		time.Sleep(150 * time.Millisecond)
		d.PDODI.Store(1 << 6)
	}()
	start := time.Now()
	ok, err := a6.readClampSignal(d, 2000)
	el := time.Since(start)
	if err != nil || !ok {
		t.Fatalf("expected clamp confirmed after bounce, got ok=%v err=%v", ok, err)
	}
	if el < 250*time.Millisecond {
		t.Fatalf("clamp confirmed during the bounce (after %v); must wait for stable CL", el)
	}
}

func TestA6_ReadClampSignal_NeverStable_Fails(t *testing.T) {
	a6 := A6Minas{}
	d := newClampTestDev()
	stop := make(chan struct{})
	defer close(stop)
	go func() { // toggles every 30 ms: never ON for 100 ms
		on := true
		for {
			select {
			case <-stop:
				return
			default:
			}
			if on {
				d.PDODI.Store(1 << 6)
			} else {
				d.PDODI.Store(0)
			}
			on = !on
			time.Sleep(30 * time.Millisecond)
		}
	}()
	ok, err := a6.readClampSignal(d, 400)
	if ok || err == nil {
		t.Fatal("chattering CL must end in clamp failed")
	}
}

func TestInputsUsableForWC(t *testing.T) {
	if !inputsUsableForWC(wcComplete, true, 0) {
		t.Fatal("complete exchange must be used")
	}
	if !inputsUsableForWC(wcZero, true, 1) || !inputsUsableForWC(wcZero, true, 2) {
		t.Fatal("one or two missed frames are harmless and must not hold inputs")
	}
	if inputsUsableForWC(wcZero, true, wkcBadThreshold) {
		t.Fatal("sustained loss must hold inputs")
	}
	if !inputsUsableForWC(wcIncomplete, false, 10) {
		t.Fatal("never seen COMPLETE: keep old behaviour (use inputs)")
	}
}

func TestNotePDOWorkingCounter_Sequence(t *testing.T) {
	d := &MasterDevice{Name: "WKC"}
	if !d.notePDOWorkingCounter(wcIncomplete) {
		t.Fatal("before first COMPLETE inputs must be used")
	}
	if !d.notePDOWorkingCounter(wcComplete) {
		t.Fatal("COMPLETE must be used")
	}
	// Single missed frame (seen about once a second on the machine): ignored.
	if !d.notePDOWorkingCounter(wcZero) || !d.pdoInputsValid.Load() {
		t.Fatal("a single missed frame must not hold inputs")
	}
	if !d.notePDOWorkingCounter(wcComplete) {
		t.Fatal("back to COMPLETE")
	}
	// Sustained loss.
	d.notePDOWorkingCounter(wcZero)
	d.notePDOWorkingCounter(wcZero)
	if d.notePDOWorkingCounter(wcZero) || d.pdoInputsValid.Load() {
		t.Fatal("three missed frames in a row must hold inputs")
	}
	if !d.notePDOWorkingCounter(wcComplete) || !d.pdoInputsValid.Load() {
		t.Fatal("back to COMPLETE must use inputs again")
	}
}

// CL alone is not a clamp: during moves this machine reads CL=1 and DCL=1.
func TestA6_ReadClampSignal_RequiresDCLOff(t *testing.T) {
	a6 := A6Minas{}
	d := newClampTestDev()
	d.PDODI.Store(1<<6 | 1<<7) // CL and DCL both ON (di=0xD6 in the log)
	go func() {
		time.Sleep(150 * time.Millisecond)
		d.PDODI.Store(1 << 6) // DCL goes OFF: real clamp
	}()
	start := time.Now()
	ok, err := a6.readClampSignal(d, 2000)
	if err != nil || !ok {
		t.Fatalf("expected clamp after DCL off, got ok=%v err=%v", ok, err)
	}
	if el := time.Since(start); el < 240*time.Millisecond {
		t.Fatalf("clamp accepted while DCL was still ON (after %v)", el)
	}
}

func TestInputSampleUsable(t *testing.T) {
	d := &MasterDevice{Name: "IN"}
	if inputSampleUsable(d, 0) {
		t.Fatal("all-zero A6 input word must be rejected")
	}
	if !inputSampleUsable(d, 0x5E) {
		t.Fatal("normal input word must be used")
	}
	d.pdoWKCSeenComplete.Store(true)
	d.pdoInputsValid.Store(false)
	if inputSampleUsable(d, 0x5E) {
		t.Fatal("sample during incomplete exchange must be rejected")
	}
}

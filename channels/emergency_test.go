package channels

import "testing"

func resetEmergencyForTest(t *testing.T) {
	t.Helper()
	ClearEmergency()
	t.Cleanup(ClearEmergency)
}

func TestEmergencyLatch_SetAndClear(t *testing.T) {
	resetEmergencyForTest(t)
	if EmergencyActive() {
		t.Fatal("latch must start clear")
	}
	TriggerEmergency()
	if !EmergencyActive() {
		t.Fatal("TriggerEmergency must latch")
	}
	ClearEmergency()
	if EmergencyActive() {
		t.Fatal("ClearEmergency must release the latch")
	}
}

// One press = one sequence step, however many entry points report it.
func TestEmergencyLatch_SequenceAdvancesOncePerPress(t *testing.T) {
	resetEmergencyForTest(t)
	start := EmergencySeq()
	TriggerEmergency() // socket handler
	TriggerEmergency() // driver action listener (idempotent)
	TriggerEmergency()
	if got := EmergencySeq(); got != start+1 {
		t.Fatalf("seq advanced by %d for one press, want 1", got-start)
	}
	ClearEmergency()
	TriggerEmergency() // second press after Reset
	if got := EmergencySeq(); got != start+2 {
		t.Fatalf("second press: seq advanced by %d, want 2 total", got-start)
	}
}

// A run that started before the emergency must still see a changed sequence
// after Reset has cleared the latch.
func TestEmergencyLatch_SequenceSurvivesClear(t *testing.T) {
	resetEmergencyForTest(t)
	runSeq := EmergencySeq()
	TriggerEmergency()
	ClearEmergency()
	if EmergencySeq() == runSeq {
		t.Fatal("sequence must stay advanced after Clear so a stale run can detect the emergency")
	}
}

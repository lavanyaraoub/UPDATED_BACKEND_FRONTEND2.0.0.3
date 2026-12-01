package motordriver

import (
	"EtherCAT/channels"
	"testing"
	"time"
)

func mergeEmergencyCleanup(t *testing.T) {
	t.Helper()
	token := channels.BeginEmergencyReset()
	if !channels.FinishEmergencyReset(token, true) { t.Fatal("test cleanup reset failed") }
}

func TestMergeQuickStopStateMachine(t *testing.T) {
	var enabled bool
	if got := cia402NextControlword(0x0617, &enabled, false, nil); got != 0x000F || enabled {
		t.Fatalf("Quick Stop recovery CW=%04X enabled=%t", got, enabled)
	}
	if shutdownControlword(0x0617) != 0 || shutdownControlword(0x0027) != 6 {
		t.Fatal("unexpected shutdown controlword")
	}
}

func TestMergeMotionGatedDuringEmergencyAndRecovery(t *testing.T) {
	mergeEmergencyCleanup(t)
	t.Cleanup(func() { mergeEmergencyCleanup(t) })
	channels.TriggerEmergency()
	d := &MasterDevice{PdoJogReady: true, PdoPosReady: true}
	if err := ManualJog(d, 1); err == nil { t.Fatal("jog accepted during emergency") }
	d.EnablePosPDO(true)
	if d.IsPosEnabled() { t.Fatal("PP enabled during emergency") }
	token := channels.BeginEmergencyReset()
	channels.AuthorizeEmergencyRecovery(token)
	d.EnableJogPDO(true)
	if d.IsJogEnabled() { t.Fatal("jog enabled while reset recovery was active") }
	channels.FinishEmergencyReset(token, false)
}

func TestMergeOldGenerationCannotArmAfterReset(t *testing.T) {
	mergeEmergencyCleanup(t)
	t.Cleanup(func() { mergeEmergencyCleanup(t) })
	old := channels.EmergencySeq()
	token := channels.BeginEmergencyReset()
	channels.FinishEmergencyReset(token, true)
	d := &MasterDevice{}
	d.EnablePosPDO(true, old)
	if d.IsPosEnabled() { t.Fatal("old move armed after reset") }
}

func TestMergeResetRejectsInvalidAndStaleFeedback(t *testing.T) {
	d := &MasterDevice{}
	d.pdoFeedback.publish(PDOFeedbackSnapshot{CapturedAt: time.Now(), Valid: false, Status: 0x0027})
	if _, ok := freshResetStatus(d, time.Time{}); ok { t.Fatal("incomplete feedback accepted") }
	d.pdoFeedback.publish(PDOFeedbackSnapshot{CapturedAt: time.Now().Add(-time.Second), Valid: true, Status: 0x0027})
	if _, ok := freshResetStatus(d, time.Time{}); ok { t.Fatal("stale feedback accepted") }
	d.pdoFeedback.publish(PDOFeedbackSnapshot{CapturedAt: time.Now(), Valid: true, Status: 0x0027})
	if sw, ok := freshResetStatus(d, time.Time{}); !ok || sw != 0x0027 { t.Fatal("fresh feedback rejected") }
}

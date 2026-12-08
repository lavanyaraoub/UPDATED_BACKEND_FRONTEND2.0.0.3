package channels

import "testing"

func TestHMIAlarm_SendAlarmSetsAndNoAlarmsClears(t *testing.T) {
	t.Cleanup(func() { NoteAlarm("No Alarms") })
	NoteAlarm("No Alarms")
	if HMIAlarmActive() {
		t.Fatal("expected no alarm initially")
	}
	SendAlarm("RS232 disconnected: test")
	if !HMIAlarmActive() || HMIAlarmText() != "RS232 disconnected: test" {
		t.Fatalf("alarm not recorded, got %q", HMIAlarmText())
	}
	SendAlarm("No Alarms")
	if HMIAlarmActive() {
		t.Fatal("No Alarms must clear the alarm")
	}
	NoteAlarm("  ")
	if HMIAlarmActive() {
		t.Fatal("empty text must count as no alarm")
	}
}

package channels

import (
	"strings"
	"sync/atomic"
)

// HMI alarm state.
//
// Alarms reach the HMI through two paths: channels.SendAlarm (RS232, ECS,
// executor, system update) and statusnotifier.Alarm (drive faults, clamp,
// limits, emergency). Both send an "alarm_error" event, but only the second
// was cached, so nothing in the backend knew whether the HMI was showing an
// alarm from the first path.
//
// NoteAlarm is called by BOTH paths before the (non-blocking, may drop)
// broadcast, so HMIAlarmActive always reflects what the operator was last
// told — this is what drives the alarm output to the CNC.
const noAlarmText = "No Alarms"

var hmiAlarm atomic.Value // string

func init() { hmiAlarm.Store(noAlarmText) }

// NoteAlarm records the alarm text just sent to the HMI. "No Alarms" or an
// empty string clears the alarm.
func NoteAlarm(text string) {
	t := strings.TrimSpace(text)
	if t == "" {
		t = noAlarmText
	}
	hmiAlarm.Store(t)
}

// HMIAlarmText returns the last alarm text sent to the HMI.
func HMIAlarmText() string {
	if v, ok := hmiAlarm.Load().(string); ok {
		return v
	}
	return noAlarmText
}

// HMIAlarmActive reports whether the HMI is currently showing an alarm.
func HMIAlarmActive() bool {
	return !strings.EqualFold(HMIAlarmText(), noAlarmText)
}

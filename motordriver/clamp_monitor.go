package motordriver

import (
	"sync"
	"time"

	channels "EtherCAT/channels"
	logger "EtherCAT/logger"
	"EtherCAT/motordriver/statusnotifier"
	settings "EtherCAT/settings"
)

// Clamp feedback monitor.
//
// Before this change the clamp (CL) feedback was checked only once, right
// after a move while the clamp was being applied. If the CL feedback was lost
// afterwards, while the table sat clamped (wire removed, sensor failure, clamp
// pressure dropped), nothing noticed and no alarm was raised.
//
// Now, once a clamp has been CONFIRMED by its feedback, the CL input is
// watched on every I/O poll for as long as the table is meant to be clamped.
// If CL stays OFF longer than clamp-feedback-debounce-ms, the alarm
// "Clamp feedback lost" is raised (HMI, and ALM_OUT to the CNC when
// configured). Because it goes through statusnotifier.Alarm, program start is
// blocked until Reset, like any other drive alarm.
//
// The alarm is latched. If the feedback is still missing after Reset, it is
// raised again. Monitoring stops when a declamp starts (CL is expected to go
// OFF then) or when Clamp/Declamp is disabled in the settings.

const (
	clampLostAlarmText        = "Clamp feedback lost"
	clampLostErrorCode        = 65378 // same code as "clamp failed"
	defaultClampFeedbackDebMs = 200
	clampLostRaiseInterval    = 2 * time.Second
)

type clampWatch struct {
	mu        sync.Mutex
	armed     bool      // table is meant to be clamped and CL was confirmed
	lostSince time.Time // zero while CL present
	alarmed   bool      // alarm raised for the current loss
	lastRaise time.Time
}

var clampWatches sync.Map // drive name -> *clampWatch

// seams for tests
var (
	clampMonNow        = time.Now
	clampMonEnabled    = func(name string) bool { return settings.GetDriverSettings(name).ClampDeclamp == 1 }
	clampMonHMIAlarm   = channels.HMIAlarmActive
	clampMonRaiseAlarm = func(name string) {
		statusnotifier.DriverError(clampLostErrorCode)
		statusnotifier.Alarm(clampLostAlarmText)
	}
)

func clampWatchFor(name string) *clampWatch {
	if w, ok := clampWatches.Load(name); ok {
		return w.(*clampWatch)
	}
	w, _ := clampWatches.LoadOrStore(name, &clampWatch{})
	return w.(*clampWatch)
}

// armClampMonitor is called after a clamp has been confirmed by CL feedback.
func armClampMonitor(dev *MasterDevice) {
	w := clampWatchFor(dev.Name)
	w.mu.Lock()
	defer w.mu.Unlock()
	w.armed, w.alarmed, w.lostSince = true, false, time.Time{}
	logger.Info("[CLAMP-MON] armed drive=", dev.Name)
}

// disarmClampMonitor is called when a declamp or a new clamp sequence starts,
// i.e. whenever CL is allowed to be OFF.
func disarmClampMonitor(dev *MasterDevice, reason string) {
	w := clampWatchFor(dev.Name)
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.armed {
		logger.Info("[CLAMP-MON] disarmed drive=", dev.Name, " reason=", reason)
	}
	w.armed, w.alarmed, w.lostSince = false, false, time.Time{}
}

// clampFeedbackDebounce returns the configured debounce for this device.
func clampFeedbackDebounce(dev *MasterDevice) time.Duration {
	ms := dev.Device.ClampFeedbackDebounceMs
	if ms <= 0 {
		ms = defaultClampFeedbackDebMs
	}
	return time.Duration(ms) * time.Millisecond
}

// checkClampFeedback is called from the I/O loop with the current CL input.
func checkClampFeedback(dev *MasterDevice, clPresent bool) {
	w := clampWatchFor(dev.Name)
	w.mu.Lock()
	defer w.mu.Unlock()
	if !w.armed {
		return
	}
	if !clampMonEnabled(dev.Name) {
		w.armed, w.alarmed, w.lostSince = false, false, time.Time{}
		logger.Info("[CLAMP-MON] disarmed drive=", dev.Name, " reason=clamp/declamp disabled")
		return
	}

	now := clampMonNow()
	if clPresent {
		if !w.lostSince.IsZero() && w.alarmed {
			logger.Info("[CLAMP-MON] CL feedback back drive=", dev.Name, " — alarm stays until Reset")
		}
		w.lostSince = time.Time{}
		w.alarmed = false
		return
	}

	if w.lostSince.IsZero() {
		w.lostSince = now
		return
	}
	if now.Sub(w.lostSince) < clampFeedbackDebounce(dev) {
		return
	}

	// Lost long enough. Raise once, then again only if the operator reset
	// the alarm while the feedback is still missing.
	if !w.alarmed || (!clampMonHMIAlarm() && now.Sub(w.lastRaise) >= clampLostRaiseInterval) {
		if !w.alarmed {
			logger.Error("[CLAMP-MON] CL feedback lost while clamped drive=", dev.Name,
				" for ", now.Sub(w.lostSince).Milliseconds(), "ms")
		}
		w.alarmed = true
		w.lastRaise = now
		clampMonRaiseAlarm(dev.Name)
	}
}

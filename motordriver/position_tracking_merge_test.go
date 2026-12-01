package motordriver

import (
	"testing"
	"time"
)

func TestMergeTrackerBothModuloDirections(t *testing.T) {
	for _, test := range []struct { samples []int32; want int64 }{
		{[]int32{990, 995, 0, 5}, 1005},
		{[]int32{5, 0, 995, 990}, -10},
	} {
		var tracker positionTracker64
		at := time.Unix(1, 0)
		var got positionTrackingResult
		for _, raw := range test.samples {
			got = tracker.observe(raw, at, true, 1000, 1)
			at = at.Add(time.Millisecond)
		}
		if !got.TrackingValid || got.LogicalPosition != test.want || got.WrapCrossings != 1 {
			t.Fatalf("unexpected seam result: %+v", got)
		}
	}
}

func TestMergeTrackerSigned32Wrap(t *testing.T) {
	var tracker positionTracker64
	at := time.Unix(1, 0)
	tracker.observe(2147483646, at, true, 0, 1)
	got := tracker.observe(-2147483647, at.Add(time.Millisecond), true, 0, 1)
	if !got.TrackingValid || got.LogicalPosition != 2147483649 || got.WrapCrossings != 1 {
		t.Fatalf("signed wrap failed: %+v", got)
	}
}

func TestMergeTrackerRejectsInt64Overflow(t *testing.T) {
	at := time.Unix(1, 0)
	tracker := positionTracker64{last: 0, logical: 9223372036854775806, lastValid: at, epoch: 1, seeded: true}
	if tracker.observe(2, at.Add(time.Millisecond), true, 0, 1).TrackingValid {
		t.Fatal("int64 addition overflow accepted")
	}
}

func TestMergeTrackerInvalidSampleDoesNotAdvance(t *testing.T) {
	var tracker positionTracker64
	at := time.Unix(1, 0)
	tracker.observe(100, at, true, 1000, 1)
	bad := tracker.observe(800, at.Add(time.Millisecond), false, 1000, 1)
	if bad.TrackingValid || bad.LogicalPosition != 100 { t.Fatal("invalid feedback changed position") }
	good := tracker.observe(102, at.Add(2*time.Millisecond), true, 1000, 1)
	if !good.TrackingValid || good.LogicalPosition != 102 { t.Fatal("short incomplete exchange broke continuity") }
}

func TestMergeTrackerLongGapNeedsExplicitEpoch(t *testing.T) {
	var tracker positionTracker64
	at := time.Unix(1, 0)
	tracker.observe(100, at, true, 1000, 1)
	for i := 0; i < 2; i++ {
		got := tracker.observe(102, at.Add(time.Duration(21+i)*time.Millisecond), true, 1000, 1)
		if got.TrackingValid { t.Fatal("long gap silently repaired") }
	}
	got := tracker.observe(4, at.Add(25*time.Millisecond), true, 1000, 2)
	if !got.TrackingValid || got.LogicalPosition != 4 || got.TrackingEpoch != 2 {
		t.Fatal("explicit epoch did not re-seed tracking")
	}
}

func TestMergeTrackerImplausibleJumpAndRepeatedTimestamp(t *testing.T) {
	for _, test := range []struct { raw int32; delay time.Duration }{
		{400, time.Millisecond}, {101, 0},
	} {
		var tracker positionTracker64
		at := time.Unix(1, 0)
		tracker.observe(100, at, true, 1000, 1)
		if tracker.observe(test.raw, at.Add(test.delay), true, 1000, 1).TrackingValid {
			t.Fatal("ambiguous sample accepted")
		}
	}
}

func TestMergeTrackerFullDaySynthetic(t *testing.T) {
	var tracker positionTracker64
	at := time.Unix(1, 0)
	const period = int64(10800000)
	// Ten millisecond samples over 24 hours; this is a mathematical test,
	// not evidence of physical table endurance.
	for i := int64(0); i <= 8640000; i++ {
		logical := i * 1000
		got := tracker.observe(int32(logical % period), at.Add(time.Duration(i)*10*time.Millisecond), true, period, 1)
		if !got.TrackingValid || got.LogicalPosition != logical {
			t.Fatalf("continuous count failed at sample %d: %+v", i, got)
		}
	}
}

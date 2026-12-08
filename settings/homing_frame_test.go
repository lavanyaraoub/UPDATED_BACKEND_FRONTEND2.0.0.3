//go:build unit

package settings

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// settings.json lives next to the executable (helper.AppendWDPath), which for
// a test is the test binary's temp directory.
func writeSettingsFixture(t *testing.T, content string) string {
	t.Helper()
	ex, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(filepath.Dir(ex), "settings")
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(p, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(p) })
	return p
}

func readDrive(t *testing.T, p, drive string) map[string]json.RawMessage {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]map[string]json.RawMessage
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatal(err)
	}
	return root[drive]
}

// A new home captured in mode 4 records the frame; a later Home Offset edit
// (SaveHomingCalibration) must keep it; other keys must survive untouched.
func TestHomingFrame_SavedAndPreserved(t *testing.T) {
	p := writeSettingsFixture(t, `{"A":{"jog_feed":"3","g54":"3.14","homing_valid":true,"homing_apos":1}}`)
	const frame = "pr0.15=4;pr6.88=299;modulo=10800000"

	if err := SaveHomingCalibrationInFrame("A", 1000, 2000, 120000, frame); err != nil {
		t.Fatal(err)
	}
	d := readDrive(t, p, "A")
	if string(d["homing_abs_frame"]) != `"`+frame+`"` || string(d["homing_apos"]) != "2000" ||
		string(d["encoder_zero_apos"]) != "1000" || string(d["jog_feed"]) != `"3"` || string(d["g54"]) != `"3.14"` {
		t.Fatalf("unexpected file content: %v", d)
	}
	if got := GetDriverSettings("A"); got.HomingAbsFrame != frame || got.HomingApos != 2000 || !got.HomingValid {
		t.Fatalf("unexpected cache: %+v", got)
	}

	// Home Offset edit: frame untouched on disk and in memory.
	if err := SaveHomingCalibration("A", 1000, 2500, 120000); err != nil {
		t.Fatal(err)
	}
	d = readDrive(t, p, "A")
	if string(d["homing_abs_frame"]) != `"`+frame+`"` || string(d["homing_apos"]) != "2500" {
		t.Fatalf("frame lost on offset edit: %v", d)
	}
	if GetDriverSettings("A").HomingAbsFrame != frame {
		t.Fatal("frame lost in cache on offset edit")
	}

	// Recalibrating a legacy axis (frame "") removes the key.
	if err := SaveHomingCalibrationInFrame("A", 5, 6, 120000, ""); err != nil {
		t.Fatal(err)
	}
	if _, ok := readDrive(t, p, "A")["homing_abs_frame"]; ok {
		t.Fatal("legacy recalibration should remove homing_abs_frame")
	}
	if GetDriverSettings("A").HomingAbsFrame != "" {
		t.Fatal("legacy recalibration should clear cached frame")
	}
}

// The existing field settings.json (no homing_abs_frame) loads as frame "",
// i.e. a Pr0.15 = 2 calibration.
func TestHomingFrame_ExistingFileLoadsAsLegacy(t *testing.T) {
	var ds DriverSettings
	if err := json.Unmarshal([]byte(`{"homing_valid":true,"homing_apos":302379,"encoder_zero_apos":302379,"homing_drive_x_ratio":120000}`), &ds); err != nil {
		t.Fatal(err)
	}
	if ds.HomingAbsFrame != "" || !ds.HomingValid {
		t.Fatalf("%+v", ds)
	}
}

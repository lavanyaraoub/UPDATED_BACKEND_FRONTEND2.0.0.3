package restapi

import (
	"EtherCAT/channels"
	"EtherCAT/executors"
	"EtherCAT/helper"
	"EtherCAT/logger"
	"EtherCAT/settings"
	"encoding/json"
	"fmt"
	"io/ioutil"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
)

// SettingsResponse struct to hold the settings data for the ui
type SettingsResponse struct {
	Status   string          `json:"status"`
	Response json.RawMessage `json:"resp,omitempty"`
	Error    string          `json:"error,omitempty"`
	// Message is shown to the operator after SAVE: what was changed,
	// e.g. "Backlash changed from 0.004 to 0.005".
	Message string   `json:"message,omitempty"`
	Changes []string `json:"changes,omitempty"`
}

func manipulateSettings(w http.ResponseWriter, r *http.Request) {
	setupCorsResponse(&w, r)

	if r.Method == http.MethodOptions {
		return
	}

	w.Header().Set("Content-Type", "application/json")

	if r.Method == http.MethodGet {
		settingsBytes, err := readSettingsFile()
		if err != nil {
			logger.Error("settings GET failed:", err)
			_ = json.NewEncoder(w).Encode(SettingsResponse{
				Status: "error",
				Error:  err.Error(),
			})
			return
		}

		resp := SettingsResponse{
			Status:   "success",
			Response: json.RawMessage(settingsBytes),
		}

		_ = json.NewEncoder(w).Encode(resp)
		return
	}

	body, err := ioutil.ReadAll(r.Body)
	if err != nil {
		http.Error(w, "invalid settings body", http.StatusBadRequest)
		return
	}

	// =====================================================
	// RS232 / ECS SAFETY INTERLOCK - OPTION A
	//
	// RS232 ON requires ECS = 1.
	// If RS232 is active, operator is NOT allowed to save ECS = 0.
	// The machine tells the operator exactly what to do.
	//
	// IMPORTANT:
	// We reject BEFORE settings.json is written.
	// So ECS remains unchanged.
	// =====================================================
	if executors.RS232Enabled.Load() {
		if ecs, ok := requestedECSForDrive(body, "A"); ok && ecs != 1 {
			const msg = "Cannot set ECS = 0 while RS232 is active. Turn RS232 OFF first."

			logger.Warn("[RS232-SAFETY] ECS disable rejected because RS232 is active")

			// Existing UI alarm path.
			// Frontend MachineParameters.js patch also catches this message and
			// shows it on the Machine Parameters screen itself.
			channels.SendAlarm(msg)

			w.WriteHeader(http.StatusConflict)
			_ = json.NewEncoder(w).Encode(SettingsResponse{
				Status: "error",
				Error:  msg,
			})
			return
		}
	}

	// Settings as they are on disk before this save: used to keep the
	// backend-owned home calibration and to tell the operator what changed.
	oldSettings, _ := readSettingsFile()
	body = keepBackendOwnedSettings(body, oldSettings)

	// Preserve existing write logic.
	jsonRaw := json.RawMessage(body)

	toWriteJSON, err := json.MarshalIndent(jsonRaw, "", "\t")
	if err != nil {
		logger.Error("settings marshal failed:", err)
		_ = json.NewEncoder(w).Encode(SettingsResponse{
			Status: "error",
			Error:  "invalid settings json",
		})
		return
	}

	errWrite := ioutil.WriteFile(helper.AppendWDPath("/settings/settings.json"), toWriteJSON, 0777)
	if errWrite != nil {
		logger.Error("settings write failed:", errWrite)
		_ = json.NewEncoder(w).Encode(SettingsResponse{
			Status: "error",
			Error:  errWrite.Error(),
		})
		return
	}

	// Reload the changed settings file, so all other modules get updated settings.
	settings.LoadDriverSettings()
	logger.Debug("settings updated...")

	changes := describeSettingsChanges(oldSettings, body)
	for _, c := range changes {
		logger.Info("[SETTINGS] ", c)
	}

	_ = json.NewEncoder(w).Encode(SettingsResponse{
		Status:  "success",
		Message: settingsSavedMessage(changes),
		Changes: changes,
	})
}

// backendOwnedSettings are written only by the backend (Multiturn Reset /
// home calibration). The HMI posts back the whole settings object it loaded
// earlier, so a SAVE after a Multiturn Reset on the same screen would put the
// OLD home calibration back. For these keys the value on disk always wins.
var backendOwnedSettings = []string{
	"encoder_zero_apos",
	"homing_apos",
	"homing_drive_x_ratio",
	"homing_abs_frame",
	"homing_valid",
	"homing_done",
}

func keepBackendOwnedSettings(body, onDisk []byte) []byte {
	var incoming, disk map[string]map[string]json.RawMessage
	if json.Unmarshal(body, &incoming) != nil || json.Unmarshal(onDisk, &disk) != nil {
		return body // unknown shape: keep the previous behaviour
	}
	changed := false
	for drive, values := range incoming {
		diskValues := disk[drive]
		for _, key := range backendOwnedSettings {
			newV, inNew := values[key]
			oldV, onDiskOK := diskValues[key]
			switch {
			case onDiskOK && (!inNew || string(newV) != string(oldV)):
				if inNew {
					logger.Warn("[SETTINGS] ", drive, ".", key,
						" from HMI ignored (stale); keeping saved value ", string(oldV))
				}
				values[key] = oldV
				changed = true
			case !onDiskOK && inNew:
				delete(values, key)
				changed = true
			}
		}
	}
	if !changed {
		return body
	}
	out, err := json.Marshal(incoming)
	if err != nil {
		return body
	}
	return out
}

// settingLabels are the names the operator sees on the HMI.
var settingLabels = map[string]string{
	"back_lash":       "Backlash",
	"cldl_timing":     "CL/DL delay (ms)",
	"cl_dl":           "CL/DL",
	"ecs":             "ECS",
	"fin_signal":      "Finish signal",
	"timing":          "Finish signal timing (ms)",
	"jog_feed":        "Jog feed",
	"homing_offset":   "Home offset",
	"home_dir":        "Home direction",
	"motor_dir":       "Motor direction",
	"pot":             "POT",
	"not":             "NOT",
	"gear_ratio":      "Gear ratio",
	"work_offset":     "Work offset",
	"g54":             "G54 offset",
	"g55":             "G55 offset",
	"g56":             "G56 offset",
	"g57":             "G57 offset",
	"g58":             "G58 offset",
	"g59":             "G59 offset",
	"pitch_error":     "Pitch error point",
	"binary_pos_feed": "Binary position",
}

var listFieldLabels = map[string]string{
	"binary":    "code",
	"pos":       "position",
	"dir":       "direction",
	"feed_rate": "feed rate",
}

const maxSettingsChangeLines = 15

func settingsSavedMessage(changes []string) string {
	if len(changes) == 0 {
		return "Settings saved - no values were changed"
	}
	return "Settings saved:\n" + strings.Join(changes, "\n")
}

// describeSettingsChanges lists, in operator words, every value that differs
// between the settings on disk before the save and the saved settings.
func describeSettingsChanges(before, after []byte) []string {
	var oldRoot, newRoot map[string]map[string]json.RawMessage
	if json.Unmarshal(after, &newRoot) != nil {
		return nil
	}
	_ = json.Unmarshal(before, &oldRoot)

	owned := map[string]bool{}
	for _, k := range backendOwnedSettings {
		owned[k] = true
	}

	drives := make([]string, 0, len(newRoot))
	for d := range newRoot {
		drives = append(drives, d)
	}
	sort.Strings(drives)

	var out []string
	for _, drive := range drives {
		prefix := ""
		if len(newRoot) > 1 {
			prefix = drive + ": "
		}
		keys := make([]string, 0, len(newRoot[drive]))
		for k := range newRoot[drive] {
			if !owned[k] {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		for _, key := range keys {
			label := settingLabels[key]
			if label == "" {
				label = key
			}
			for _, c := range diffSettingValue(label, oldRoot[drive][key], newRoot[drive][key]) {
				out = append(out, prefix+c)
			}
		}
	}
	if len(out) > maxSettingsChangeLines {
		more := len(out) - maxSettingsChangeLines
		out = append(out[:maxSettingsChangeLines], fmt.Sprintf("...and %d more changes", more))
	}
	return out
}

func diffSettingValue(label string, oldRaw, newRaw json.RawMessage) []string {
	var oldList, newList []json.RawMessage
	if json.Unmarshal(newRaw, &newList) == nil && newList != nil {
		_ = json.Unmarshal(oldRaw, &oldList)
		var out []string
		for i, nv := range newList {
			var ov json.RawMessage
			if i < len(oldList) {
				ov = oldList[i]
			}
			out = append(out, diffListItem(label, i+1, ov, nv)...)
		}
		for i := len(newList); i < len(oldList); i++ {
			out = append(out, fmt.Sprintf("%s %d removed", label, i+1))
		}
		return out
	}
	if sameSettingValue(oldRaw, newRaw) {
		return nil
	}
	if len(oldRaw) == 0 {
		return []string{fmt.Sprintf("%s set to %s", label, settingText(newRaw))}
	}
	return []string{fmt.Sprintf("%s changed from %s to %s", label, settingText(oldRaw), settingText(newRaw))}
}

// diffListItem handles one entry of a list setting: a plain value (pitch
// error) or an object (binary position: binary, pos, dir, feed_rate).
func diffListItem(base string, index int, oldRaw, newRaw json.RawMessage) []string {
	label := fmt.Sprintf("%s %d", base, index)
	var oldObj, newObj map[string]json.RawMessage
	if json.Unmarshal(newRaw, &newObj) == nil && newObj != nil {
		_ = json.Unmarshal(oldRaw, &oldObj)
		name := label
		if code, ok := newObj["binary"]; ok {
			name = base + " " + settingText(code)
		}
		fields := make([]string, 0, len(newObj))
		for f := range newObj {
			fields = append(fields, f)
		}
		sort.Strings(fields)
		var out []string
		for _, f := range fields {
			if sameSettingValue(oldObj[f], newObj[f]) {
				continue
			}
			field := f
			if l, ok := listFieldLabels[f]; ok {
				field = l
			}
			if oldObj[f] == nil {
				out = append(out, fmt.Sprintf("%s %s set to %s", name, field, settingText(newObj[f])))
				continue
			}
			out = append(out, fmt.Sprintf("%s %s changed from %s to %s",
				name, field, settingText(oldObj[f]), settingText(newObj[f])))
		}
		return out
	}
	if sameSettingValue(oldRaw, newRaw) {
		return nil
	}
	if len(oldRaw) == 0 {
		return []string{fmt.Sprintf("%s set to %s", label, settingText(newRaw))}
	}
	return []string{fmt.Sprintf("%s changed from %s to %s", label, settingText(oldRaw), settingText(newRaw))}
}

// settingText turns a raw JSON value into what the operator typed:
// "0.004" and 0.004 both read 0.004.
func settingText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return "(empty)"
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(string(raw))
}

// sameSettingValue treats "1000" and 1000, or "0.0040" and 0.004, as equal so
// a SAVE does not report changes the operator did not make.
func sameSettingValue(a, b json.RawMessage) bool {
	if len(a) == 0 || len(b) == 0 {
		return len(a) == len(b)
	}
	at, bt := settingText(a), settingText(b)
	if at == bt {
		return true
	}
	af, errA := strconv.ParseFloat(at, 64)
	bf, errB := strconv.ParseFloat(bt, 64)
	return errA == nil && errB == nil && af == bf
}

func readSettingsFile() ([]byte, error) {
	jsonFile, err := os.Open(helper.AppendWDPath("/settings/settings.json"))
	if err != nil {
		return nil, err
	}
	defer jsonFile.Close()

	byteValue, err := ioutil.ReadAll(jsonFile)
	if err != nil {
		return nil, err
	}

	return byteValue, nil
}

// requestedECSForDrive reads the ECS value from the incoming settings JSON
// without modifying the settings file.
func requestedECSForDrive(body []byte, driveName string) (int, bool) {
	var root map[string]json.RawMessage

	if err := json.Unmarshal(body, &root); err != nil {
		return 0, false
	}

	driveRaw, ok := root[driveName]
	if !ok {
		return 0, false
	}

	var drive map[string]json.RawMessage
	if err := json.Unmarshal(driveRaw, &drive); err != nil {
		return 0, false
	}

	ecsRaw, ok := drive["ecs"]
	if !ok {
		return 0, false
	}

	// Normal format: "ecs": 0 or "ecs": 1.
	var ecs int
	if err := json.Unmarshal(ecsRaw, &ecs); err == nil {
		return ecs, true
	}

	// Also tolerate string values: "ecs": "0" or "ecs": "1".
	var ecsString string
	if err := json.Unmarshal(ecsRaw, &ecsString); err == nil {
		switch ecsString {
		case "0":
			return 0, true
		case "1":
			return 1, true
		}
	}

	return 0, false
}

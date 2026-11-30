//go:build e2e

package executors

// Regression tests for the field failure where pressing Emergency during a
// move cancelled the move but the program executor then started the NEXT
// line, which drove the table another 40 degrees after the E-stop.
//
// Root cause: the aborted move returned like a normal completion while the
// "reset" handler had already run ExecutionContext.Reset() (which clears
// StopExecution), so the executor saw "not stopped" and advanced. The
// "stop_prog_exec" message arrived a few milliseconds too late.

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"EtherCAT/channels"
	h "EtherCAT/commands"
	dt "EtherCAT/datatypes"
)

// emergencyHandler records every line and, on the first one, reproduces the
// emergency sequence exactly as the real handlers produce it.
type emergencyHandler struct {
	calls            *[]string
	triggerOnCall    int  // 1-based call number that triggers the emergency (0 = never)
	operatorResetNow bool // simulate Reset clearing the latch before the executor wakes
}

func (e emergencyHandler) CommandName() string { return "moveRotary" }

func (e emergencyHandler) Handle(cmd dt.Command, ctx *dt.ExecutionContext) []dt.ExecutionResult {
	*e.calls = append(*e.calls, cmd.Cmd)
	if e.triggerOnCall != 0 && len(*e.calls) == e.triggerOnCall {
		channels.TriggerEmergency()
		// What the "reset" input handler does a moment later: it clears
		// StopExecution, which is what used to let the executor continue.
		ctx.Reset()
		if e.operatorResetNow {
			channels.ClearEmergency()
		}
	}
	ctx.MoveNextLine()
	return nil
}

func setupEmergencyProgram(t *testing.T, hd emergencyHandler) []dt.Command {
	t.Helper()
	channels.ClearEmergency()
	t.Cleanup(channels.ClearEmergency)

	cfg := dt.YamlConfig{Execution: dt.Execution{Command: []dt.Command{
		// ConsiderInBlockExecution=1 is what motion commands use, so the
		// executor goes through the block-wait path after the move.
		{Cmd: "A**", Func: "moveRotary", ConsiderInBlockExecution: 1},
	}}}
	setupFakeE2E(t, cfg, map[string]h.Handler{"moveRotary": hd})

	path := filepath.Join(t.TempDir(), "estop_prog.nc")
	if err := os.WriteFile(path, []byte("A90;\nA180;\nA270;\nA0;\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cmds, err := ParserCommand(path)
	if err != nil {
		t.Fatalf("ParserCommand: %v", err)
	}
	return cmds
}

func runRealPass(t *testing.T, cmds []dt.Command) {
	t.Helper()
	execContext.DeActivateTrialMode()
	execContext.Reset()
	execContext.StopExecution = false
	execContext.HasResetted = false
	beginEmergencyScope()
	if err := executeCommands(cmds, 0); err != nil {
		t.Fatalf("executeCommands: %v", err)
	}
}

// The exact field failure: emergency during line 1 must not start line 2.
func TestEmergency_DuringMove_NextLineNeverStarts(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls, triggerOnCall: 1})

	runRealPass(t, cmds)

	if want := []string{"A90"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("lines executed = %v, want only %v: a new move started after the emergency", calls, want)
	}
	if execContext.NextLineWhenStopped != 0 {
		t.Fatalf("NextLineWhenStopped = %d, want 0 (emergency restarts from line 0 after Reset)",
			execContext.NextLineWhenStopped)
	}
}

// The operator can press Reset before a late goroutine wakes. The latch is
// clear by then, but the run started before the emergency and must stay dead.
func TestEmergency_ResetBeforeExecutorWakes_RunStaysDead(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls, triggerOnCall: 1, operatorResetNow: true})

	runRealPass(t, cmds)

	if want := []string{"A90"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("lines executed = %v, want only %v: a pre-emergency run resumed after Reset", calls, want)
	}
}

// Emergency in the middle of the program stops there, not before or after.
func TestEmergency_OnThirdLine_StopsAfterThird(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls, triggerOnCall: 3})

	runRealPass(t, cmds)

	if want := []string{"A90", "A180", "A270"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("lines executed = %v, want %v", calls, want)
	}
}

// A latched emergency blocks a program from executing even one line.
func TestEmergency_LatchedBeforeStart_NoLineRuns(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls})
	channels.TriggerEmergency()

	runRealPass(t, cmds)

	if len(calls) != 0 {
		t.Fatalf("lines executed = %v, want none while emergency is latched", calls)
	}
}

// Guard against over-blocking: with no emergency every line runs.
func TestEmergency_NotTriggered_AllLinesRun(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls})

	runRealPass(t, cmds)

	if want := []string{"A90", "A180", "A270", "A0"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("lines executed = %v, want %v", calls, want)
	}
}

// After an emergency and Reset, a fresh run must work normally again.
func TestEmergency_FreshRunAfterReset_Works(t *testing.T) {
	var calls []string
	cmds := setupEmergencyProgram(t, emergencyHandler{calls: &calls, triggerOnCall: 1})
	runRealPass(t, cmds)

	channels.ClearEmergency() // operator Reset
	calls = nil
	hd := emergencyHandler{calls: &calls}
	funcMap = map[string]h.Handler{"moveRotary": hd}
	runRealPass(t, cmds)

	if want := []string{"A90", "A180", "A270", "A0"}; !reflect.DeepEqual(calls, want) {
		t.Fatalf("after Reset lines executed = %v, want %v", calls, want)
	}
}

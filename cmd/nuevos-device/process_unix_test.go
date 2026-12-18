//go:build !windows

package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A timeout must kill the whole process tree: the sleep in the subshell
// inherits the output pipe, so run would hang until it ends if only the
// shell were killed.
func TestRunTimeoutKillsChildProcess(t *testing.T) {
	input, err := json.Marshal(map[string]any{
		"command":    "printf start; sleep 5 & wait",
		"cwd":        t.TempDir(),
		"timeout_ms": 150,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	res := executeCall(context.Background(), "run", input)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("run took %s after a 150 ms timeout; the child process survived", elapsed)
	}
	if !strings.Contains(res.Output, "start") {
		t.Errorf("output = %+v, want what the command printed before the timeout", res)
	}
	if !strings.Contains(res.Output, "[stopped after 150 ms]") {
		t.Errorf("output = %+v, want the stopped line", res)
	}
}

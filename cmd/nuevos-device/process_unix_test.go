//go:build !windows

package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// startSetsidChild starts a shell whose child runs in its own session,
// like a Bash command Claude Code starts, and returns the shell command
// and the child's pid. The child prints nothing; the shell echoes its pid.
func startSetsidChild(t *testing.T) (*exec.Cmd, int) {
	t.Helper()
	if _, err := exec.LookPath("setsid"); err != nil {
		t.Skip("setsid is not available")
	}
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps is not available")
	}
	cmd := exec.Command("sh", "-c", "setsid sleep 31 & echo $!; wait")
	setProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("reading the child's pid: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("child pid %q: %v", line, err)
	}
	t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGKILL) })
	return cmd, pid
}

func requirePidGone(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		err := syscall.Kill(pid, 0)
		if err == syscall.ESRCH {
			return
		}
		// A zombie still answers signal 0; it is gone once reaped, which
		// may take a moment after its new parent is init.
		if err != nil && !strings.Contains(err.Error(), "no such process") && time.Now().After(deadline) {
			t.Fatalf("pid %d still answers kill 0: %v", pid, err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("pid %d is still running", pid)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// killProcessTree must reach a grandchild in another session, which a
// process-group kill cannot.
func TestKillProcessTreeKillsSetsidGrandchild(t *testing.T) {
	cmd, grandchild := startSetsidChild(t)
	killProcessTree(cmd)
	_ = cmd.Wait()
	requirePidGone(t, grandchild)
}

// A snapshot taken before the program dies must still find the
// grandchild after the program is gone and the grandchild re-parented.
func TestKillProcessTreeSavedAfterProgramDies(t *testing.T) {
	cmd, grandchild := startSetsidChild(t)
	saved := snapshotProcessTree(cmd)
	if len(saved) == 0 {
		t.Fatal("snapshot found no descendants")
	}
	_ = cmd.Process.Kill()
	_ = cmd.Wait()
	killProcessTreeSaved(cmd, saved)
	requirePidGone(t, grandchild)
}

func TestProcessDescendantsExcludesUnrelated(t *testing.T) {
	if _, err := exec.LookPath("ps"); err != nil {
		t.Skip("ps is not available")
	}
	self := os.Getpid()
	if got := processDescendants(self); got != nil {
		t.Errorf("descendants of the test process itself = %v, want nil (never traced)", got)
	}
}

// A timeout must kill the whole process tree: the sleep in the subshell
// inherits the output pipe, so run would hang until it ends if only the
// shell were killed.
func TestRunTimeoutKillsChildProcess(t *testing.T) {
	input, err := json.Marshal(map[string]any{
		"command":    "printf start; sleep 5 & wait",
		"cwd":        t.TempDir(),
		"timeout_ms": 1000,
	})
	if err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	res := executeCall(context.Background(), "run", input)
	if elapsed := time.Since(started); elapsed > 3*time.Second {
		t.Errorf("run took %s after a 1 s timeout; the child process survived", elapsed)
	}
	if !strings.Contains(res.Output, "start") {
		t.Errorf("output = %+v, want what the command printed before the timeout", res)
	}
	if !strings.Contains(res.Output, "[stopped after 1000 ms]") {
		t.Errorf("output = %+v, want the stopped line", res)
	}
}

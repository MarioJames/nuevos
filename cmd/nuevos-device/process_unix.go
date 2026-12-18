//go:build !windows

package main

import (
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// shellCommand runs a command through a login shell: bash when there is
// one, otherwise sh.
func shellCommand(command string) *exec.Cmd {
	name := "sh"
	if path, err := exec.LookPath("bash"); err == nil {
		name = path
	}
	cmd := exec.Command(name, "-lc", command)
	// The command gets its own process group, so a timeout can kill the
	// whole tree and not only the shell.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	return cmd
}

// setProcessGroup puts the command in its own process group, so
// killProcessTree can stop the whole tree and not only the program.
func setProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// processDescendants returns every descendant of pid, deepest first, by
// reading the parent of every process with ps. It also finds descendants
// in other sessions and process groups, unlike a process-group kill.
func processDescendants(root int) []int {
	if root <= 0 || root == os.Getpid() {
		return nil
	}
	out, err := exec.Command("ps", "-A", "-o", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := map[int][]int{}
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	var order []int
	seen := map[int]bool{root: true}
	var walk func(pid int)
	walk = func(pid int) {
		for _, child := range children[pid] {
			if seen[child] {
				continue
			}
			seen[child] = true
			walk(child)
			order = append(order, child)
		}
	}
	walk(root)
	return order
}

// snapshotProcessTree records the descendants of cmd's process now. A
// snapshot taken before the program is asked to stop or exits stays valid
// after it dies, when its children have been re-parented beyond reach.
func snapshotProcessTree(cmd *exec.Cmd) []int {
	if cmd == nil || cmd.Process == nil {
		return nil
	}
	return processDescendants(cmd.Process.Pid)
}

// interruptProcess asks the program itself to stop with SIGINT. A child
// that started its own session is not signalled; killProcessTreeSaved
// stops those after a grace period.
func interruptProcess(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil || cmd.Process.Pid <= 0 {
		return
	}
	_ = syscall.Kill(cmd.Process.Pid, syscall.SIGINT)
}

func killPIDs(pids []int) {
	seen := map[int]bool{}
	for _, pid := range pids {
		if pid <= 1 || pid == os.Getpid() || seen[pid] {
			continue
		}
		seen[pid] = true
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// killProcessTreeSaved kills the given snapshot and a fresh reading of
// the tree, children before parents, repeated once to catch children
// started late, and then the process group and the program itself. The
// descendants are killed before the program, while it is still their
// ancestor and can still be traced.
func killProcessTreeSaved(cmd *exec.Cmd, saved []int) {
	var pid int
	if cmd != nil && cmd.Process != nil {
		pid = cmd.Process.Pid
	}
	if pid <= 0 {
		killPIDs(saved)
		return
	}
	for pass := 0; pass < 2; pass++ {
		var targets []int
		if pass == 0 {
			targets = append(targets, saved...)
		}
		targets = append(targets, processDescendants(pid)...)
		killPIDs(targets)
		if pass == 0 {
			time.Sleep(50 * time.Millisecond)
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	_ = cmd.Process.Kill()
}

func killProcessTree(cmd *exec.Cmd) {
	killProcessTreeSaved(cmd, nil)
}

func renameReplace(src, dst string) error {
	return os.Rename(src, dst)
}

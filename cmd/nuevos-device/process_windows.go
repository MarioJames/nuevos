//go:build windows

package main

import (
	"os"
	"os/exec"
	"strconv"
)

// shellCommand runs a command through PowerShell without a profile.
func shellCommand(command string) *exec.Cmd {
	return exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", command)
}

// setProcessGroup is a no-op on Windows: killProcessTree stops the whole
// tree with taskkill.
func setProcessGroup(cmd *exec.Cmd) {}

// snapshotProcessTree is unused on Windows: taskkill /T finds the whole
// tree while the program is alive.
func snapshotProcessTree(cmd *exec.Cmd) []int { return nil }

// interruptProcess is a no-op on Windows: there is no signal to send, and
// killProcessTreeSaved stops the tree with taskkill after the grace.
func interruptProcess(cmd *exec.Cmd) {}

// killProcessTreeSaved is killProcessTree on Windows.
func killProcessTreeSaved(cmd *exec.Cmd, saved []int) {
	killProcessTree(cmd)
}

func killProcessTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if pid > 0 {
		if err := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run(); err == nil {
			return
		}
	}
	_ = cmd.Process.Kill()
}

func renameReplace(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	}
	// Renaming over a file that is already there can fail on Windows;
	// the destination is expendable because the new content is complete.
	if _, err := os.Stat(dst); err == nil {
		if err := os.Remove(dst); err != nil {
			return err
		}
		return os.Rename(src, dst)
	}
	return os.Rename(src, dst)
}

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

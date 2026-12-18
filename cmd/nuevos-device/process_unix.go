//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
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

func killProcessTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if pid := cmd.Process.Pid; pid > 0 {
		if err := syscall.Kill(-pid, syscall.SIGKILL); err == nil {
			return
		}
	}
	_ = cmd.Process.Kill()
}

func renameReplace(src, dst string) error {
	return os.Rename(src, dst)
}

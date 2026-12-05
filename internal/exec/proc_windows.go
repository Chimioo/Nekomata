//go:build windows

package exec

import (
	"os/exec"
	"strconv"
	"syscall"
)

const createNoWindow = 0x08000000

// HideWindow prevents Windows GUI processes from flashing a console window
// when spawning child processes.
func HideWindow(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
}

func prepareCommand(cmd *exec.Cmd) {
	HideWindow(cmd)
}

func killTree(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	pid := strconv.Itoa(cmd.Process.Pid)
	// /T kills the process tree, /F forces.
	killCmd := exec.Command("taskkill", "/T", "/F", "/PID", pid)
	HideWindow(killCmd)
	_ = killCmd.Run()
	_ = cmd.Process.Kill()
}

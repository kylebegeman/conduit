package main

import (
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

// Windows has no signals. A program in a group of its own can still be sent Ctrl+Break,
// which Go reports as the same interrupt as Ctrl+C.
func prepareInterrupt(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: syscall.CREATE_NEW_PROCESS_GROUP}
}

func interrupt(cmd *exec.Cmd) error {
	return windows.GenerateConsoleCtrlEvent(windows.CTRL_BREAK_EVENT, uint32(cmd.Process.Pid))
}

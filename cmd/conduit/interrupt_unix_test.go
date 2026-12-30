//go:build unix

package main

import (
	"os"
	"os/exec"
)

func prepareInterrupt(*exec.Cmd) {}

func interrupt(cmd *exec.Cmd) error { return cmd.Process.Signal(os.Interrupt) }

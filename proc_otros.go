//go:build !windows

package main

import (
	"os/exec"
	"syscall"
)

// Cada servicio en su propio grupo de procesos: al detenerlo se va con sus hijos.
func sinVentana(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func matarArbol(pid int) {
	_ = syscall.Kill(-pid, syscall.SIGTERM)
}

//go:build !windows

package main

import (
	"context"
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

// Fuera de Windows no hay ventanas de consola que esconder.
func ocultarVentana(*exec.Cmd) {}

func comando(nombre string, args ...string) *exec.Cmd { return exec.Command(nombre, args...) }

func comandoCtx(ctx context.Context, nombre string, args ...string) *exec.Cmd {
	return exec.CommandContext(ctx, nombre, args...)
}

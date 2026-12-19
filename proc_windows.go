//go:build windows

package main

import (
	"os/exec"
	"strconv"
	"syscall"
)

// En Windows, un proceso hijo de consola abre su propia ventana negra si el
// instalador no tiene consola (-H=windowsgui): se crea sin ventana.
func sinVentana(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

// matarArbol termina el proceso y sus hijos (Vite deja esbuild, php-cgi no avisa).
func matarArbol(pid int) {
	c := exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	sinVentana(c)
	_ = c.Run()
}

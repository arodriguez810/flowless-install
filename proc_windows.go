//go:build windows

package main

import (
	"context"
	"os/exec"
	"strconv"
	"syscall"
)

// En Windows, un proceso hijo de consola abre su propia ventana negra si el
// instalador no tiene consola (-H=windowsgui): se crea sin ventana.
func sinVentana(cmd *exec.Cmd) {
	ocultarVentana(cmd)
}

// ocultarVentana: sin consola visible (CREATE_NO_WINDOW). Sus hijos (composer, npm,
// artisan…) heredan esa consola oculta, así que tampoco abren la suya.
func ocultarVentana(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= 0x08000000 // CREATE_NO_WINDOW
}

// comando es la ÚNICA forma de lanzar un programa de consola: nunca abre una ventana
// negra mientras se instala. (Lo vigila TestNingunaVentanaDeConsola.)
func comando(nombre string, args ...string) *exec.Cmd {
	c := exec.Command(nombre, args...)
	ocultarVentana(c)
	return c
}

func comandoCtx(ctx context.Context, nombre string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, nombre, args...)
	ocultarVentana(c)
	return c
}

// matarArbol termina el proceso y sus hijos (Vite deja esbuild, php-cgi no avisa).
func matarArbol(pid int) {
	c := comando("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid))
	_ = c.Run()
}

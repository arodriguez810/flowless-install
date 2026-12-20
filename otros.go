//go:build !windows

package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// Fuera de Windows no hay runtime de Visual C++ que instalar.
func VCRedist(t *Tarea, url, carpeta string) error { return nil }

func vcredistInstalado() bool { return true }

// Sin DPAPI: el sello es el permiso 0600 del archivo (lo escribe estado.go).
func sellar(d []byte) ([]byte, error)     { return d, nil }
func abrirSello(d []byte) ([]byte, error) { return d, nil }

// Arranque con la sesión: LaunchAgent en macOS, autostart .desktop en Linux.
func ponerArranque(exe string, on bool) error {
	ruta, contenido := arranqueArchivo(exe)
	if !on {
		_ = os.Remove(ruta)
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
		return err
	}
	return os.WriteFile(ruta, []byte(contenido), 0o644)
}

func tieneArranque() bool {
	ruta, _ := arranqueArchivo("")
	_, err := os.Stat(ruta)
	return err == nil
}

func arranqueArchivo(exe string) (string, string) {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "darwin" {
		return filepath.Join(home, "Library", "LaunchAgents", "com.flowless.install.plist"), fmt.Sprintf(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>com.flowless.install</string>
<key>ProgramArguments</key><array><string>%s</string><string>--servicios</string><string>--sin-ventana</string></array>
<key>RunAtLoad</key><true/>
</dict></plist>
`, exe)
	}
	return filepath.Join(home, ".config", "autostart", "flowless-dev.desktop"), fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Flowless Dev
Exec="%s" --servicios --sin-ventana
X-GNOME-Autostart-enabled=true
`, strings.ReplaceAll(exe, `"`, `\"`))
}

func accesoEscritorio(exe string) error {
	if runtime.GOOS != "linux" {
		return nil
	}
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".local", "share", "applications")
	_ = os.MkdirAll(dir, 0o755)
	return os.WriteFile(filepath.Join(dir, "flowless-dev.desktop"), []byte(fmt.Sprintf(`[Desktop Entry]
Type=Application
Name=Flowless Dev
Comment=Panel de servicios de Flowless
Exec="%s" --panel
Terminal=false
Categories=Development;
`, exe)), 0o644)
}

// Fuera de Windows los servicios de producción los cuida systemd.
func matarHijosAlSalir() {}

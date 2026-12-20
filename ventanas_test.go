package main

import (
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Mientras se instala no puede aparecer ninguna ventana negra (cmd, PowerShell): todo
// programa de consola se lanza con comando()/comandoCtx(), que en Windows lo crea sin
// ventana. ventana.go queda fuera a propósito: abre el navegador y el explorador,
// que SÍ deben verse.
func TestNingunaVentanaDeConsola(t *testing.T) {
	permitidos := map[string]bool{"proc_windows.go": true, "proc_otros.go": true, "ventana.go": true}
	re := regexp.MustCompile(`exec\.Command(Context)?\(`)
	archivos, _ := filepath.Glob("*.go")
	for _, f := range archivos {
		if strings.HasSuffix(f, "_test.go") || permitidos[f] {
			continue
		}
		b, _ := os.ReadFile(f)
		for i, l := range strings.Split(string(b), "\n") {
			if re.MatchString(l) {
				t.Errorf("%s:%d lanza un programa sin ocultar su ventana; usa comando()/comandoCtx(): %s", f, i+1, strings.TrimSpace(l))
			}
		}
	}
}

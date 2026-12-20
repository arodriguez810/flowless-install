package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Flowless Install se pone al día SOLO: al abrirse pregunta a GitHub cuál es la última
// versión publicada y, si es más nueva que la suya, la baja (comprobando su sha256),
// se reemplaza y se vuelve a abrir. Así nadie se queda con una versión vieja porque
// guardó el .exe hace una semana o porque el navegador le dio una copia anterior.
// Sin conexión, o si algo falla, sigue con la versión que tiene: actualizarse nunca
// impide instalar.

// RepoPublico es donde se publican las versiones (repositorio público, sin código de Flowless).
const RepoPublico = "arodriguez810/flowless-install"

// apiVersiones: cambiable en las pruebas.
var apiVersiones = "https://api.github.com"

// descargasGitHub: cambiable en las pruebas.
var descargasGitHub = "https://github.com"

// NombreDelEjecutable es el nombre del archivo de esta plataforma en cada versión publicada.
func NombreDelEjecutable(goos, goarch string) string {
	switch goos {
	case "windows":
		return "flowless-install-windows-" + goarch + ".exe"
	case "darwin":
		if goarch == "arm64" {
			return "flowless-install-macos-arm64"
		}
		return "flowless-install-macos-intel"
	default:
		return "flowless-install-linux-" + goarch
	}
}

// partesVersion: "v0.2.10" → [0 2 10]. Lo que no es número cuenta como 0.
func partesVersion(v string) [3]int {
	var p [3]int
	v = strings.TrimPrefix(strings.TrimSpace(v), "v")
	if i := strings.IndexAny(v, "-+"); i >= 0 {
		v = v[:i]
	}
	for i, s := range strings.SplitN(v, ".", 3) {
		n, _ := strconv.Atoi(s)
		p[i] = n
	}
	return p
}

// EsMasNueva: ¿la versión `otra` es posterior a `actual`?
func EsMasNueva(otra, actual string) bool {
	a, b := partesVersion(otra), partesVersion(actual)
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// UltimaVersion pregunta a GitHub por la última versión publicada (su etiqueta, "v0.2.3").
func UltimaVersion() (string, error) {
	cli := &http.Client{Timeout: 6 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, apiVersiones+"/repos/"+RepoPublico+"/releases/latest", nil)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
	res, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub respondió %d", res.StatusCode)
	}
	var r struct {
		Tag string `json:"tag_name"`
	}
	if err := json.NewDecoder(res.Body).Decode(&r); err != nil || r.Tag == "" {
		return "", fmt.Errorf("respuesta de GitHub sin versión")
	}
	return r.Tag, nil
}

// shaPublicado lee el sha256 de `nombre` en el SHA256SUMS.txt de esa versión.
func shaPublicado(tag, nombre string) (string, error) {
	cli := &http.Client{Timeout: 20 * time.Second}
	req, _ := http.NewRequest(http.MethodGet, descargasGitHub+"/"+RepoPublico+"/releases/download/"+tag+"/SHA256SUMS.txt", nil)
	req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
	res, err := cli.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("SHA256SUMS.txt respondió %d", res.StatusCode)
	}
	sc := bufio.NewScanner(res.Body)
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == nombre && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("%s no está en SHA256SUMS.txt", nombre)
}

// limpiarVersionAnterior borra la copia que dejó la última actualización (en Windows un
// ejecutable en uso no se puede borrar, solo renombrar: se borra en el arranque siguiente).
func limpiarVersionAnterior(exe string) {
	_ = os.Remove(exe + ".anterior")
}

// Reemplazar deja `nuevo` en el lugar de `exe` (el que está corriendo).
func Reemplazar(exe, nuevo string) error {
	if runtime.GOOS == "windows" {
		_ = os.Remove(exe + ".anterior")
		if err := os.Rename(exe, exe+".anterior"); err != nil {
			return err
		}
		if err := os.Rename(nuevo, exe); err != nil {
			_ = os.Rename(exe+".anterior", exe) // se deja todo como estaba
			return err
		}
		return nil
	}
	return os.Rename(nuevo, exe)
}

// Actualizarse: si hay una versión más nueva, la instala y la abre con los mismos
// argumentos. Devuelve true si la nueva quedó corriendo (esta debe terminar).
func Actualizarse(args []string) bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	limpiarVersionAnterior(exe)
	if Version == "dev" || os.Getenv("FLOWLESS_INSTALL_SIN_ACTUALIZAR") != "" {
		return false
	}
	tag, err := UltimaVersion()
	if err != nil || !EsMasNueva(tag, Version) {
		return false
	}
	nombre := NombreDelEjecutable(runtime.GOOS, runtime.GOARCH)
	sha, err := shaPublicado(tag, nombre)
	if err != nil {
		fmt.Printf("Hay una versión nueva (%s) pero no pude comprobarla: sigo con la %s. (%v)\n", tag, Version, err)
		return false
	}
	t := &Tarea{Pct: -1, Eco: os.Stdout}
	nuevo := exe + ".nuevo"
	url := descargasGitHub + "/" + RepoPublico + "/releases/download/" + tag + "/" + nombre
	if err := bajar(t, url, nuevo, sha, nil); err != nil {
		_ = os.Remove(nuevo)
		fmt.Printf("No pude bajar la versión %s: sigo con la %s. (%v)\n", tag, Version, err)
		return false
	}
	_ = os.Chmod(nuevo, 0o755)
	if err := Reemplazar(exe, nuevo); err != nil {
		_ = os.Remove(nuevo)
		fmt.Printf("No pude ponerme al día (%v): sigo con la %s.\n", err, Version)
		return false
	}
	cmd := comando(exe, args...)
	cmd.Env = append(os.Environ(), "FLOWLESS_INSTALL_SIN_ACTUALIZAR=1")
	if err := cmd.Start(); err != nil {
		fmt.Printf("Me actualicé a la %s, pero no pude abrirla (%v): ábrela de nuevo.\n", tag, err)
		return false
	}
	fmt.Printf("Flowless Install se actualizó a la %s.\n", tag)
	return true
}

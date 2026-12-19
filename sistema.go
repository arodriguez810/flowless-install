package main

import (
	"fmt"
	"net"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
)

// Equipo es lo que se muestra en la bienvenida: sistema, memoria, disco y
// puertos libres.
type Equipo struct {
	Sistema   string   `json:"sistema"` // windows | mac | linux
	Arq       string   `json:"arq"`
	CPUs      int      `json:"cpus"`
	MemoriaGB float64  `json:"memoria_gb"`
	DiscoGB   float64  `json:"disco_gb"`
	Puertos   []Puerto `json:"puertos"`
	Gestor    string   `json:"gestor"` // winget | brew | apt | dnf | ""
}

type Puerto struct {
	Puerto int    `json:"puerto"`
	Para   string `json:"para"`
	Libre  bool   `json:"libre"`
}

func sistema() string {
	switch runtime.GOOS {
	case "darwin":
		return "mac"
	case "windows":
		return "windows"
	default:
		return "linux"
	}
}

func DetectarEquipo(carpeta string, puertos []Puerto) Equipo {
	e := Equipo{Sistema: sistema(), Arq: runtime.GOARCH, CPUs: runtime.NumCPU()}
	e.MemoriaGB = memoriaGB()
	e.DiscoGB = discoGB(carpeta)
	for _, p := range puertos {
		p.Libre = puertoLibre(p.Puerto)
		e.Puertos = append(e.Puertos, p)
	}
	for _, g := range gestores() {
		if _, err := exec.LookPath(g); err == nil {
			e.Gestor = g
			break
		}
	}
	return e
}

func gestores() []string {
	switch sistema() {
	case "windows":
		return []string{"winget"}
	case "mac":
		return []string{"brew"}
	default:
		return []string{"apt-get", "dnf"}
	}
}

// puertoLibre: nadie responde en él y se puede abrir. Solo intentar abrirlo no
// basta: en Mac, Docker Desktop escucha en todas las interfaces y aun así deja
// abrir el mismo puerto en 127.0.0.1.
func puertoLibre(p int) bool {
	if c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), 300*time.Millisecond); err == nil {
		_ = c.Close()
		return false
	}
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", p))
	if err != nil {
		return false
	}
	_ = ln.Close()
	return true
}

func salida(timeout time.Duration, nombre string, args ...string) string {
	cmd := exec.Command(nombre, args...)
	done := make(chan []byte, 1)
	go func() { out, _ := cmd.CombinedOutput(); done <- out }()
	select {
	case out := <-done:
		return string(out)
	case <-time.After(timeout):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		return ""
	}
}

var numero = regexp.MustCompile(`\d+`)

func memoriaGB() float64 {
	switch sistema() {
	case "mac":
		n, _ := strconv.ParseFloat(strings.TrimSpace(salida(5*time.Second, "sysctl", "-n", "hw.memsize")), 64)
		return redondeo(n / (1 << 30))
	case "windows":
		n, _ := strconv.ParseFloat(strings.TrimSpace(salida(10*time.Second, "powershell", "-NoProfile", "-Command",
			"(Get-CimInstance Win32_ComputerSystem).TotalPhysicalMemory")), 64)
		return redondeo(n / (1 << 30))
	default:
		for _, l := range strings.Split(salida(5*time.Second, "cat", "/proc/meminfo"), "\n") {
			if strings.HasPrefix(l, "MemTotal:") {
				kb, _ := strconv.ParseFloat(numero.FindString(l), 64)
				return redondeo(kb / (1 << 20))
			}
		}
	}
	return 0
}

func discoGB(carpeta string) float64 {
	if sistema() == "windows" {
		letra := "C"
		if len(carpeta) > 1 && carpeta[1] == ':' {
			letra = strings.ToUpper(carpeta[:1])
		}
		n, _ := strconv.ParseFloat(strings.TrimSpace(salida(10*time.Second, "powershell", "-NoProfile", "-Command",
			"(Get-PSDrive "+letra+").Free")), 64)
		return redondeo(n / (1 << 30))
	}
	lineas := strings.Split(strings.TrimSpace(salida(5*time.Second, "df", "-k", carpeta)), "\n")
	if len(lineas) < 2 {
		return 0
	}
	campos := strings.Fields(lineas[len(lineas)-1])
	if len(campos) < 4 {
		return 0
	}
	kb, _ := strconv.ParseFloat(campos[3], 64)
	return redondeo(kb / (1 << 20))
}

func redondeo(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

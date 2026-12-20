//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"
)

// ── Runtime de Visual C++ (PHP y PostgreSQL lo exigen) ───────────────────────

func vcredistInstalado() bool {
	out := salida(10*time.Second, "reg", "query", `HKLM\SOFTWARE\Microsoft\VisualStudio\14.0\VC\Runtimes\x64`)
	if !regexp.MustCompile(`Installed\s+REG_DWORD\s+0x1`).MatchString(out) {
		return false
	}
	m := regexp.MustCompile(`Minor\s+REG_DWORD\s+0x([0-9a-fA-F]+)`).FindStringSubmatch(out)
	if m == nil {
		return true
	}
	minor, _ := strconv.ParseInt(m[1], 16, 64)
	return minor >= 29 // PHP 8.3 (vs16) pide 14.29 o más nuevo
}

// VCRedist lo instala si falta. Es lo ÚNICO que pide permisos de administrador
// (Windows muestra su aviso). El instalador lo firma Microsoft: se comprueba la
// firma antes de correrlo.
func VCRedist(t *Tarea, url, carpeta string) error {
	if vcredistInstalado() {
		t.Linea("✓ Runtime de Visual C++ (ya está)")
		return nil
	}
	t.Fase("Runtime de Visual C++ (Windows pedirá permiso)")
	exe := filepath.Join(carpeta, "vc_redist.x64.exe")
	_ = os.Remove(exe)
	if err := Descargar(t, []string{url}, exe, "", nil); err != nil {
		return err
	}
	firma := salida(60*time.Second, "powershell", "-NoProfile", "-NonInteractive", "-Command",
		"$s = Get-AuthenticodeSignature -LiteralPath '"+exe+"'; \"$($s.Status)|$($s.SignerCertificate.Subject)\"")
	if !strings.HasPrefix(strings.TrimSpace(firma), "Valid|") || !strings.Contains(firma, "O=Microsoft Corporation") {
		_ = os.Remove(exe)
		return fmt.Errorf("el instalador de Visual C++ descargado no trae una firma válida de Microsoft: no se corre")
	}
	t.Linea("Firma de Microsoft comprobada. Instalando (acepta el aviso de Windows)…")
	ps := "$p = Start-Process -FilePath '" + exe + "' -ArgumentList '/install','/quiet','/norestart' -Verb RunAs -Wait -PassThru; exit $p.ExitCode"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	sinVentana(cmd)
	err := cmd.Run()
	codigo := 0
	if ee, ok := err.(*exec.ExitError); ok {
		codigo = ee.ExitCode()
	} else if err != nil {
		return fmt.Errorf("no se pudo lanzar el instalador de Visual C++: %w", err)
	}
	switch codigo {
	case 0, 1638, 3010: // ok · ya había una más nueva · ok, pide reiniciar
		if codigo == 3010 {
			t.Linea("⚠ Windows pide reiniciar para terminar el runtime de Visual C++: se sigue igual.")
		}
		return nil
	case 1223, 1602:
		return fmt.Errorf("se canceló el permiso de administrador: sin el runtime de Visual C++ no arrancan PHP ni PostgreSQL")
	}
	return fmt.Errorf("el instalador de Visual C++ terminó con el código %d", codigo)
}

// ── Sellado con DPAPI (solo este usuario de Windows puede abrirlo) ──────────

var (
	crypt32       = syscall.NewLazyDLL("crypt32.dll")
	kernel32      = syscall.NewLazyDLL("kernel32.dll")
	procProtect   = crypt32.NewProc("CryptProtectData")
	procUnprotect = crypt32.NewProc("CryptUnprotectData")
	procLocalFree = kernel32.NewProc("LocalFree")
)

type blob struct {
	n uint32
	p *byte
}

func nuevoBlob(d []byte) *blob {
	if len(d) == 0 {
		return &blob{}
	}
	return &blob{n: uint32(len(d)), p: &d[0]}
}

func (b *blob) copia() []byte {
	out := make([]byte, b.n)
	copy(out, unsafe.Slice(b.p, b.n))
	return out
}

const cryptprotectUIForbidden = 0x1

func sellar(d []byte) ([]byte, error) {
	var out blob
	r, _, err := procProtect.Call(uintptr(unsafe.Pointer(nuevoBlob(d))), 0, 0, 0, 0, cryptprotectUIForbidden, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, fmt.Errorf("DPAPI no pudo sellar: %w", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.p)))
	return out.copia(), nil
}

func abrirSello(d []byte) ([]byte, error) {
	var out blob
	r, _, err := procUnprotect.Call(uintptr(unsafe.Pointer(nuevoBlob(d))), 0, 0, 0, 0, cryptprotectUIForbidden, uintptr(unsafe.Pointer(&out)))
	if r == 0 {
		return nil, fmt.Errorf("DPAPI no pudo abrir: %w", err)
	}
	defer procLocalFree.Call(uintptr(unsafe.Pointer(out.p)))
	return out.copia(), nil
}

// ── Accesos directos y arranque con Windows ─────────────────────────────────

func carpetaInicio() string {
	return filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs\Startup`)
}

func escritorio() string {
	if d := strings.TrimSpace(salida(10*time.Second, "powershell", "-NoProfile", "-NonInteractive", "-Command", "[Environment]::GetFolderPath('Desktop')")); d != "" {
		return d
	}
	return filepath.Join(os.Getenv("USERPROFILE"), "Desktop")
}

// crearAcceso hace un .lnk con WScript.Shell (sin .bat: no abre ninguna consola).
func crearAcceso(lnk, destino, argumentos, descripcion string) error {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
	ps := "$s = (New-Object -ComObject WScript.Shell).CreateShortcut(" + q(lnk) + "); " +
		"$s.TargetPath = " + q(destino) + "; $s.Arguments = " + q(argumentos) + "; " +
		"$s.WorkingDirectory = " + q(filepath.Dir(destino)) + "; $s.Description = " + q(descripcion) + "; " +
		"$s.IconLocation = " + q(destino+",0") + "; $s.Save()"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", ps)
	sinVentana(cmd)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("no pude crear el acceso directo: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// Arranque: el panel arranca con la sesión de Windows y levanta los servicios.
func ponerArranque(exe string, on bool) error {
	lnk := filepath.Join(carpetaInicio(), "Flowless Dev.lnk")
	if !on {
		_ = os.Remove(lnk)
		return nil
	}
	return crearAcceso(lnk, exe, "--servicios --sin-ventana", "Flowless Dev: levanta la base, la web y la cola al entrar")
}

func accesoEscritorio(exe string) error {
	return crearAcceso(filepath.Join(escritorio(), "Flowless Dev.lnk"), exe, "--panel", "Flowless Dev: panel de servicios")
}

func tieneArranque() bool {
	_, err := os.Stat(filepath.Join(carpetaInicio(), "Flowless Dev.lnk"))
	return err == nil
}

// ── Hijos atados al proceso (modo servicio de producción) ───────────────────

// trabajo: el «job object» al que pertenece este proceso y sus hijos. Con
// KILL_ON_JOB_CLOSE, si la tarea «Flowless» se detiene (o este programa muere),
// Windows cierra también PHP, Caddy, la cola y las tareas: nada queda huérfano
// ocupando los puertos. BREAKAWAY_OK deja salir a quien lo pida (pg_ctl).
var trabajo uintptr

type limitesBasicos struct {
	PerProcessUserTimeLimit int64
	PerJobUserTimeLimit     int64
	LimitFlags              uint32
	MinimumWorkingSetSize   uintptr
	MaximumWorkingSetSize   uintptr
	ActiveProcessLimit      uint32
	Affinity                uintptr
	PriorityClass           uint32
	SchedulingClass         uint32
}

type limitesExtendidos struct {
	Basicos               limitesBasicos
	IoInfo                [6]uint64
	ProcessMemoryLimit    uintptr
	JobMemoryLimit        uintptr
	PeakProcessMemoryUsed uintptr
	PeakJobMemoryUsed     uintptr
}

func matarHijosAlSalir() {
	k := syscall.NewLazyDLL("kernel32.dll")
	h, _, _ := k.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return
	}
	info := limitesExtendidos{}
	info.Basicos.LimitFlags = 0x2000 | 0x800 // KILL_ON_JOB_CLOSE | BREAKAWAY_OK
	r, _, _ := k.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&info)), unsafe.Sizeof(info))
	if r == 0 {
		return
	}
	yo, _, _ := k.NewProc("GetCurrentProcess").Call()
	if r, _, _ := k.NewProc("AssignProcessToJobObject").Call(h, yo); r != 0 {
		trabajo = h
	}
}

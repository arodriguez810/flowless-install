package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode/utf16"
)

// Los SERVIDORES DE PRODUCCIÓN (spec §8.3, fase 5/7).
//
// Windows Server: la misma pila nativa que la PC de desarrollo (sin Mailpit ni
// Vite), con PostgreSQL como servicio de Windows y lo demás (PHP, web con HTTPS
// automático de Caddy, cola y tareas) bajo una tarea programada «al iniciar el
// equipo» como SYSTEM que corre este mismo programa en modo servicio. Sin IIS:
// Caddy saca y renueva solo el certificado de Let's Encrypt.
//
// Linux (Ubuntu 22.04/24.04, Debian 12): paquetes del sistema (nginx, PHP 8.3
// FPM, PostgreSQL 16, Redis), un usuario de sistema «flowless», unidades systemd
// para la cola y las tareas, y certbot si hay dominio.

const (
	tareaWindows   = "Flowless"
	servicioPGWin  = "FlowlessPostgres"
	usuarioLinux   = "flowless"
	cuentaRedWin   = "NT AUTHORITY\\NetworkService"
	sidCuentaRed   = "*S-1-5-20"
	phpLinux       = "8.3"
	archivoServSvc = "servicios.json"
)

func esProd(perfil string) bool { return strings.HasPrefix(perfil, "prod-") }

// ── Quién corre los comandos ────────────────────────────────────────────────

// ejecutor: dónde y como quién corre un comando de la instancia. En Linux de
// producción, como el usuario «flowless» (runuser): los archivos que deja
// composer, npm o artisan quedan suyos, nunca de root.
type ejecutor struct {
	dir     string
	env     []string // VAR=valor que se suman al entorno
	usuario string
}

func (e ejecutor) con(extra ...string) ejecutor {
	e.env = append(append([]string{}, e.env...), extra...)
	return e
}

func (e ejecutor) correr(t *Tarea, timeout time.Duration, stdin io.Reader, ocultar []string, nombre string, args ...string) error {
	if e.usuario != "" {
		full := append([]string{"-u", e.usuario, "--", "env"}, e.env...)
		full = append(append(full, nombre), args...)
		return t.Correr(e.dir, nil, stdin, timeout, ocultar, "runuser", full...)
	}
	return t.Correr(e.dir, append(os.Environ(), e.env...), stdin, timeout, ocultar, nombre, args...)
}

func (a *App) ejecutor() ejecutor {
	p := a.pila()
	e := ejecutor{dir: p.Instancia(), env: p.Entorno()}
	if a.Estado.Copia().Perfil == "prod-linux" {
		e.env = append(e.env, "HOME="+p.Ruta("datos", "home"))
		if os.Geteuid() == 0 {
			e.usuario = usuarioLinux // el instalador corre como root; el despliegue ya corre como flowless
		}
	}
	return e
}

// ── Los pasos de la aplicación (comunes a Windows nativo y a producción) ────

func (a *App) pasosDeLaApp(prod bool) []pasoInst {
	p := a.pila()
	e := a.ejecutor()
	art := func(timeout time.Duration, args ...string) func(t *Tarea) error {
		return func(t *Tarea) error {
			n, as := p.Artisan(args...)
			return e.correr(t, timeout, nil, nil, n, as...)
		}
	}
	composer := []string{"install", "--no-interaction", "--prefer-dist", "--optimize-autoloader", "--no-progress"}
	if prod {
		composer = append(composer, "--no-dev")
	}
	ps := []pasoInst{
		{"composer", "Dependencias de PHP (composer install)", false, func(t *Tarea) error {
			n, as := p.Composer(composer...)
			return e.correr(t, 40*time.Minute, nil, nil, n, as...)
		}},
		{"npm", "Dependencias de la interfaz (npm)", false, func(t *Tarea) error {
			verbo := "install"
			if _, err := os.Stat(filepath.Join(p.Instancia(), "package-lock.json")); err == nil {
				verbo = "ci"
			}
			n, as := p.npmCli(verbo, "--no-audit", "--no-fund")
			return e.correr(t, 60*time.Minute, nil, nil, n, as...)
		}},
		{"migrar", "Tablas de la base (migraciones)", false, art(40*time.Minute, "migrate", "--force")},
		// Los datos iniciales (menús, permisos, módulos) salen de los aportes del
		// código. En producción el ModSeeder no aplica nada a propósito (guard en
		// ModSeederApplier): en una instancia NUEVA se siembra una sola vez con
		// APP_ENV=local SOLO para ese proceso, antes de fijar la configuración.
		{"sembrar", "Datos iniciales (menús, permisos, módulos)", false, func(t *Tarea) error {
			n, as := p.Artisan("db:seed", "--force")
			ej := e
			if prod {
				t.Linea("Instancia nueva: los datos iniciales se siembran una sola vez (después, producción solo migra).")
				ej = e.con("APP_ENV=local")
			}
			return ej.correr(t, 40*time.Minute, nil, nil, n, as...)
		}},
		{"enlace", "Enlace de archivos públicos", true, art(2*time.Minute, "storage:link")},
		{"compilar", "Interfaz compilada", false, func(t *Tarea) error {
			if !prod && a.Estado.Copia().Opciones["vite"] {
				t.Linea("Se usa el servidor de desarrollo (Vite): no hace falta compilar ahora.")
				return nil
			}
			_ = os.Remove(filepath.Join(p.Instancia(), "public", "hot"))
			n, as := p.npmCli("run", "build")
			return e.correr(t, 90*time.Minute, nil, nil, n, as...)
		}},
	}
	if prod {
		ps = append(ps, pasoInst{"optimizar", "Configuración fija para producción (cachés)", false, func(t *Tarea) error { return a.optimizar(t) }})
	}
	ps = append(ps, pasoInst{"admin", "Administrador", false, func(t *Tarea) error {
		d := a.Estado.Copia()
		n, as := p.Artisan("flowless:crear-admin", "--name="+d.AdminNombre, "--email="+d.AdminCorreo, "--hash-stdin")
		h := a.Estado.Secretos().Hash
		return e.correr(t, 2*time.Minute, strings.NewReader(h+"\n"), []string{h}, n, as...)
	}})
	return ps
}

// optimizar: lo mismo que deploy.sh después de migrar.
func (a *App) optimizar(t *Tarea) error {
	p := a.pila()
	e := a.ejecutor()
	for _, c := range [][]string{{"optimize:clear"}, {"config:cache"}, {"route:cache"}, {"view:cache"}, {"event:cache"}} {
		n, as := p.Artisan(c...)
		if err := e.correr(t, 10*time.Minute, nil, nil, n, as...); err != nil {
			if c[0] == "config:cache" {
				return err
			}
			t.Linea("⚠ %s no salió: se sigue sin esa caché.", c[0])
		}
	}
	return nil
}

// ── Windows Server ──────────────────────────────────────────────────────────

func (a *App) pasosProdWindows() []pasoInst {
	p := a.pila()
	inst := p.Instancia()
	ps := []pasoInst{
		{"sistema", "Permisos de administrador", false, func(t *Tarea) error {
			if !esAdministrador() {
				return fmt.Errorf("un servidor se instala como administrador: cierra Flowless Install y ábrelo con clic derecho → «Ejecutar como administrador» (con tu misma cuenta)")
			}
			t.Linea("Corriendo como administrador.")
			return nil
		}},
		{"pila", "Herramientas (PHP, PostgreSQL, Node, servidor web)", false, p.Herramientas},
		{"codigo", "Código de Flowless", false, func(t *Tarea) error { return a.obtenerCodigo(t, inst) }},
		{"base", "Base de datos (servicio de Windows)", false, a.baseWindowsServicio},
		{"env", "Configuración de producción (.env)", false, func(t *Tarea) error { return a.escribirEnvProd(t, "windows") }},
	}
	ps = append(ps, a.pasosDeLaApp(true)...)
	return append(ps,
		pasoInst{"servicios", "Web con HTTPS, cola y tareas (arrancan con el servidor)", false, a.serviciosWindows},
		pasoInst{"aviso", "Avisar al Flowless de origen", true, a.avisarOrigen},
	)
}

func esAdministrador() bool {
	if runtime.GOOS != "windows" {
		return os.Geteuid() == 0
	}
	// «net session» solo responde con permisos de administrador (truco clásico, sin APIs).
	c := exec.Command("net", "session")
	sinVentana(c)
	return c.Run() == nil
}

// elevar reabre este programa con permisos de administrador (pide el UAC).
func elevar() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	q := "'" + strings.ReplaceAll(exe, "'", "''") + "'"
	c := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", "Start-Process -FilePath "+q+" -Verb RunAs")
	sinVentana(c)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("Windows no lo abrió como administrador: %s", strings.TrimSpace(string(out)))
	}
	return nil
}

// baseWindowsServicio: initdb y PostgreSQL registrado como servicio de Windows
// (arranca con el equipo, con la cuenta de red: nunca como administrador).
func (a *App) baseWindowsServicio(t *Tarea) error {
	p := a.pila()
	if err := a.datosPostgres(t); err != nil {
		return err
	}
	d := a.Estado.Copia()
	datos := p.Ruta("datos", "postgres")
	consulta := exec.Command("sc.exe", "query", servicioPGWin)
	sinVentana(consulta)
	if consulta.Run() != nil {
		t.Linea("Dando acceso a la cuenta de red sobre los datos de la base…")
		for _, dir := range []string{datos, p.Ruta("logs")} {
			if err := t.Correr(p.Ruta("datos"), nil, nil, 5*time.Minute, nil, "icacls", dir, "/grant", sidCuentaRed+":(OI)(CI)F", "/T", "/Q"); err != nil {
				return err
			}
		}
		_ = t.Correr(p.Ruta("datos"), nil, nil, 5*time.Minute, nil, "icacls", p.Dir("postgres"), "/grant", sidCuentaRed+":(OI)(CI)RX", "/T", "/Q")
		if err := t.Correr(p.Ruta("datos"), nil, nil, 2*time.Minute, nil, p.pgBin("pg_ctl"), "register", "-N", servicioPGWin,
			"-U", cuentaRedWin, "-D", datos, "-S", "auto", "-w",
			"-o", fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1", d.PuertoDB)); err != nil {
			return err
		}
	} else {
		t.Linea("El servicio %s ya existe.", servicioPGWin)
	}
	if !puertoAbierto(d.PuertoDB) {
		_ = t.Correr(p.Ruta("datos"), nil, nil, 2*time.Minute, nil, "sc.exe", "start", servicioPGWin)
	}
	if !esperarPuerto(d.PuertoDB, 90*time.Second) {
		return fmt.Errorf("el servicio %s no arrancó (míralo en el Visor de eventos → Aplicación)", servicioPGWin)
	}
	return a.crearBaseFlowless(t)
}

func (a *App) serviciosWindows(t *Tarea) error {
	p := a.pila()
	d := a.Estado.Copia()
	// 1. El programa vive en la carpeta de Flowless: el que se bajó puede borrarse.
	exe, _ := os.Executable()
	destino := p.Ruta("flowless-install.exe")
	if !mismoArchivo(exe, destino) {
		_ = exec.Command("schtasks", "/End", "/TN", tareaWindows).Run()
		time.Sleep(2 * time.Second)
		if err := copiar(exe, destino); err != nil {
			return fmt.Errorf("no pude copiar Flowless Install a %s: %w", destino, err)
		}
	}
	// 2. Lo que necesita el modo servicio (sin el estado del usuario ni sus secretos).
	if err := guardarConfigServicio(d); err != nil {
		return err
	}
	if err := p.CaddyfileProd(d); err != nil {
		return err
	}
	// 3. Cortafuegos: solo los puertos de la web.
	puertos := "80,443"
	if d.Dominio == "" {
		puertos = fmt.Sprint(d.PuertoWeb)
	}
	_ = exec.Command("netsh", "advfirewall", "firewall", "delete", "rule", "name=Flowless web").Run()
	if err := t.Correr(p.Base, nil, nil, time.Minute, nil, "netsh", "advfirewall", "firewall", "add", "rule",
		"name=Flowless web", "dir=in", "action=allow", "protocol=TCP", "localport="+puertos); err != nil {
		t.Linea("⚠ No pude abrir el cortafuegos (%v): ábrelo a mano para los puertos %s.", err, puertos)
	}
	// 4. La tarea que lo levanta todo al encender el servidor, como SYSTEM, sin límite de tiempo.
	xml := p.Ruta("config", "tarea-flowless.xml")
	if err := os.WriteFile(xml, tareaXML(destino, p.Base), 0o644); err != nil {
		return err
	}
	if err := t.Correr(p.Base, nil, nil, time.Minute, nil, "schtasks", "/Create", "/TN", tareaWindows, "/XML", xml, "/F"); err != nil {
		return err
	}
	_ = exec.Command("schtasks", "/End", "/TN", tareaWindows).Run()
	if err := t.Correr(p.Base, nil, nil, time.Minute, nil, "schtasks", "/Run", "/TN", tareaWindows); err != nil {
		return err
	}
	puerto := d.PuertoWeb
	if d.Dominio != "" {
		puerto = 443
	}
	if !esperarPuerto(puerto, 2*time.Minute) {
		return fmt.Errorf("la web no respondió en el puerto %d (detalle en %s)", puerto, p.Ruta("logs", "web.log"))
	}
	t.Linea("Flowless arranca solo al encender el servidor (tarea «%s»).", tareaWindows)
	return nil
}

func mismoArchivo(a, b string) bool {
	ia, err1 := os.Stat(a)
	ib, err2 := os.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(ia, ib)
}

// tareaXML: la tarea programada en UTF-16 (schtasks no acepta otra cosa sin quejarse).
func tareaXML(exe, base string) []byte {
	x := func(s string) string {
		r := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")
		return r.Replace(s)
	}
	s := `<?xml version="1.0" encoding="UTF-16"?>
<Task version="1.2" xmlns="http://schemas.microsoft.com/windows/2004/02/mit/task">
  <RegistrationInfo><Description>Flowless: web, PHP, cola y tareas programadas (Flowless Install).</Description></RegistrationInfo>
  <Triggers><BootTrigger><Enabled>true</Enabled></BootTrigger></Triggers>
  <Principals><Principal id="Author"><UserId>S-1-5-18</UserId><RunLevel>HighestAvailable</RunLevel></Principal></Principals>
  <Settings>
    <MultipleInstancesPolicy>IgnoreNew</MultipleInstancesPolicy>
    <DisallowStartIfOnBatteries>false</DisallowStartIfOnBatteries>
    <StopIfGoingOnBatteries>false</StopIfGoingOnBatteries>
    <AllowHardTerminate>true</AllowHardTerminate>
    <StartWhenAvailable>true</StartWhenAvailable>
    <RunOnlyIfNetworkAvailable>false</RunOnlyIfNetworkAvailable>
    <IdleSettings><StopOnIdleEnd>false</StopOnIdleEnd><RestartOnIdle>false</RestartOnIdle></IdleSettings>
    <AllowStartOnDemand>true</AllowStartOnDemand>
    <Enabled>true</Enabled>
    <Hidden>false</Hidden>
    <RunOnlyIfIdle>false</RunOnlyIfIdle>
    <WakeToRun>false</WakeToRun>
    <ExecutionTimeLimit>PT0S</ExecutionTimeLimit>
    <Priority>5</Priority>
    <RestartOnFailure><Interval>PT1M</Interval><Count>999</Count></RestartOnFailure>
  </Settings>
  <Actions Context="Author">
    <Exec><Command>` + x(exe) + `</Command><Arguments>--servicios --base "` + x(base) + `"</Arguments><WorkingDirectory>` + x(base) + `</WorkingDirectory></Exec>
  </Actions>
</Task>
`
	u := utf16.Encode([]rune(s))
	out := []byte{0xFF, 0xFE}
	for _, c := range u {
		out = append(out, byte(c), byte(c>>8))
	}
	return out
}

// CaddyfileProd: con dominio, HTTPS automático (Let's Encrypt) en 80/443; sin
// dominio, HTTP en todas las interfaces del puerto elegido.
func (p *Pila) CaddyfileProd(d Datos) error {
	var ups []string
	for i := 1; i <= poolPHP; i++ {
		ups = append(ups, fmt.Sprintf("127.0.0.1:%d", 9100+i))
	}
	global := "\tadmin off\n"
	sitio := fmt.Sprintf(":%d", d.PuertoWeb)
	if d.Dominio != "" {
		sitio = d.Dominio
		if d.CorreoTLS != "" {
			global += "\temail " + d.CorreoTLS + "\n"
		}
	} else {
		global += "\tauto_https off\n"
	}
	public := filepath.ToSlash(filepath.Join(p.Instancia(), "public"))
	c := fmt.Sprintf(`# Generado por Flowless Install (producción): se reescribe al cambiar el dominio.
{
%s	log {
		output file %q {
			roll_size 20MiB
			roll_keep 5
		}
	}
}

%s {
	root * %q
	encode zstd gzip
	request_body {
		max_size 260MB
	}
	header {
		-Server
		X-Content-Type-Options nosniff
		Referrer-Policy strict-origin-when-cross-origin
	}
	php_fastcgi %s {
		read_timeout 300s
		write_timeout 300s
		lb_policy least_conn
		lb_try_duration 10s
	}
	file_server
}
`, global, filepath.ToSlash(p.Ruta("logs", "web.log")), sitio, public, strings.Join(ups, " "))
	return os.WriteFile(p.Ruta("config", "Caddyfile"), []byte(c), 0o644)
}

// ── El modo servicio de Windows (lo lanza la tarea «Flowless» como SYSTEM) ──

type configServicio struct {
	Perfil    string `json:"perfil"`
	Base      string `json:"base"`
	PuertoWeb int    `json:"puerto_web"`
	PuertoDB  int    `json:"puerto_db"`
	Dominio   string `json:"dominio"`
}

func guardarConfigServicio(d Datos) error {
	b, _ := json.MarshalIndent(configServicio{d.Perfil, d.Base, d.PuertoWeb, d.PuertoDB, d.Dominio}, "", "  ")
	if err := os.MkdirAll(filepath.Join(d.Base, "config"), 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(d.Base, "config", archivoServSvc), b, 0o644)
}

func leerConfigServicio(base string) (Datos, error) {
	b, err := os.ReadFile(filepath.Join(base, "config", archivoServSvc))
	if err != nil {
		return Datos{}, fmt.Errorf("no hay una instalación de producción en %s: %w", base, err)
	}
	var c configServicio
	if err := json.Unmarshal(b, &c); err != nil {
		return Datos{}, err
	}
	return Datos{Perfil: c.Perfil, Base: c.Base, PuertoWeb: c.PuertoWeb, PuertoDB: c.PuertoDB, Dominio: c.Dominio}, nil
}

// ServirProduccion: levanta los servicios y deja su estado en un archivo cada 5 s
// (el panel, que corre con la cuenta de la persona, lo lee de ahí). No vuelve.
func ServirProduccion(base string, m *Manifiesto) error {
	d, err := leerConfigServicio(base)
	if err != nil {
		return err
	}
	matarHijosAlSalir() // si la tarea se detiene, no quedan PHP ni Caddy huérfanos
	p := &Pila{Base: d.Base, M: m, Prod: true}
	sup := NuevoSupervisor(p.Ruta("logs"), serviciosNativos(p, d))
	sup.IniciarTodo(nil)
	ruta := p.Ruta("config", "estado-servicios.json")
	for {
		b, _ := json.Marshal(map[string]any{"hora": time.Now().Format(time.RFC3339), "servicios": sup.Estado()})
		_ = os.WriteFile(ruta+".parte", b, 0o644)
		_ = os.Rename(ruta+".parte", ruta)
		time.Sleep(5 * time.Second)
	}
}

// estadoServiciosWindows: lo que dejó el modo servicio; si está viejo, todo detenido.
func estadoServiciosWindows(p *Pila, d Datos) []map[string]any {
	var e struct {
		Hora      string           `json:"hora"`
		Servicios []map[string]any `json:"servicios"`
	}
	b, err := os.ReadFile(p.Ruta("config", "estado-servicios.json"))
	if err == nil && json.Unmarshal(b, &e) == nil {
		if h, err := time.Parse(time.RFC3339, e.Hora); err == nil && time.Since(h) < 30*time.Second {
			return e.Servicios
		}
	}
	var out []map[string]any
	for _, s := range serviciosNativos(p, d) {
		out = append(out, map[string]any{"clave": s.Clave, "nombre": s.Nombre, "estado": "detenido", "puerto": s.Puerto})
	}
	return out
}

func tareaWindowsAccion(accion string) error {
	correr := func(args ...string) error {
		c := exec.Command("schtasks", args...)
		sinVentana(c)
		if out, err := c.CombinedOutput(); err != nil {
			if !esAdministrador() {
				return fmt.Errorf("para iniciar o detener Flowless abre este programa como administrador")
			}
			return fmt.Errorf("%s", strings.TrimSpace(string(out)))
		}
		return nil
	}
	switch accion {
	case "detener":
		return correr("/End", "/TN", tareaWindows)
	case "reiniciar":
		_ = correr("/End", "/TN", tareaWindows)
		time.Sleep(3 * time.Second)
	}
	return correr("/Run", "/TN", tareaWindows)
}

// ── Linux ───────────────────────────────────────────────────────────────────

// Distro: lo que dice /etc/os-release.
type Distro struct{ ID, Version, Codename string }

func leerDistro(b []byte) Distro {
	var d Distro
	for _, l := range strings.Split(string(b), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(l), "=")
		if !ok {
			continue
		}
		v = strings.Trim(v, `"'`)
		switch k {
		case "ID":
			d.ID = v
		case "VERSION_ID":
			d.Version = v
		case "VERSION_CODENAME":
			d.Codename = v
		}
	}
	return d
}

func (d Distro) Soportada() bool {
	switch d.ID {
	case "ubuntu":
		return d.Version == "22.04" || d.Version == "24.04"
	case "debian":
		return d.Version == "12" || d.Version == "13"
	}
	return false
}

func (d Distro) String() string {
	if d.ID == "" {
		return ""
	}
	return strings.ToUpper(d.ID[:1]) + d.ID[1:] + " " + d.Version
}

// scriptPaquetes: instala nginx, PHP 8.3, PostgreSQL 16, Redis y lo demás. Los
// repositorios de terceros (ondrej/sury para PHP, PGDG para PostgreSQL) solo se
// agregan si la distribución no trae esa versión.
func scriptPaquetes(d Distro) string {
	php := []string{"fpm", "cli", "pgsql", "mbstring", "xml", "zip", "gd", "curl", "intl", "bcmath", "redis", "opcache", "soap", "sqlite3"}
	var paquetes []string
	for _, x := range php {
		paquetes = append(paquetes, "php"+phpLinux+"-"+x)
	}
	repoPHP := `add-apt-repository -y ppa:ondrej/php`
	if d.ID == "debian" {
		repoPHP = `curl -fsSL https://packages.sury.org/php/apt.gpg -o /usr/share/keyrings/deb.sury.org-php.gpg
  echo "deb [signed-by=/usr/share/keyrings/deb.sury.org-php.gpg] https://packages.sury.org/php/ ` + d.Codename + ` main" > /etc/apt/sources.list.d/php-sury.list`
	}
	return `set -euo pipefail
export DEBIAN_FRONTEND=noninteractive
apt-get update -q
apt-get install -y -q ca-certificates curl gnupg lsb-release unzip git acl software-properties-common postgresql-common nginx redis-server poppler-utils mupdf-tools
if ! apt-cache policy php` + phpLinux + `-fpm | grep -q 'Candidate: [0-9]'; then
  echo "Agregando el repositorio de PHP ` + phpLinux + `…"
  ` + repoPHP + `
  apt-get update -q
fi
if ! apt-cache policy postgresql-16 | grep -q 'Candidate: [0-9]'; then
  echo "Agregando el repositorio de PostgreSQL 16…"
  /usr/share/postgresql-common/pgdg/apt.postgresql.org.sh -y
fi
apt-get install -y -q postgresql-16 ` + strings.Join(paquetes, " ") + `
systemctl enable --now postgresql redis-server nginx php` + phpLinux + `-fpm
php` + phpLinux + ` -v | head -1
`
}

func (a *App) pasosProdLinux() []pasoInst {
	p := a.pila()
	inst := p.Instancia()
	raiz := func(t *Tarea, timeout time.Duration, nombre string, args ...string) error {
		return t.Correr(p.Base, nil, nil, timeout, nil, nombre, args...)
	}
	duenio := func(t *Tarea, rutas ...string) error {
		return raiz(t, 10*time.Minute, "chown", append([]string{"-R", usuarioLinux + ":" + usuarioLinux}, rutas...)...)
	}
	ps := []pasoInst{
		{"sistema", "Servidor compatible", false, func(t *Tarea) error {
			if os.Geteuid() != 0 {
				return fmt.Errorf("un servidor se instala como root: vuelve a abrir el programa con sudo")
			}
			b, _ := os.ReadFile("/etc/os-release")
			d := leerDistro(b)
			if !d.Soportada() {
				return fmt.Errorf("este instalador conoce Ubuntu 22.04/24.04 y Debian 12/13 (este es %s)", def(d.String(), "desconocido"))
			}
			t.Linea("%s · %.1f GB de memoria.", d, memoriaGB())
			if m := memoriaGB(); m > 0 && m < 3.5 {
				t.Linea("⚠ Con menos de 4 GB de memoria compilar la interfaz es lento: el instalador la compila por partes.")
			}
			return nil
		}},
		{"paquetes", "Paquetes del sistema (nginx, PHP 8.3, PostgreSQL 16, Redis)", false, func(t *Tarea) error {
			b, _ := os.ReadFile("/etc/os-release")
			return raiz(t, 40*time.Minute, "bash", "-c", scriptPaquetes(leerDistro(b)))
		}},
		{"usuario", "Usuario de sistema «flowless»", false, func(t *Tarea) error {
			if exec.Command("id", "-u", usuarioLinux).Run() != nil {
				if err := raiz(t, time.Minute, "useradd", "--system", "--user-group", "--home-dir", p.Ruta("datos", "home"),
					"--shell", "/usr/sbin/nologin", usuarioLinux); err != nil {
					return err
				}
			}
			for _, d := range []string{"datos", filepath.Join("datos", "home"), "logs", "descargas", "config"} {
				if err := os.MkdirAll(p.Ruta(d), 0o755); err != nil {
					return err
				}
			}
			return duenio(t, p.Ruta("datos"), p.Ruta("logs"))
		}},
		{"pila", "Node y Composer", false, p.Herramientas},
		{"codigo", "Código de Flowless", false, func(t *Tarea) error {
			if err := a.obtenerCodigo(t, inst); err != nil {
				return err
			}
			return duenio(t, inst)
		}},
		{"base", "Base de datos", false, a.baseLinux},
		{"env", "Configuración de producción (.env)", false, func(t *Tarea) error {
			if err := a.escribirEnvProd(t, "linux"); err != nil {
				return err
			}
			return duenio(t, filepath.Join(inst, ".env"))
		}},
	}
	ps = append(ps, a.pasosDeLaApp(true)...)
	return append(ps,
		pasoInst{"web", "Servidor web, cola y tareas (systemd)", false, a.serviciosLinux},
		pasoInst{"https", "Certificado HTTPS (Let's Encrypt)", true, a.httpsLinux},
		pasoInst{"aviso", "Avisar al Flowless de origen", true, a.avisarOrigen},
	)
}

func (a *App) baseLinux(t *Tarea) error {
	sec := a.Estado.Secretos()
	if sec.DBClave == "" {
		sec.DBClave = texto(24)
		a.Estado.Cambiar(func(s *Estado) { s.sec.DBClave = sec.DBClave })
	}
	clave := sec.DBClave
	psql := func(sql string) error {
		return t.Correr("/", nil, nil, time.Minute, []string{clave}, "runuser", "-u", "postgres", "--", "psql", "-v", "ON_ERROR_STOP=1", "-qc", sql)
	}
	if err := psql(`DO $$ BEGIN
  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'flowless') THEN CREATE ROLE flowless LOGIN PASSWORD '` + clave + `';
  ELSE ALTER ROLE flowless LOGIN PASSWORD '` + clave + `'; END IF;
END $$;`); err != nil {
		return err
	}
	out, _ := exec.Command("runuser", "-u", "postgres", "--", "psql", "-tAc", "SELECT 1 FROM pg_database WHERE datname = 'flowless'").Output()
	if strings.TrimSpace(string(out)) == "1" {
		t.Linea("La base «flowless» ya existe.")
		return nil
	}
	return t.Correr("/", nil, nil, time.Minute, nil, "runuser", "-u", "postgres", "--", "createdb", "-O", "flowless", "-E", "UTF8", "flowless")
}

func (a *App) serviciosLinux(t *Tarea) error {
	p := a.pila()
	d := a.Estado.Copia()
	inst := p.Instancia()
	// El programa queda en la carpeta de Flowless: lo usa el despliegue del CI/CD.
	if exe, err := os.Executable(); err == nil && !mismoArchivo(exe, p.Ruta("flowless-install")) {
		if err := copiar(exe, p.Ruta("flowless-install")); err != nil {
			return err
		}
		_ = os.Chmod(p.Ruta("flowless-install"), 0o755)
	}
	if err := guardarConfigServicio(d); err != nil {
		return err
	}
	archivos := map[string]string{
		"/etc/php/" + phpLinux + "/fpm/pool.d/flowless.conf":   poolFPM(p),
		"/etc/php/" + phpLinux + "/fpm/conf.d/99-flowless.ini": phpIniLinux,
		"/etc/php/" + phpLinux + "/cli/conf.d/99-flowless.ini": phpIniLinux,
		"/etc/nginx/sites-available/flowless":                  sitioNginx(inst, d.Dominio),
		"/etc/systemd/system/flowless-queue.service":           unidadSystemd(p, "Cola de trabajos de Flowless", "queue:work --sleep=2 --tries=1 --timeout=900 --max-time=3600"),
		"/etc/systemd/system/flowless-scheduler.service":       unidadSystemd(p, "Tareas programadas de Flowless", "schedule:work"),
	}
	for ruta, contenido := range archivos {
		if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(ruta, []byte(contenido), 0o644); err != nil {
			return fmt.Errorf("no pude escribir %s: %w", ruta, err)
		}
		t.Linea("✓ %s", ruta)
	}
	_ = os.Remove("/etc/nginx/sites-enabled/default")
	_ = os.Remove("/etc/nginx/sites-enabled/flowless")
	if err := os.Symlink("/etc/nginx/sites-available/flowless", "/etc/nginx/sites-enabled/flowless"); err != nil {
		return err
	}
	pasos := [][]string{
		{"nginx", "-t"},
		{"systemctl", "daemon-reload"},
		{"systemctl", "restart", "php" + phpLinux + "-fpm"},
		{"systemctl", "reload", "nginx"},
		{"systemctl", "enable", "--now", "flowless-queue", "flowless-scheduler"},
		{"systemctl", "restart", "flowless-queue", "flowless-scheduler"},
	}
	for _, c := range pasos {
		if err := t.Correr("/", nil, nil, 2*time.Minute, nil, c[0], c[1:]...); err != nil {
			return err
		}
	}
	if salida(5*time.Second, "ufw", "status") != "" && strings.Contains(salida(5*time.Second, "ufw", "status"), "active") {
		_ = t.Correr("/", nil, nil, time.Minute, nil, "ufw", "allow", "Nginx Full")
	}
	if !esperarPuerto(80, 30*time.Second) {
		return fmt.Errorf("nginx no responde en el puerto 80 (mira «journalctl -u nginx»)")
	}
	return nil
}

func (a *App) httpsLinux(t *Tarea) error {
	d := a.Estado.Copia()
	if d.Dominio == "" {
		t.Linea("Sin dominio: queda en HTTP. Cuando tengas uno, vuelve a instalar este paso con el dominio puesto.")
		return nil
	}
	if err := t.Correr("/", append(os.Environ(), "DEBIAN_FRONTEND=noninteractive"), nil, 10*time.Minute, nil, "apt-get", "install", "-y", "-q", "certbot", "python3-certbot-nginx"); err != nil {
		return err
	}
	args := []string{"--nginx", "-d", d.Dominio, "--non-interactive", "--agree-tos", "--redirect"}
	if d.CorreoTLS != "" {
		args = append(args, "-m", d.CorreoTLS)
	} else {
		args = append(args, "--register-unsafely-without-email")
	}
	if err := t.Correr("/", nil, nil, 10*time.Minute, nil, "certbot", args...); err != nil {
		return fmt.Errorf("Let's Encrypt no dio el certificado: revisa que %s apunte a este servidor y que el puerto 80 esté abierto (%w)", d.Dominio, err)
	}
	return nil
}

func poolFPM(p *Pila) string {
	return `; Generado por Flowless Install.
[flowless]
user = flowless
group = flowless
listen = /run/php/flowless.sock
listen.owner = www-data
listen.group = www-data
pm = dynamic
pm.max_children = 16
pm.start_servers = 4
pm.min_spare_servers = 2
pm.max_spare_servers = 6
pm.max_requests = 1000
request_terminate_timeout = 300
catch_workers_output = yes
php_admin_value[error_log] = ` + p.Ruta("logs", "php.log") + `
`
}

const phpIniLinux = `; Generado por Flowless Install.
memory_limit = 1024M
max_execution_time = 300
upload_max_filesize = 256M
post_max_size = 260M
max_input_vars = 10000
expose_php = Off
display_errors = Off
opcache.enable = 1
opcache.memory_consumption = 256
opcache.max_accelerated_files = 40000
opcache.validate_timestamps = 1
opcache.revalidate_freq = 60
realpath_cache_size = 16M
`

func sitioNginx(inst, dominio string) string {
	nombre := "_"
	if dominio != "" {
		nombre = dominio
	}
	return `# Generado por Flowless Install.
server {
    listen 80 default_server;
    listen [::]:80 default_server;
    server_name ` + nombre + `;
    root ` + filepath.Join(inst, "public") + `;
    index index.php;
    client_max_body_size 260m;
    server_tokens off;
    add_header X-Content-Type-Options nosniff;
    add_header Referrer-Policy strict-origin-when-cross-origin;
    gzip on;
    gzip_types text/css application/javascript application/json image/svg+xml;

    location / {
        try_files $uri $uri/ /index.php?$query_string;
    }
    location ~ \.php$ {
        include snippets/fastcgi-php.conf;
        fastcgi_pass unix:/run/php/flowless.sock;
        fastcgi_read_timeout 300;
    }
    location ~ /\.(?!well-known) {
        deny all;
    }
}
`
}

func unidadSystemd(p *Pila, descripcion, comando string) string {
	return `# Generado por Flowless Install.
[Unit]
Description=` + descripcion + `
After=network.target postgresql.service redis-server.service

[Service]
User=flowless
Group=flowless
WorkingDirectory=` + p.Instancia() + `
ExecStart=` + p.php() + ` artisan ` + comando + `
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
`
}

var unidadesLinux = []struct{ Clave, Nombre, Unidad string }{
	{"postgres", "Base de datos (PostgreSQL)", "postgresql"},
	{"redis", "Caché (Redis)", "redis-server"},
	{"php", "PHP (FPM)", "php" + phpLinux + "-fpm"},
	{"web", "Servidor web (nginx)", "nginx"},
	{"cola", "Cola de trabajos", "flowless-queue"},
	{"programador", "Tareas programadas", "flowless-scheduler"},
}

func estadoServiciosLinux() []map[string]any {
	var out []map[string]any
	for _, u := range unidadesLinux {
		e := strings.TrimSpace(salida(5*time.Second, "systemctl", "is-active", u.Unidad))
		estado := map[string]string{"active": "corriendo", "activating": "arrancando", "failed": "fallando"}[e]
		if estado == "" {
			estado = "detenido"
		}
		out = append(out, map[string]any{"clave": u.Clave, "nombre": u.Nombre, "estado": estado})
	}
	return out
}

func unidadLinux(clave string) string {
	for _, u := range unidadesLinux {
		if u.Clave == clave {
			return u.Unidad
		}
	}
	return ""
}

func accionLinux(clave, accion string) error {
	verbo := map[string]string{"detener": "stop", "reiniciar": "restart"}[accion]
	if verbo == "" {
		verbo = "start"
	}
	var unidades []string
	if clave == "" || clave == "todos" {
		for _, u := range unidadesLinux {
			if verbo != "stop" || (u.Clave == "cola" || u.Clave == "programador" || u.Clave == "web" || u.Clave == "php") {
				unidades = append(unidades, u.Unidad) // «detener todo» no apaga la base ni Redis
			}
		}
	} else if u := unidadLinux(clave); u != "" {
		unidades = []string{u}
	} else {
		return fmt.Errorf("servicio desconocido: %s", clave)
	}
	out, err := exec.Command("systemctl", append([]string{verbo}, unidades...)...).CombinedOutput()
	if err != nil {
		if os.Geteuid() != 0 {
			return fmt.Errorf("para manejar los servicios abre este programa con sudo")
		}
		return fmt.Errorf("%s", strings.TrimSpace(string(out)))
	}
	return nil
}

func logLinux(clave string, n int) []string {
	u := unidadLinux(clave)
	if u == "" {
		return nil
	}
	out := salida(10*time.Second, "journalctl", "-u", u, "-n", fmt.Sprint(n), "--no-pager", "-o", "short-iso")
	return strings.Split(strings.TrimRight(out, "\n"), "\n")
}

// ── Comunes a los dos servidores ────────────────────────────────────────────

var reDominio = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z]{2,63}$`)

// validarDominio: un nombre de host (sin http://, sin ruta, sin puerto).
func validarDominio(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimSuffix(strings.TrimPrefix(strings.TrimPrefix(s, "https://"), "http://"), "/")
	if s == "" {
		return "", nil
	}
	if !reDominio.MatchString(s) {
		return "", fmt.Errorf("«%s» no es un dominio (ejemplo: flowless.miempresa.com)", s)
	}
	return s, nil
}

// ipDelServidor: la primera IPv4 que no es de la propia máquina (para la URL sin dominio).
func ipDelServidor() string {
	ifs, _ := net.InterfaceAddrs()
	for _, a := range ifs {
		if n, ok := a.(*net.IPNet); ok && !n.IP.IsLoopback() && n.IP.To4() != nil && !n.IP.IsLinkLocalUnicast() {
			return n.IP.String()
		}
	}
	return "localhost"
}

// urlProd: https://dominio, o http://IP[:puerto] sin dominio.
func urlProd(d Datos) string {
	if d.Dominio != "" {
		return "https://" + d.Dominio
	}
	if d.PuertoWeb == 80 || d.PuertoWeb == 0 {
		return "http://" + ipDelServidor()
	}
	return fmt.Sprintf("http://%s:%d", ipDelServidor(), d.PuertoWeb)
}

func (a *App) escribirEnvProd(t *Tarea, sistema string) error {
	d := a.Estado.Copia()
	inst := a.pila().Instancia()
	if _, err := os.Stat(filepath.Join(inst, ".env")); err == nil {
		t.Linea("Ya hay un .env en la instancia: se conserva.")
		return nil
	}
	c := Config{Modo: "nativo", Puerto: d.PuertoWeb, URL: d.URL, Produccion: true}
	c.DBHost, c.DBPuerto, c.DBNombre, c.DBUsuario, c.DBClave = "127.0.0.1", d.PuertoDB, "flowless", "flowless", a.Estado.Secretos().DBClave
	c.Extra = map[string]string{
		// El autor de ModSeeders vacío: producción no captura ni siembra aportes.
		"MODSEEDER_AUTHOR": "",
		// El correo se configura después en Configuración → Correo.
		"MAIL_MAILER":          "log",
		"BROADCAST_CONNECTION": "log",
		"LOG_CHANNEL":          "daily",
	}
	if d.Dominio != "" {
		c.Extra["SESSION_SECURE_COOKIE"] = "true"
	}
	if sistema == "linux" {
		// Con Redis del sistema: sesión y caché fuera de la base (la cola sigue en la base).
		c.Extra["SESSION_DRIVER"], c.Extra["CACHE_STORE"] = "redis", "redis"
		c.Extra["REDIS_CLIENT"], c.Extra["REDIS_HOST"], c.Extra["REDIS_PORT"] = "phpredis", "127.0.0.1", "6379"
	}
	generada, err := EscribirEnv(inst, c)
	if err != nil {
		return err
	}
	t.Linea(".env de producción listo (APP_DEBUG apagado, dirección %s).", d.URL)
	if generada != "" {
		t.Linea("Se creó una llave nueva para la bóveda de secretos: está en el .env (FLOWLESS_VAULT_KEY). Guárdala en un lugar seguro: sin ella no se leen las claves guardadas.")
	}
	return nil
}

package main

import (
	"bufio"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// El SUPERVISOR de la PC de desarrollo (spec §4.1.3): cada servicio de Flowless
// es un proceso hijo que se vuelve a levantar si se cae, con espera creciente
// para no girar en vacío. Sin servicios de Windows ni NSSM: lo cuida este mismo
// programa, que arranca con la sesión (acceso directo en «Inicio»).

type DefServicio struct {
	Clave, Nombre string
	Puerto        int
	Opcional      bool // se puede apagar desde el panel (Vite, Mailpit)
	Comando       func() (*exec.Cmd, error)
	// Externo: el proceso no es hijo directo (PostgreSQL vía pg_ctl). Se arranca
	// con Comando, se vigila con Vivo y se detiene con Parar.
	Externo bool
	Vivo    func() bool
	Parar   func()
	AlParar func() // limpieza (Vite deja public/hot)
}

type proceso struct {
	def       DefServicio
	cmd       *exec.Cmd
	estado    string // detenido | arrancando | corriendo | fallando
	reinicios int
	desde     time.Time
	err       string
	quiere    bool // el usuario lo quiere encendido
	fin       chan struct{}
}

type Supervisor struct {
	mu    sync.Mutex
	logs  string
	orden []string
	ps    map[string]*proceso
}

func NuevoSupervisor(logs string, defs []DefServicio) *Supervisor {
	s := &Supervisor{logs: logs, ps: map[string]*proceso{}}
	for _, d := range defs {
		s.orden = append(s.orden, d.Clave)
		s.ps[d.Clave] = &proceso{def: d, estado: "detenido"}
	}
	return s
}

func (s *Supervisor) Iniciar(clave string) error {
	s.mu.Lock()
	p := s.ps[clave]
	if p == nil {
		s.mu.Unlock()
		return fmt.Errorf("servicio desconocido: %s", clave)
	}
	if p.quiere {
		s.mu.Unlock()
		return nil
	}
	p.quiere, p.reinicios, p.err = true, 0, ""
	p.fin = make(chan struct{})
	s.mu.Unlock()
	go s.vigilar(p)
	return nil
}

func (s *Supervisor) Detener(clave string) {
	s.mu.Lock()
	p := s.ps[clave]
	if p == nil || !p.quiere {
		s.mu.Unlock()
		return
	}
	p.quiere = false
	close(p.fin)
	cmd := p.cmd
	s.mu.Unlock()
	if p.def.Externo && p.def.Parar != nil {
		p.def.Parar()
	} else if cmd != nil && cmd.Process != nil {
		matarArbol(cmd.Process.Pid)
	}
	if p.def.AlParar != nil {
		p.def.AlParar()
	}
	s.mu.Lock()
	p.estado = "detenido"
	s.mu.Unlock()
}

// IniciarTodo respeta el orden (la base primero) y espera a que la base escuche.
func (s *Supervisor) IniciarTodo(excepto map[string]bool) {
	for _, c := range s.orden {
		if excepto[c] {
			continue
		}
		_ = s.Iniciar(c)
		if c == "postgres" {
			esperarPuerto(s.ps[c].def.Puerto, 60*time.Second)
		}
	}
}

func (s *Supervisor) DetenerTodo() {
	for i := len(s.orden) - 1; i >= 0; i-- {
		s.Detener(s.orden[i])
	}
}

func (s *Supervisor) vigilar(p *proceso) {
	espera := time.Second
	for {
		select {
		case <-p.fin:
			return
		default:
		}
		s.mu.Lock()
		p.estado, p.desde = "arrancando", time.Now()
		s.mu.Unlock()

		inicio := time.Now()
		err := s.correr(p)
		select {
		case <-p.fin:
			return
		default:
		}
		s.mu.Lock()
		p.reinicios++
		p.estado = "fallando"
		if err != nil {
			p.err = err.Error()
		}
		s.mu.Unlock()
		// Si estuvo arriba un rato, la caída es nueva: se reintenta enseguida.
		// php-cgi termina solo tras N peticiones (PHP_FCGI_MAX_REQUESTS): también.
		if time.Since(inicio) > time.Minute || err == nil {
			espera = time.Second
		} else if espera < 30*time.Second {
			espera *= 2
		}
		select {
		case <-p.fin:
			return
		case <-time.After(espera):
		}
	}
}

// correr arranca el servicio y vuelve cuando se cae (nil si terminó solo y bien).
func (s *Supervisor) correr(p *proceso) error {
	log, err := abrirLog(filepath.Join(s.logs, p.def.Clave+".log"))
	if err != nil {
		return err
	}
	defer log.Close()
	fmt.Fprintf(log, "\n── %s · arrancando %s\n", time.Now().Format("2006-01-02 15:04:05"), p.def.Nombre)

	cmd, err := p.def.Comando()
	if err != nil {
		fmt.Fprintf(log, "no se pudo preparar: %v\n", err)
		return err
	}
	sinVentana(cmd)
	cmd.Stdout, cmd.Stderr = log, log

	if p.def.Externo {
		// pg_ctl arranca la base y vuelve: se vigila por su puerto.
		if err := cmd.Run(); err != nil && !p.def.Vivo() {
			return fmt.Errorf("no arrancó: %w (detalle en %s.log)", err, p.def.Clave)
		}
		s.marcarCorriendo(p, nil)
		for {
			select {
			case <-p.fin:
				return nil
			case <-time.After(5 * time.Second):
			}
			if !p.def.Vivo() {
				time.Sleep(3 * time.Second) // un reinicio de la base tarda: segunda mirada
				if !p.def.Vivo() {
					return fmt.Errorf("dejó de responder")
				}
			}
		}
	}

	if err := cmd.Start(); err != nil {
		return fmt.Errorf("no arrancó: %w", err)
	}
	s.marcarCorriendo(p, cmd)
	err = cmd.Wait()
	fmt.Fprintf(log, "── %s · terminó (%v)\n", time.Now().Format("2006-01-02 15:04:05"), err)
	if err != nil {
		return fmt.Errorf("se detuvo: %v (detalle en %s.log)", err, p.def.Clave)
	}
	return nil
}

func (s *Supervisor) marcarCorriendo(p *proceso, cmd *exec.Cmd) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p.cmd = cmd
	p.estado, p.desde, p.err = "corriendo", time.Now(), ""
}

func (s *Supervisor) Estado() []map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []map[string]any
	for _, c := range s.orden {
		p := s.ps[c]
		pid := 0
		if p.cmd != nil && p.cmd.Process != nil && p.estado == "corriendo" {
			pid = p.cmd.Process.Pid
		}
		desde := ""
		if !p.desde.IsZero() && p.estado == "corriendo" {
			desde = p.desde.Format(time.RFC3339)
		}
		out = append(out, map[string]any{
			"clave": c, "nombre": p.def.Nombre, "estado": p.estado, "pid": pid, "reinicios": p.reinicios,
			"desde": desde, "error": p.err, "puerto": p.def.Puerto, "opcional": p.def.Opcional,
		})
	}
	return out
}

// Log devuelve las últimas n líneas del registro de un servicio.
func (s *Supervisor) Log(clave string, n int) []string {
	f, err := os.Open(filepath.Join(s.logs, filepath.Base(clave)+".log"))
	if err != nil {
		return nil
	}
	defer f.Close()
	if i, err := f.Stat(); err == nil && i.Size() > 512*1024 {
		_, _ = f.Seek(-512*1024, 2)
	}
	var lineas []string
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1<<20)
	for sc.Scan() {
		lineas = append(lineas, sc.Text())
		if len(lineas) > n*2 {
			lineas = lineas[len(lineas)-n:]
		}
	}
	if len(lineas) > n {
		lineas = lineas[len(lineas)-n:]
	}
	return lineas
}

// abrirLog agrega al final; pasado de 10 MB, lo rota a .1.
func abrirLog(ruta string) (*os.File, error) {
	_ = os.MkdirAll(filepath.Dir(ruta), 0o755)
	if i, err := os.Stat(ruta); err == nil && i.Size() > 10<<20 {
		_ = os.Remove(ruta + ".1")
		_ = os.Rename(ruta, ruta+".1")
	}
	return os.OpenFile(ruta, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
}

func puertoAbierto(p int) bool {
	c, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", p), 700*time.Millisecond)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func esperarPuerto(p int, max time.Duration) bool {
	limite := time.Now().Add(max)
	for time.Now().Before(limite) {
		if puertoAbierto(p) {
			return true
		}
		time.Sleep(500 * time.Millisecond)
	}
	return false
}

// ── Los servicios de Windows nativo (PC de desarrollo y servidor) ───────────

const poolPHP = 4

// serviciosNativos: en desarrollo, la base con pg_ctl, Mailpit y Vite; en un
// servidor (p.Prod), la base es un servicio de Windows y no hay Mailpit ni Vite.
func serviciosNativos(p *Pila, d Datos) []DefServicio {
	env := append(os.Environ(), p.Entorno()...)
	inst := p.Instancia()
	datosPG := p.Ruta("datos", "postgres")
	cmdEn := func(dir string, extra []string, nombre string, args ...string) func() (*exec.Cmd, error) {
		return func() (*exec.Cmd, error) {
			c := exec.Command(nombre, args...)
			c.Dir, c.Env = dir, append(append([]string{}, env...), extra...)
			return c, nil
		}
	}
	pgCtl := func(args ...string) *exec.Cmd {
		c := exec.Command(p.pgBin("pg_ctl"), args...)
		c.Env = env
		sinVentana(c)
		return c
	}

	var defs []DefServicio
	if p.Prod {
		sc := func(accion string) *exec.Cmd {
			c := exec.Command("sc.exe", accion, servicioPGWin)
			sinVentana(c)
			return c
		}
		defs = append(defs, DefServicio{
			Clave: "postgres", Nombre: "Base de datos (servicio " + servicioPGWin + ")", Puerto: d.PuertoDB, Externo: true,
			Comando: func() (*exec.Cmd, error) { return sc("start"), nil },
			Vivo:    func() bool { return puertoAbierto(d.PuertoDB) },
			Parar:   func() {}, // la base es del sistema: detener Flowless no la apaga
		})
	} else {
		defs = append(defs, DefServicio{
			Clave: "postgres", Nombre: "Base de datos (PostgreSQL)", Puerto: d.PuertoDB, Externo: true,
			Comando: func() (*exec.Cmd, error) {
				// pg_ctl (y no postgres.exe a secas): en Windows es quien le quita los
				// permisos de administrador al proceso, que PostgreSQL rechaza.
				// Un postmaster.pid de un apagón impide arrancar; solo se quita si de
				// verdad no hay una base escuchando (pg_ctl deja la base separada de
				// este programa: puede seguir viva de una sesión anterior).
				if !puertoAbierto(d.PuertoDB) {
					_ = os.Remove(filepath.Join(datosPG, "postmaster.pid"))
				}
				return pgCtl("start", "-w", "-t", "60", "-D", datosPG, "-l", p.Ruta("logs", "postgres-servidor.log"),
					"-o", fmt.Sprintf("-p %d -c listen_addresses=127.0.0.1", d.PuertoDB)), nil
			},
			Vivo:  func() bool { return puertoAbierto(d.PuertoDB) },
			Parar: func() { _ = pgCtl("stop", "-m", "fast", "-w", "-D", datosPG).Run() },
		})
	}
	for i := 1; i <= poolPHP; i++ {
		puerto := 9100 + i
		defs = append(defs, DefServicio{
			Clave: fmt.Sprintf("php%d", i), Nombre: fmt.Sprintf("PHP (proceso %d de %d)", i, poolPHP), Puerto: puerto,
			Comando: cmdEn(inst, []string{"PHP_FCGI_MAX_REQUESTS=1000"}, filepath.Join(p.Dir("php"), "php-cgi.exe"), "-b", fmt.Sprintf("127.0.0.1:%d", puerto)),
		})
	}
	// Caddy guarda sus certificados en su carpeta de datos: la de la instancia
	// (como SYSTEM, la del perfil de usuario no sirve).
	caddyEnv := []string{"XDG_DATA_HOME=" + p.Ruta("datos", "caddy"), "XDG_CONFIG_HOME=" + p.Ruta("datos", "caddy")}
	defs = append(defs,
		DefServicio{Clave: "web", Nombre: "Servidor web (Caddy)", Puerto: d.PuertoWeb,
			Comando: cmdEn(p.Ruta("config"), caddyEnv, p.Exe("caddy"), "run", "--config", p.Ruta("config", "Caddyfile"), "--adapter", "caddyfile")},
		DefServicio{Clave: "cola", Nombre: "Cola de trabajos",
			Comando: cmdEn(inst, nil, p.Exe("php"), "artisan", "queue:work", "--sleep=2", "--tries=1", "--timeout=900", "--max-time=3600")},
		DefServicio{Clave: "programador", Nombre: "Tareas programadas",
			Comando: cmdEn(inst, nil, p.Exe("php"), "artisan", "schedule:work")},
	)
	if p.Prod {
		return defs
	}
	defs = append(defs,
		DefServicio{Clave: "correo", Nombre: "Correos de prueba (Mailpit)", Puerto: 8025, Opcional: true,
			Comando: cmdEn(p.Ruta("datos"), nil, p.Exe("mailpit"), "--listen", "127.0.0.1:8025", "--smtp", "127.0.0.1:1025", "--database", p.Ruta("datos", "mailpit.db"))},
		DefServicio{Clave: "vite", Nombre: "Servidor de desarrollo (Vite)", Puerto: 5173, Opcional: true,
			Comando: cmdEn(inst, nil, p.Exe("node"), filepath.Join(inst, "node_modules", "vite", "bin", "vite.js")),
			// Si Vite muere a la fuerza deja public/hot y la app apunta a un servidor
			// que no existe (pantalla en blanco): se borra al detenerlo.
			AlParar: func() { _ = os.Remove(filepath.Join(inst, "public", "hot")) }},
	)
	return defs
}

// Caddyfile: el sitio de Flowless en 127.0.0.1, PHP repartido entre los procesos.
func (p *Pila) Caddyfile(puertoWeb int) error {
	var ups []string
	for i := 1; i <= poolPHP; i++ {
		ups = append(ups, fmt.Sprintf("127.0.0.1:%d", 9100+i))
	}
	public := filepath.ToSlash(filepath.Join(p.Instancia(), "public"))
	c := fmt.Sprintf(`# Generado por Flowless Install: se reescribe al cambiar el puerto.
{
	admin off
	auto_https off
	log {
		output file %q
	}
}

http://localhost:%d, http://127.0.0.1:%d {
	bind 127.0.0.1
	root * %q
	encode zstd gzip
	request_body {
		max_size 260MB
	}
	php_fastcgi %s {
		read_timeout 300s
		write_timeout 300s
		lb_policy least_conn
		lb_try_duration 10s
	}
	file_server
}
`, filepath.ToSlash(p.Ruta("logs", "web.log")), puertoWeb, puertoWeb, public, strings.Join(ups, " "))
	return os.WriteFile(p.Ruta("config", "Caddyfile"), []byte(c), 0o644)
}

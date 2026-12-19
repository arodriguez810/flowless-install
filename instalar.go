package main

import (
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Perfil es QUÉ se instala: los cuatro de la spec §5. Los de producción llegan
// en la fase 5/7; mientras tanto se listan (para que se vea a dónde va esto)
// pero no se pueden elegir.
type Perfil struct {
	Clave       string   `json:"clave"`
	Nombre      string   `json:"nombre"`
	Descripcion string   `json:"descripcion"`
	Sistemas    []string `json:"sistemas"`
	Token       string   `json:"token"` // dev | prod: qué token lo admite
	Disponible  bool     `json:"disponible"`
	Nota        string   `json:"nota"`
}

var Perfiles = []Perfil{
	{"dev-windows", "PC de desarrollo · Windows", "Todo nativo de Windows: PHP, PostgreSQL, Node y un servidor web propios en una carpeta. Sin WSL, sin Docker.", []string{"windows"}, "dev", true, ""},
	{"dev-docker", "PC de desarrollo · Linux o Mac", "Con Docker: los mismos contenedores que usa el equipo.", []string{"linux", "darwin"}, "dev", true, ""},
	{"prod-windows", "Servidor de producción · Windows", "IIS, PHP, PostgreSQL y las tareas como servicios de Windows.", []string{"windows"}, "prod", false, "Llega en la próxima versión del instalador."},
	{"prod-linux", "Servidor de producción · Linux", "nginx, PHP-FPM, PostgreSQL y systemd.", []string{"linux"}, "prod", false, "Llega en la próxima versión del instalador."},
}

func perfilPorClave(c string) (Perfil, bool) {
	for _, p := range Perfiles {
		if p.Clave == c {
			return p, true
		}
	}
	return Perfil{}, false
}

// PerfilesPara: los que se pueden elegir en este equipo con ese token.
func PerfilesPara(perfilToken string) []map[string]any {
	var out []map[string]any
	for _, p := range Perfiles {
		motivo := ""
		switch {
		case !contiene(p.Sistemas, runtime.GOOS):
			motivo = "No es para este sistema."
		case perfilToken != "" && perfilToken != "any" && perfilToken != p.Token:
			motivo = "El token que te dieron es para " + map[string]string{"dev": "desarrollo", "prod": "producción"}[perfilToken] + "."
		case !p.Disponible:
			motivo = p.Nota
		}
		out = append(out, map[string]any{"perfil": p, "elegible": motivo == "", "motivo": motivo})
	}
	return out
}

func baseSugerida() string {
	if runtime.GOOS == "windows" {
		if d := os.Getenv("SystemDrive"); d != "" {
			return d + `\Flowless`
		}
		return `C:\Flowless`
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, "Flowless")
}

func primerLibre(desde, hasta int) int {
	for p := desde; p <= hasta; p++ {
		if puertoLibre(p) {
			return p
		}
	}
	return desde
}

// ── Pasos ───────────────────────────────────────────────────────────────────

type pasoInst struct {
	clave, titulo string
	tolerante     bool
	fn            func(t *Tarea) error
}

func (a *App) pasosDe(perfil string) []pasoInst {
	switch perfil {
	case "dev-windows":
		p := a.pila()
		inst := p.Instancia()
		env := append(os.Environ(), p.Entorno()...)
		art := func(timeout time.Duration, args ...string) func(t *Tarea) error {
			return func(t *Tarea) error {
				n, as := p.Artisan(args...)
				return t.Correr(inst, env, nil, timeout, nil, n, as...)
			}
		}
		return []pasoInst{
			{"pila", "Herramientas (PHP, PostgreSQL, Node, servidor web)", false, p.Herramientas},
			{"codigo", "Código de Flowless", false, func(t *Tarea) error { return a.obtenerCodigo(t, inst) }},
			{"base", "Base de datos", false, a.iniciarBase},
			{"env", "Configuración (.env)", false, func(t *Tarea) error { return a.escribirEnv(t, inst, "nativo") }},
			{"composer", "Dependencias de PHP (composer install)", false, func(t *Tarea) error {
				n, as := p.Composer("install", "--no-interaction", "--prefer-dist", "--optimize-autoloader", "--no-progress")
				return t.Correr(inst, env, nil, 40*time.Minute, nil, n, as...)
			}},
			{"npm", "Dependencias de la interfaz (npm)", false, func(t *Tarea) error {
				verbo := "install"
				if _, err := os.Stat(filepath.Join(inst, "package-lock.json")); err == nil {
					verbo = "ci"
				}
				n, as := p.npmCli(verbo, "--no-audit", "--no-fund")
				return t.Correr(inst, env, nil, 60*time.Minute, nil, n, as...)
			}},
			{"migrar", "Tablas de la base (migraciones)", false, art(40*time.Minute, "migrate", "--force")},
			{"sembrar", "Datos iniciales (menús, permisos, módulos)", false, art(40*time.Minute, "db:seed", "--force")},
			{"enlace", "Enlace de archivos públicos", true, art(2*time.Minute, "storage:link")},
			{"compilar", "Interfaz compilada (sin servidor de desarrollo)", false, func(t *Tarea) error {
				if a.Estado.Copia().Opciones["vite"] {
					t.Linea("Se usa el servidor de desarrollo (Vite): no hace falta compilar ahora.")
					return nil
				}
				n, as := p.npmCli("run", "build")
				return t.Correr(inst, env, nil, 60*time.Minute, nil, n, as...)
			}},
			{"admin", "Administrador", false, func(t *Tarea) error {
				n, as := p.Artisan("flowless:crear-admin", "--name="+a.Estado.Copia().AdminNombre, "--email="+a.Estado.Copia().AdminCorreo, "--hash-stdin")
				h := a.Estado.Secretos().Hash
				return t.Correr(inst, env, strings.NewReader(h+"\n"), 2*time.Minute, []string{h}, n, as...)
			}},
			{"servicios", "Servicios (web, cola, tareas) y arranque con Windows", false, a.encenderServicios},
			{"aviso", "Avisar al Flowless de origen", true, a.avisarOrigen},
		}
	case "dev-docker":
		inst := a.Estado.Copia().Carpeta
		var ps []pasoInst
		ps = append(ps,
			pasoInst{"docker", "Docker disponible", false, func(t *Tarea) error {
				if err := t.Correr(inst, nil, nil, 30*time.Second, nil, "docker", "info", "--format", "{{.ServerVersion}}"); err != nil {
					return fmt.Errorf("Docker no responde: instálalo (o ábrelo) y vuelve a intentar")
				}
				return nil
			}},
			pasoInst{"codigo", "Código de Flowless", false, func(t *Tarea) error { return a.obtenerCodigo(t, inst) }},
			pasoInst{"env", "Configuración (.env)", false, func(t *Tarea) error { return a.escribirEnv(t, inst, "docker") }},
		)
		for _, lp := range pasosLevantar("docker") {
			lp := lp
			ps = append(ps, pasoInst{lp.clave, lp.titulo, lp.tolerante, func(t *Tarea) error {
				if lp.opcional != "" && !a.Estado.Copia().Opciones[lp.opcional] {
					return nil
				}
				switch lp.clave {
				case "base":
					return esperarBaseDocker(t, inst, lp.timeout)
				case "permisos":
					return t.Correr(inst, nil, nil, lp.timeout, nil, "sh", "-c", "chmod -R a+rwX database/modseeders storage bootstrap/cache 2>/dev/null || true")
				}
				n, as := lp.cmd(inst)
				return t.Correr(inst, nil, nil, lp.timeout, nil, n, as...)
			}})
		}
		ps = append(ps,
			pasoInst{"admin", "Administrador", false, func(t *Tarea) error {
				d := a.Estado.Copia()
				h := a.Estado.Secretos().Hash
				return t.Correr(inst, nil, strings.NewReader(h+"\n"), 2*time.Minute, []string{h}, "docker", "compose", "exec", "-T", "app",
					"php", "artisan", "flowless:crear-admin", "--name="+d.AdminNombre, "--email="+d.AdminCorreo, "--hash-stdin")
			}},
			pasoInst{"arranque", "Acceso al panel", true, func(t *Tarea) error {
				exe, _ := os.Executable()
				return accesoEscritorio(exe)
			}},
			pasoInst{"aviso", "Avisar al Flowless de origen", true, a.avisarOrigen},
		)
		return ps
	}
	return nil
}

// Instalar corre los pasos que falten (los hechos se saltan: se puede reanudar).
func (a *App) Instalar(t *Tarea) error {
	d := a.Estado.Copia()
	pasos := a.pasosDe(d.Perfil)
	if len(pasos) == 0 {
		return fmt.Errorf("elige qué instalar primero")
	}
	for _, p := range pasos {
		if a.Estado.Copia().Hechos[p.clave] {
			t.Linea("✓ %s (ya hecho)", p.titulo)
			continue
		}
		t.Fase(p.titulo)
		if err := p.fn(t); err != nil {
			if p.tolerante {
				t.Linea("⚠ %s no salió (%v): se sigue; se puede repetir desde el panel.", p.titulo, err)
			} else {
				return fmt.Errorf("%s: %w", p.titulo, err)
			}
		}
		clave := p.clave
		a.Estado.Cambiar(func(s *Estado) { s.Hechos[clave] = true })
	}
	a.Estado.Cambiar(func(s *Estado) { s.Instalado = true; s.Paso = "listo" })
	t.Linea("Flowless quedó instalado: %s", a.Estado.Copia().URL)
	return nil
}

func (a *App) pila() *Pila {
	return &Pila{Base: a.Estado.Copia().Base, M: a.Manifiesto}
}

// obtenerCodigo: el .zip que el origen marcó «para instalar» o, si no hay, el repositorio.
func (a *App) obtenerCodigo(t *Tarea, destino string) error {
	if _, err := os.Stat(filepath.Join(destino, "composer.json")); err == nil {
		t.Linea("La carpeta ya tiene el código de Flowless: se usa ese.")
		return nil
	}
	d := a.Estado.Copia()
	if d.Codigo.Disponible {
		o, err := a.origen()
		if err != nil {
			return err
		}
		zip := filepath.Join(d.Base, "descargas", "instancia-"+d.Codigo.Sha256[:12]+".zip")
		t.Linea("Descargando «%s» desde %s (%s).", d.Codigo.Nombre, d.OrigenNombre, tamano(d.Codigo.Peso))
		c := &Canje{}
		c.Codigo.Disponible, c.Codigo.URL, c.Codigo.Sha256 = true, d.Codigo.URL, d.Codigo.Sha256
		if err := o.DescargarCodigo(t, c, zip); err != nil {
			return err
		}
		raiz, err := raizDelCodigo(zip)
		if err != nil {
			return err
		}
		t.Linea("Descomprimiendo el código…")
		_ = os.RemoveAll(destino + ".parte")
		if err := Descomprimir(zip, destino+".parte", raiz); err != nil {
			return err
		}
		if err := os.RemoveAll(destino); err != nil {
			return fmt.Errorf("no pude limpiar %s: %w", destino, err)
		}
		return os.Rename(destino+".parte", destino)
	}
	if d.Codigo.Repo == "" {
		return fmt.Errorf("no hay código que instalar: pide en el Flowless de origen que marquen una exportación «para instalar», o indica un repositorio")
	}
	if d.Perfil == "dev-windows" {
		p := a.pila()
		gitExe = p.Exe("git")
		envGit = func() []string { return append(os.Environ(), p.Entorno()...) }
	}
	return Clonar(t, d.Codigo.Repo, d.Codigo.Rama, destino, a.repoToken)
}

// iniciarBase: initdb (la primera vez), arrancar PostgreSQL y crear la base.
func (a *App) iniciarBase(t *Tarea) error {
	p := a.pila()
	datos := p.Ruta("datos", "postgres")
	sec := a.Estado.Secretos()
	if sec.DBClave == "" {
		sec.DBClave = texto(24)
		a.Estado.Cambiar(func(s *Estado) { s.sec.DBClave = sec.DBClave })
	}
	env := append(os.Environ(), p.Entorno()...)
	if _, err := os.Stat(filepath.Join(datos, "PG_VERSION")); err != nil {
		t.Linea("Creando la base de datos en %s…", datos)
		_ = os.RemoveAll(datos)
		pw := p.Ruta("descargas", ".pg-"+aleatorio(4))
		if err := os.WriteFile(pw, []byte(sec.DBClave+"\n"), 0o600); err != nil {
			return err
		}
		err := t.Correr(p.Ruta("datos"), env, nil, 5*time.Minute, []string{sec.DBClave}, p.pgBin("initdb"),
			"-D", datos, "-U", "flowless", "-A", "scram-sha-256", "--pwfile="+pw, "-E", "UTF8", "--locale=C", "--no-instructions")
		_ = os.Remove(pw)
		if err != nil {
			return err
		}
	}
	sup := a.supervisor()
	_ = sup.Iniciar("postgres")
	d := a.Estado.Copia()
	if !esperarPuerto(d.PuertoDB, 90*time.Second) {
		return fmt.Errorf("PostgreSQL no arrancó (detalle en %s)", p.Ruta("logs", "postgres-servidor.log"))
	}
	pgEnv := append(env, "PGPASSWORD="+sec.DBClave)
	existe := t.Correr(p.Ruta("datos"), pgEnv, nil, 30*time.Second, nil, p.pgBin("psql"),
		"-h", "127.0.0.1", "-p", fmt.Sprint(d.PuertoDB), "-U", "flowless", "-d", "flowless", "-tAc", "select 1")
	if existe == nil {
		t.Linea("La base «flowless» ya existe.")
		return nil
	}
	return t.Correr(p.Ruta("datos"), pgEnv, nil, time.Minute, nil, p.pgBin("createdb"),
		"-h", "127.0.0.1", "-p", fmt.Sprint(d.PuertoDB), "-U", "flowless", "-E", "UTF8", "flowless")
}

func (a *App) escribirEnv(t *Tarea, dir, modo string) error {
	d := a.Estado.Copia()
	if _, err := os.Stat(filepath.Join(dir, ".env")); err == nil {
		t.Linea("Ya hay un .env en la instancia: se conserva.")
		return nil
	}
	c := Config{Modo: modo, Puerto: d.PuertoWeb, URL: d.URL, Autor: "default"}
	if modo == "nativo" {
		c.DBHost, c.DBPuerto, c.DBNombre, c.DBUsuario, c.DBClave = "127.0.0.1", d.PuertoDB, "flowless", "flowless", a.Estado.Secretos().DBClave
		c.Extra = map[string]string{
			"APP_ENV": "local", "APP_DEBUG": "true",
			"MAIL_MAILER": "smtp", "MAIL_HOST": "127.0.0.1", "MAIL_PORT": "1025",
			"REDIS_CLIENT": "phpredis", "BROADCAST_CONNECTION": "log",
		}
	}
	if _, err := EscribirEnv(dir, c); err != nil {
		return err
	}
	t.Linea(".env listo (llaves nuevas, base %s:%d).", c.DBHost, c.DBPuerto)
	return nil
}

func (a *App) encenderServicios(t *Tarea) error {
	p := a.pila()
	d := a.Estado.Copia()
	if err := p.Caddyfile(d.PuertoWeb); err != nil {
		return err
	}
	sup := a.supervisor()
	excepto := map[string]bool{}
	if !d.Opciones["vite"] {
		excepto["vite"] = true
	}
	sup.IniciarTodo(excepto)
	if !esperarPuerto(d.PuertoWeb, 60*time.Second) {
		return fmt.Errorf("el servidor web no respondió en el puerto %d (detalle en %s)", d.PuertoWeb, p.Ruta("logs", "web.log"))
	}
	exe, _ := os.Executable()
	if d.Opciones["arranque"] {
		if err := ponerArranque(exe, true); err != nil {
			t.Linea("⚠ %v", err)
		} else {
			t.Linea("Arranca solo al entrar a Windows.")
		}
	}
	if d.Opciones["acceso"] {
		if err := accesoEscritorio(exe); err != nil {
			t.Linea("⚠ %v", err)
		} else {
			t.Linea("Acceso «Flowless Dev» en el escritorio.")
		}
	}
	return nil
}

func (a *App) avisarOrigen(t *Tarea) error {
	o, err := a.origen()
	if err != nil {
		return err
	}
	d := a.Estado.Copia()
	return o.Instalado(d.Perfil, d.URL, nombreEquipo())
}

func (a *App) origen() (*Origen, error) {
	d := a.Estado.Copia()
	o, err := NuevoOrigen(d.Origen)
	if err != nil {
		return nil, err
	}
	o.Sesion = a.Estado.Secretos().Sesion
	if o.Sesion == "" {
		return nil, fmt.Errorf("la sesión con el Flowless de origen se perdió: pide un token nuevo")
	}
	return o, nil
}

func esperarBaseDocker(t *Tarea, dir string, timeout time.Duration) error {
	usuario, base := def(leerEnv(dir, "DB_USERNAME"), "app_user"), def(leerEnv(dir, "DB_DATABASE"), "app_db")
	limite := time.Now().Add(timeout)
	for time.Now().Before(limite) {
		if err := t.Correr(dir, nil, nil, 20*time.Second, nil, "docker", "compose", "exec", "-T", "postgres", "pg_isready", "-U", usuario, "-d", base); err == nil {
			return nil
		}
		time.Sleep(3 * time.Second)
	}
	return fmt.Errorf("PostgreSQL no respondió en %s", timeout)
}

// prepararPerfil fija carpeta y puertos la primera vez que se elige un perfil.
func (a *App) prepararPerfil(perfil, base string) error {
	pf, ok := perfilPorClave(perfil)
	if !ok || !pf.Disponible || !contiene(pf.Sistemas, runtime.GOOS) {
		return fmt.Errorf("ese perfil no se puede instalar en este equipo")
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = baseSugerida()
	}
	base, _ = filepath.Abs(base)
	if strings.ContainsAny(base, "&%!^") {
		return fmt.Errorf("la carpeta no puede tener & %% ! ni ^ (rompen los comandos de Windows)")
	}
	if err := os.MkdirAll(base, 0o755); err != nil {
		return fmt.Errorf("no pude crear %s: %w", base, err)
	}
	a.Estado.Cambiar(func(s *Estado) {
		if s.Perfil != perfil || s.Base != base {
			s.Hechos = map[string]bool{}
		}
		s.Perfil, s.Base = perfil, base
		s.Carpeta = filepath.Join(base, "instancia")
		if s.PuertoWeb == 0 {
			s.PuertoWeb = primerLibre(8080, 8099)
		}
		if s.PuertoDB == 0 {
			s.PuertoDB = primerLibre(5432, 5450)
		}
		s.URL = (&url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", s.PuertoWeb)}).String()
		s.Paso = "instalar"
	})
	a.sup = nil // los servicios dependen de la carpeta y los puertos
	return nil
}

func contiene(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

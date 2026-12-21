package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// Perfil es QUÉ se instala: los cuatro de la spec §8.3 (dos de desarrollo, dos
// de producción). «Disponible» permite listar uno que todavía no se puede elegir.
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
	{"prod-windows", "Servidor de producción · Windows", "Windows Server 2016 o más nuevo: PHP, PostgreSQL (servicio de Windows) y un servidor web con HTTPS automático; arranca solo al encender el servidor. Pide permisos de administrador.", []string{"windows"}, "prod", true, ""},
	{"prod-linux", "Servidor de producción · Linux", "Ubuntu 22.04/24.04 o Debian 12: nginx, PHP 8.3, PostgreSQL 16, Redis y systemd; HTTPS con Let's Encrypt si tienes dominio. Pide root (sudo).", []string{"linux"}, "prod", true, ""},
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
	return baseSugeridaPara("")
}

func baseSugeridaPara(perfil string) string {
	if perfil == "prod-linux" {
		return "/opt/flowless"
	}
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
		ps := []pasoInst{
			{"pila", "Herramientas (PHP, PostgreSQL, Node, servidor web)", false, p.Herramientas},
			{"codigo", "Código de Flowless", false, func(t *Tarea) error { return a.obtenerCodigo(t, inst) }},
			{"base", "Base de datos", false, a.iniciarBase},
			{"env", "Configuración (.env)", false, func(t *Tarea) error { return a.escribirEnv(t, inst, "nativo") }},
		}
		ps = append(ps, a.pasosDeLaApp(false)...)
		return append(ps, []pasoInst{
			{"servicios", "Servicios (web, cola, tareas) y arranque con Windows", false, a.encenderServicios},
			{"aviso", "Avisar al Flowless de origen", true, a.avisarOrigen},
		}...)
	case "prod-windows":
		return a.pasosProdWindows()
	case "prod-linux":
		return a.pasosProdLinux()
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
func (a *App) Instalar(t *Tarea) error { return a.instalar(t, true) }

// instalar: si un paso falla porque falta algo que otro paso ya había puesto (alguien borró
// la carpeta), se rehace eso y se sigue solo, una vez, sin esperar a que la persona reintente.
func (a *App) instalar(t *Tarea, puedeRehacer bool) error {
	d := a.Estado.Copia()
	pasos := a.pasosDe(d.Perfil)
	if len(pasos) == 0 {
		return fmt.Errorf("elige qué instalar primero")
	}
	a.Estado.Cambiar(func(s *Estado) { s.UltimoError = nil })
	// Lo hecho se comprueba en disco, no en el avance guardado: si alguien borró la carpeta
	// de herramientas, el código o la base, ese paso (y los que dependen de él) se rehacen.
	t.Fase("Comprobando lo que ya está instalado")
	if d.Base != "" {
		if err := os.MkdirAll(d.Base, 0o755); err != nil {
			return fmt.Errorf("no pude crear la carpeta %s: %w", d.Base, err)
		}
	}
	if motivos := a.revisarHechos(); len(motivos) > 0 {
		for _, m := range motivos {
			t.Linea("↻ %s", m)
		}
	} else {
		t.Linea("Todo lo hecho sigue en su sitio.")
	}
	a.Estado.Cambiar(func(s *Estado) { s.Revisado = nil })
	for _, p := range pasos {
		if a.Estado.Copia().Hechos[p.clave] {
			t.Linea("✓ %s (ya hecho)", p.titulo)
			continue
		}
		if t.Contexto().Err() != nil {
			return ErrDetenida
		}
		t.Fase(p.titulo)
		if err := p.fn(t); err != nil {
			if t.Contexto().Err() != nil || errors.Is(err, ErrDetenida) {
				return ErrDetenida
			}
			if p.tolerante {
				t.Linea("⚠ %s no salió (%v): se sigue; se puede repetir desde el panel.", p.titulo, err)
			} else {
				// Si el fallo fue porque falta algo que un paso anterior había puesto, ese
				// paso se desmarca ya: el próximo «Reintentar» lo rehace.
				if m := a.revisarHechos(); len(m) > 0 {
					for _, x := range m {
						t.Linea("↻ %s", x)
					}
					if puedeRehacer {
						t.Linea("Vuelvo a poner lo que falta y sigo…")
						return a.instalar(t, false)
					}
				}
				a.anotarError(t, p, err)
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

// anotarError guarda el último fallo en el avance: al volver a abrir el programa se sigue
// viendo qué pasó (y qué hacer), aunque la tarea ya no exista en memoria.
func (a *App) anotarError(t *Tarea, p pasoInst, err error) {
	ue := &UltimoError{Paso: p.clave, Titulo: p.titulo, Mensaje: err.Error(), Fecha: time.Now().Format(time.RFC3339), Registro: t.Archivo()}
	var ac interface{ AccionSugerida() string }
	if errors.As(err, &ac) {
		ue.Accion = ac.AccionSugerida()
	}
	var eo *ErrOrigen
	if errors.As(err, &eo) {
		ue.Tecnico = fmt.Sprintf("respuesta %d · %s", eo.Status, def(eo.Codigo, "sin código"))
	}
	a.Estado.Cambiar(func(s *Estado) { s.UltimoError = ue })
}

func (a *App) pila() *Pila {
	d := a.Estado.Copia()
	return &Pila{Base: d.Base, M: a.Manifiesto, Prod: esProd(d.Perfil)}
}

// obtenerCodigo: siempre del Flowless de origen (la exportación que ofrece o el código
// de su instancia). Si todavía lo está armando, se espera aquí: nadie escribe un repositorio.
func (a *App) obtenerCodigo(t *Tarea, destino string) error {
	if _, err := os.Stat(filepath.Join(destino, "composer.json")); err == nil {
		t.Linea("La carpeta ya tiene el código de Flowless: se usa ese.")
		return nil
	}
	o, err := a.origen()
	if err != nil {
		return err
	}
	d := a.Estado.Copia()
	var zip string
	if d.Codigo.Fuente == "github" {
		// Del repositorio de Flowless Install, cifrado: el origen solo da la llave.
		zip = filepath.Join(d.Base, "descargas", "flowless-codigo.zip")
		if err := codigoDeGitHub(t, o, d.Codigo, zip, 25*time.Minute, 15*time.Second); err != nil {
			return err
		}
	} else {
		if err := esperarCodigo(t, a, o, 15*time.Minute, 5*time.Second); err != nil {
			return err
		}
		d = a.Estado.Copia()
		zip = filepath.Join(d.Base, "descargas", "instancia-"+d.Codigo.Sha256[:12]+".zip")
		t.Linea("Descargando «%s» desde %s (%s).", d.Codigo.Nombre, d.OrigenNombre, tamano(d.Codigo.Peso))
		c := &Canje{Codigo: d.Codigo}
		if err := o.DescargarCodigo(t, c, zip); err != nil {
			return err
		}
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

// esperarCodigo pregunta al origen hasta que el código esté listo (o se acabe el plazo).
func esperarCodigo(t *Tarea, a *App, o *Origen, plazo, cada time.Duration) error {
	fin := time.Now().Add(plazo)
	avisado := false
	for {
		d := a.Estado.Copia()
		if d.Codigo.Disponible && len(d.Codigo.Sha256) >= 12 {
			return nil
		}
		if d.Codigo.Error != "" && !d.Codigo.Preparando {
			return fmt.Errorf("%s no pudo preparar el código (%s). Avisa a quien te dio el token y vuelve a intentarlo", d.OrigenNombre, d.Codigo.Error)
		}
		if !avisado {
			t.Linea("%s está preparando el código para descargar (se hace una vez): espero a que esté listo…", d.OrigenNombre)
			avisado = true
		}
		if time.Now().After(fin) {
			return fmt.Errorf("%s no terminó de preparar el código. Vuelve a intentarlo en unos minutos (o avisa a quien te dio el token)", d.OrigenNombre)
		}
		if err := t.Esperar(cada); err != nil {
			return err
		}
		c, err := o.EstadoCodigo()
		if err != nil {
			var eo *ErrOrigen
			if errors.As(err, &eo) && eo.Status < 500 && eo.Status != 429 {
				return err // sesión vencida u otro motivo que esperar no arregla
			}
			continue // la red o el origen tuvieron un mal momento: se reintenta
		}
		a.Estado.Cambiar(func(s *Estado) { s.Codigo = c })
	}
}

// iniciarBase (PC de desarrollo): initdb, arrancar PostgreSQL con el supervisor y crear la base.
func (a *App) iniciarBase(t *Tarea) error {
	if err := a.datosPostgres(t); err != nil {
		return err
	}
	sup := a.supervisor()
	_ = sup.Iniciar("postgres")
	if !esperarPuerto(a.Estado.Copia().PuertoDB, 90*time.Second) {
		return fmt.Errorf("PostgreSQL no arrancó (detalle en %s)", a.pila().Ruta("logs", "postgres-servidor.log"))
	}
	return a.crearBaseFlowless(t)
}

// datosPostgres: la carpeta de datos (initdb), con el superusuario «flowless» y su clave.
func (a *App) datosPostgres(t *Tarea) error {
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
	return nil
}

// crearBaseFlowless: la base «flowless» en el PostgreSQL de la pila, si falta.
func (a *App) crearBaseFlowless(t *Tarea) error {
	p := a.pila()
	sec := a.Estado.Secretos()
	d := a.Estado.Copia()
	env := append(os.Environ(), p.Entorno()...)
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
		return nil, &ErrAccion{Mensaje: "la sesión con el Flowless de origen se perdió: usa otro token (lo ya hecho se conserva)", Accion: "token"}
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
		if err := t.Esperar(3 * time.Second); err != nil {
			return err
		}
	}
	return fmt.Errorf("PostgreSQL no respondió en %s", timeout)
}

// prepararPerfil fija carpeta, puertos y dirección la primera vez que se elige un perfil.
func (a *App) prepararPerfil(perfil, base, dominio, correoTLS string) error {
	pf, ok := perfilPorClave(perfil)
	if !ok || !pf.Disponible || !contiene(pf.Sistemas, runtime.GOOS) {
		return fmt.Errorf("ese perfil no se puede instalar en este equipo")
	}
	dom, err := validarDominio(dominio)
	if err != nil {
		return err
	}
	base = strings.TrimSpace(base)
	if base == "" {
		base = baseSugeridaPara(perfil)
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
		s.Dominio, s.CorreoTLS = dom, strings.TrimSpace(correoTLS)
		if s.CorreoTLS == "" {
			s.CorreoTLS = s.AdminCorreo
		}
		switch {
		case perfil == "prod-linux":
			s.PuertoWeb, s.PuertoDB = 80, 5432 // nginx y el PostgreSQL del sistema
		case perfil == "prod-windows":
			if s.PuertoWeb == 0 || (dom != "" && s.PuertoWeb != 80) {
				s.PuertoWeb = 80
				if dom == "" && !puertoLibre(80) {
					s.PuertoWeb = primerLibre(8080, 8099)
				}
			}
			if s.PuertoDB == 0 {
				s.PuertoDB = primerLibre(5432, 5450)
			}
		default:
			if s.PuertoWeb == 0 {
				s.PuertoWeb = primerLibre(8080, 8099)
			}
			if s.PuertoDB == 0 {
				s.PuertoDB = primerLibre(5432, 5450)
			}
		}
		if esProd(perfil) {
			s.URL = urlProd(s.Datos)
		} else {
			s.URL = (&url.URL{Scheme: "http", Host: fmt.Sprintf("localhost:%d", s.PuertoWeb)}).String()
		}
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

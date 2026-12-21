package main

import (
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type App struct {
	Estado     *Estado
	Token      string
	Tareas     *Tareas
	Manifiesto *Manifiesto
	Salir      func(detener bool)

	mu    sync.Mutex
	sup   *Supervisor
	tarea string // la instalación en curso
}

// supervisor de la PC de desarrollo Windows (uno por carpeta y puertos).
func (a *App) supervisor() *Supervisor {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.sup == nil {
		d := a.Estado.Copia()
		a.sup = NuevoSupervisor(filepath.Join(d.Base, "logs"), serviciosNativos(a.pila(), d))
	}
	return a.sup
}

func (a *App) nativo() bool { return a.Estado.Copia().Perfil == "dev-windows" }

// servicios: el estado de lo que mantiene Flowless arriba, según cómo se instaló.
func (a *App) servicios() []map[string]any {
	d := a.Estado.Copia()
	switch d.Perfil {
	case "dev-windows":
		return a.supervisor().Estado()
	case "prod-windows":
		return estadoServiciosWindows(a.pila(), d)
	case "prod-linux":
		return estadoServiciosLinux()
	}
	return nil
}

func (a *App) Index(web fs.FS) http.Handler { return http.FileServer(http.FS(web)) }

// Rutas de la API: todas exigen el token de esta sesión (cabecera X-Token), así
// otra página abierta en el navegador no puede mandarle órdenes al instalador.
func (a *App) Rutas(mux *http.ServeMux) {
	h := func(path string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(a.Token)) != 1 {
				http.Error(w, "sin permiso", http.StatusForbidden)
				return
			}
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			res, err := fn(r)
			if err != nil {
				w.WriteHeader(http.StatusUnprocessableEntity)
				out := map[string]any{"error": err.Error()}
				var eo *ErrOrigen
				if errors.As(err, &eo) {
					out["codigo"], out["restantes"] = eo.Codigo, eo.Restantes
				}
				_ = json.NewEncoder(w).Encode(out)
				return
			}
			_ = json.NewEncoder(w).Encode(res)
		})
	}

	h("/api/ping", func(r *http.Request) (any, error) { return map[string]any{"ok": true}, nil })

	h("/api/estado", func(r *http.Request) (any, error) {
		// El avance se contrasta con el disco antes de mostrarlo: un paso cuyos archivos
		// se borraron no sale como hecho.
		a.revisarSiLibre()
		d := a.Estado.Copia()
		var pasos []map[string]any
		for _, p := range a.pasosDe(d.Perfil) {
			pasos = append(pasos, map[string]any{"clave": p.clave, "titulo": p.titulo, "hecho": d.Hechos[p.clave]})
		}
		out := map[string]any{
			"version":       Version,
			"sistema":       sistema(),
			"estado":        d,
			"perfiles":      PerfilesPara(d.PerfilToken),
			"base_sugerida": baseSugerida(),
			"bases":         map[string]string{"prod-linux": baseSugeridaPara("prod-linux"), "otros": baseSugerida()},
			"admin":         esAdministrador(),
			"pasos":         pasos,
			"tarea":         a.tarea,
			"equipo":        DetectarEquipo(def(d.Base, baseSugerida()), nil),
			"tiene_hash":    a.Estado.Secretos().Hash != "",
			"arranque":      tieneArranque(),
		}
		if d.Instalado {
			out["servicios"] = a.servicios()
			// En Windows Server el modo servicio es UNO (la tarea «Flowless»): se
			// inicia, detiene o reinicia entero.
			out["por_servicio"] = d.Perfil != "prod-windows"
		}
		return out, nil
	})

	h("/api/canjear", func(r *http.Request) (any, error) {
		var in struct{ Origen, Token string }
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		o, err := NuevoOrigen(in.Origen)
		if err != nil {
			return nil, err
		}
		c, err := o.Canjear(in.Token, "")
		if err != nil {
			return nil, err
		}
		a.Estado.Cambiar(func(s *Estado) {
			// Otro token del MISMO origen conserva lo hecho; de otro origen, el código es otro.
			if s.Origen != "" && s.Origen != o.Base {
				delete(s.Hechos, "codigo")
				delete(s.Hechos, "env")
			}
			if s.Perfil != "" && !perfilAdmitido(s.Perfil, c.Perfil) {
				s.Perfil, s.Hechos = "", map[string]bool{}
			}
			s.Origen, s.OrigenNombre, s.PerfilToken = o.Base, def(c.Origen.Nombre, o.Base), c.Perfil
			s.AdminNombre, s.AdminCorreo, s.SesionVence = c.Administrador.Nombre, c.Administrador.Correo, c.SesionVence
			s.Codigo = c.Codigo
			s.ClaveOK, s.Paso = false, "clave"
			s.UltimoError = nil
			s.sec.Sesion, s.sec.Hash = c.Sesion, ""
		})
		return a.Estado.Copia(), nil
	})

	h("/api/clave", func(r *http.Request) (any, error) {
		var in struct{ Clave string }
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		o, err := a.origen()
		if err != nil {
			return nil, err
		}
		hash, err := o.VerificarClave(in.Clave)
		if err != nil {
			return nil, err
		}
		a.Estado.Cambiar(func(s *Estado) { s.sec.Hash, s.ClaveOK, s.Paso = hash, true, "perfil" })
		return map[string]any{"ok": true}, nil
	})

	h("/api/perfil", func(r *http.Request) (any, error) {
		var in struct {
			Perfil, Base       string
			Dominio, CorreoTLS string
			Opciones           map[string]bool
		}
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		if !a.Estado.Copia().ClaveOK {
			return nil, errorf("primero comprueba la contraseña del administrador")
		}
		if err := a.prepararPerfil(in.Perfil, in.Base, in.Dominio, in.CorreoTLS); err != nil {
			return nil, err
		}
		a.Estado.Cambiar(func(s *Estado) {
			for k, v := range in.Opciones {
				s.Opciones[k] = v
			}
		})
		return a.Estado.Copia(), nil
	})

	h("/api/instalar", func(r *http.Request) (any, error) {
		var in struct{ Repetir string }
		_ = leer(r, &in)
		if t := a.Tareas.Buscar(a.tarea); t != nil && t.Vista(0)["estado"] == "corriendo" {
			return t.Vista(0), nil
		}
		if a.Estado.Secretos().Hash == "" {
			return nil, errorf("falta comprobar la contraseña del administrador")
		}
		if in.Repetir != "" {
			a.Estado.Cambiar(func(s *Estado) { delete(s.Hechos, in.Repetir) })
		}
		t := a.Tareas.Lanzar("Instalar Flowless", a.Instalar)
		a.tarea = t.ID
		return t.Vista(0), nil
	})

	// ── Salir de un atasco ────────────────────────────────────────────────

	h("/api/detener", func(r *http.Request) (any, error) {
		a.detenerTarea(20 * time.Second)
		return map[string]any{"ok": true}, nil
	})

	// Usar otro token: olvida la sesión con el origen, conserva lo hecho.
	h("/api/otro-token", func(r *http.Request) (any, error) {
		a.detenerTarea(20 * time.Second)
		a.Estado.OtroToken()
		return a.Estado.Copia(), nil
	})

	// Repetir un paso (y los que le siguen); con limpiar, desde el principio (se borra lo que dejó).
	h("/api/repetir", func(r *http.Request) (any, error) {
		var in struct {
			Paso    string
			Limpiar bool
		}
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		a.detenerTarea(20 * time.Second)
		d := a.Estado.Copia()
		pasos := a.pasosDe(d.Perfil)
		i := -1
		for n, p := range pasos {
			if p.clave == in.Paso {
				i = n
			}
		}
		if i < 0 {
			return nil, errorf("ese paso no existe en esta instalación")
		}
		a.Estado.Cambiar(func(s *Estado) {
			for _, p := range pasos[i:] {
				delete(s.Hechos, p.clave)
			}
			s.Instalado, s.UltimoError = false, nil
		})
		if !in.Limpiar {
			return a.Estado.Copia(), nil
		}
		paso := in.Paso
		t := a.Tareas.Lanzar("Preparar para repetir", func(t *Tarea) error { return a.limpiarPaso(t, paso) })
		return t.Vista(0), nil
	})

	h("/api/diagnostico", func(r *http.Request) (any, error) {
		return map[string]any{"pruebas": a.Diagnostico()}, nil
	})

	h("/api/sesion", func(r *http.Request) (any, error) { return a.ComprobarSesion(), nil })

	h("/api/tarea", func(r *http.Request) (any, error) {
		t := a.Tareas.Buscar(r.URL.Query().Get("id"))
		if t == nil {
			return nil, errorf("tarea desconocida")
		}
		desde, _ := strconv.Atoi(r.URL.Query().Get("desde"))
		return t.Vista(desde), nil
	})

	// ── Panel (después de instalar) ────────────────────────────────────────

	h("/api/servicio", func(r *http.Request) (any, error) {
		var in struct{ Clave, Accion string }
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		switch a.Estado.Copia().Perfil {
		case "dev-docker":
			return a.docker(in.Accion)
		case "prod-windows":
			return a.servicios(), tareaWindowsAccion(in.Accion)
		case "prod-linux":
			return a.servicios(), accionLinux(in.Clave, in.Accion)
		}
		sup := a.supervisor()
		if in.Clave == "" || in.Clave == "todos" {
			switch in.Accion {
			case "detener":
				sup.DetenerTodo()
			case "reiniciar":
				sup.DetenerTodo()
				sup.IniciarTodo(a.excepto())
			default:
				sup.IniciarTodo(a.excepto())
			}
			return sup.Estado(), nil
		}
		switch in.Accion {
		case "detener":
			sup.Detener(in.Clave)
		case "reiniciar":
			sup.Detener(in.Clave)
			return sup.Estado(), sup.Iniciar(in.Clave)
		default:
			if in.Clave == "vite" {
				a.Estado.Cambiar(func(s *Estado) { s.Opciones["vite"] = true })
			}
			return sup.Estado(), sup.Iniciar(in.Clave)
		}
		if in.Clave == "vite" {
			a.Estado.Cambiar(func(s *Estado) { s.Opciones["vite"] = false })
		}
		return sup.Estado(), nil
	})

	h("/api/log", func(r *http.Request) (any, error) {
		clave := r.URL.Query().Get("clave")
		switch d := a.Estado.Copia(); d.Perfil {
		case "dev-docker":
			return nil, errorf("en Docker los registros se ven con «docker compose logs»")
		case "prod-linux":
			return logLinux(clave, 300), nil
		default:
			// Windows (PC o servidor): el registro de cada servicio está en <base>\logs.
			return (&Supervisor{logs: filepath.Join(d.Base, "logs")}).Log(clave, 300), nil
		}
	})

	// CI/CD de la mano: el token de GitHub solo vive en esta petición y en la tarea.
	h("/api/cicd", func(r *http.Request) (any, error) {
		var in PedidoCICD
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		if strings.TrimSpace(in.Token) == "" || strings.TrimSpace(in.Repo) == "" {
			return nil, errorf("faltan el token de GitHub y el repositorio")
		}
		t := a.Tareas.Lanzar("Configurar CI/CD", func(t *Tarea) error { return a.ConfigurarCICD(t, in) })
		return t.Vista(0), nil
	})

	// Reabre el programa como administrador (servidor Windows). Suelta el candado
	// antes, para que la copia elevada no se crea «la segunda».
	h("/api/elevar", func(r *http.Request) (any, error) {
		if esAdministrador() {
			return map[string]any{"ok": true, "ya": true}, nil
		}
		_ = os.Remove(archivoCandado())
		if err := elevar(); err != nil {
			return nil, err
		}
		// Sin Salir(): borraría el candado que ya es de la copia elevada.
		go func() { time.Sleep(500 * time.Millisecond); os.Exit(0) }()
		return map[string]any{"ok": true}, nil
	})

	h("/api/mantenimiento", func(r *http.Request) (any, error) {
		var in struct{ Accion string }
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		titulos := map[string]string{"migrar": "Migraciones pendientes", "compilar": "Compilar la interfaz", "limpiar": "Limpiar cachés", "dependencias": "Actualizar dependencias"}
		if titulos[in.Accion] == "" {
			return nil, errorf("acción desconocida")
		}
		t := a.Tareas.Lanzar(titulos[in.Accion], func(t *Tarea) error { return a.mantenimiento(t, in.Accion) })
		return t.Vista(0), nil
	})

	h("/api/opciones", func(r *http.Request) (any, error) {
		var in struct{ Arranque *bool }
		if err := leer(r, &in); err != nil {
			return nil, err
		}
		if in.Arranque != nil {
			exe, _ := os.Executable()
			if err := ponerArranque(exe, *in.Arranque); err != nil {
				return nil, err
			}
			on := *in.Arranque
			a.Estado.Cambiar(func(s *Estado) { s.Opciones["arranque"] = on })
		}
		return map[string]any{"arranque": tieneArranque()}, nil
	})

	h("/api/abrir", func(r *http.Request) (any, error) {
		var in struct{ Que string }
		_ = leer(r, &in)
		d := a.Estado.Copia()
		switch in.Que {
		case "correos":
			return map[string]any{"ok": true}, AbrirEnNavegador("http://127.0.0.1:8025")
		case "carpeta":
			return map[string]any{"ok": true}, AbrirCarpeta(def(d.Carpeta, d.Base))
		case "logs":
			return map[string]any{"ok": true}, AbrirCarpeta(filepath.Join(d.Base, "logs"))
		case "registros":
			_ = os.MkdirAll(carpetaRegistros(), 0o700)
			return map[string]any{"ok": true}, AbrirCarpeta(carpetaRegistros())
		case "avance":
			return map[string]any{"ok": true}, AbrirCarpeta(carpetaEstado())
		}
		if d.URL == "" {
			return nil, errorf("todavía no hay dirección de la instancia")
		}
		return map[string]any{"ok": true}, AbrirEnNavegador(d.URL)
	})

	// Empezar de cero: olvida el avance; con «borrar», además quita lo elegido de la carpeta.
	h("/api/olvidar", func(r *http.Request) (any, error) {
		var in struct{ Borrar []string }
		_ = leer(r, &in)
		a.detenerTarea(20 * time.Second)
		if len(in.Borrar) == 0 {
			if a.nativo() && a.sup != nil {
				a.sup.DetenerTodo()
			}
			a.Estado.Olvidar()
			a.sup = nil
			return a.Estado.Copia(), nil
		}
		borrar := in.Borrar
		t := a.Tareas.Lanzar("Empezar de cero", func(t *Tarea) error {
			if err := a.Borrar(t, borrar); err != nil {
				return err
			}
			a.Estado.Olvidar()
			a.sup = nil
			return nil
		})
		return t.Vista(0), nil
	})

	// Qué se puede borrar al empezar de cero (según lo que se está instalando).
	h("/api/borrables", func(r *http.Request) (any, error) {
		d := a.Estado.Copia()
		var out []string
		for _, k := range []string{"codigo", "base", "herramientas"} {
			if borrables[d.Perfil][k] != nil {
				out = append(out, k)
			}
		}
		return map[string]any{"opciones": out, "bloqueado": d.Instalado && esProd(d.Perfil), "base": d.Base}, nil
	})

	h("/api/salir", func(r *http.Request) (any, error) {
		var in struct{ Detener bool }
		_ = leer(r, &in)
		go func() { time.Sleep(300 * time.Millisecond); a.Salir(in.Detener) }()
		return map[string]any{"ok": true}, nil
	})
}

func (a *App) excepto() map[string]bool {
	if a.Estado.Copia().Opciones["vite"] {
		return nil
	}
	return map[string]bool{"vite": true}
}

// docker: el panel del perfil Docker (los contenedores tienen restart: always).
func (a *App) docker(accion string) (any, error) {
	dir := a.Estado.Copia().Carpeta
	args := map[string][]string{"detener": {"compose", "stop"}, "reiniciar": {"compose", "restart"}}[accion]
	if args == nil {
		args = []string{"compose", "up", "-d"}
	}
	t := a.Tareas.Lanzar("Docker: "+def(accion, "iniciar"), func(t *Tarea) error {
		return t.Correr(dir, nil, nil, 10*time.Minute, nil, "docker", args...)
	})
	return t.Vista(0), nil
}

func (a *App) mantenimiento(t *Tarea, accion string) error {
	d := a.Estado.Copia()
	if d.Perfil == "dev-docker" {
		cmds := map[string][]string{
			"migrar":       {"php", "artisan", "migrate", "--force"},
			"compilar":     {"npm", "run", "build"},
			"limpiar":      {"php", "artisan", "optimize:clear"},
			"dependencias": {"sh", "-c", "composer install --no-interaction && npm install"},
		}[accion]
		return t.Correr(d.Carpeta, nil, nil, time.Hour, nil, "docker", append([]string{"compose", "exec", "-T", "app"}, cmds...)...)
	}
	p := a.pila()
	e := a.ejecutor()
	prod := esProd(d.Perfil)
	run := func(n string, as []string) error { return e.correr(t, time.Hour, nil, nil, n, as...) }
	var err error
	switch accion {
	case "migrar":
		n, as := p.Artisan("migrate", "--force")
		err = run(n, as)
	case "compilar":
		n, as := p.npmCli("run", "build")
		err = run(n, as)
	case "limpiar":
		n, as := p.Artisan("optimize:clear")
		err = run(n, as)
	case "dependencias":
		args := []string{"install", "--no-interaction", "--prefer-dist", "--no-progress", "--optimize-autoloader"}
		if prod {
			args = append(args, "--no-dev")
		}
		n, as := p.Composer(args...)
		if err = run(n, as); err == nil {
			verbo := "install"
			if prod {
				verbo = "ci"
			}
			n, as = p.npmCli(verbo, "--no-audit", "--no-fund")
			err = run(n, as)
		}
	}
	if err != nil || !prod {
		return err
	}
	// En un servidor, después de cualquier cambio: cachés de nuevo y procesos
	// reiniciados (la cola y PHP conservan el código viejo en memoria).
	if err := a.optimizar(t); err != nil {
		return err
	}
	t.Linea("Reiniciando PHP, la cola y las tareas…")
	if d.Perfil == "prod-linux" {
		return accionLinux("", "reiniciar")
	}
	return tareaWindowsAccion("reiniciar")
}

func leer(r *http.Request, v any) error {
	if r.Method != http.MethodPost {
		return nil
	}
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		return errorf("la petición no se entendió")
	}
	return nil
}

type errTexto string

func (e errTexto) Error() string { return string(e) }

func errorf(s string) error { return errTexto(s) }

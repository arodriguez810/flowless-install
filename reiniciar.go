package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Todas las formas de salir de un atasco sin tener que pedir una versión nueva del
// instalador: detener lo que corre, usar otro token conservando lo hecho, repetir un paso
// desde el principio, empezar de cero (borrando o no lo instalado) y un diagnóstico que
// prueba cada pieza y dice, en concreto, qué falla.

// perfilAdmitido: si un perfil de instalación sirve con el tipo de token (dev | prod | any).
func perfilAdmitido(perfil, perfilToken string) bool {
	p, ok := perfilPorClave(perfil)
	if !ok {
		return false
	}
	return perfilToken == "" || perfilToken == "any" || p.Token == perfilToken
}

// detenerTarea corta la instalación en curso (si la hay) y espera a que termine.
func (a *App) detenerTarea(espera time.Duration) {
	t := a.Tareas.Buscar(a.tarea)
	if t == nil || t.Vista(0)["estado"] != "corriendo" {
		return
	}
	t.Detener()
	for fin := time.Now().Add(espera); time.Now().Before(fin); time.Sleep(200 * time.Millisecond) {
		if t.Vista(0)["estado"] != "corriendo" {
			return
		}
	}
}

// OtroToken olvida la sesión con el origen (token, administrador, contraseña) y conserva
// todo lo demás: qué se instala, dónde y los pasos ya hechos.
func (e *Estado) OtroToken() {
	e.Cambiar(func(s *Estado) {
		s.OrigenNombre, s.PerfilToken, s.AdminNombre, s.AdminCorreo, s.SesionVence = "", "", "", "", ""
		s.ClaveOK = false
		s.Codigo = CodigoInfo{}
		s.Paso = "token"
		s.sec.Sesion, s.sec.Hash = "", ""
	})
}

// Qué se puede borrar al empezar de cero, por perfil. Solo carpetas fijas DENTRO de la
// carpeta de Flowless: nunca se borra una ruta que venga de afuera.
var borrables = map[string]map[string][]string{
	"dev-windows": {
		"codigo":       {"instancia", "instancia.parte", "descargas/flowless-codigo.zip", "descargas/flowless-codigo.zip.cifrado", "descargas/flowless-codigo.zip.parte", "descargas/flowless-codigo.zip.cifrado.parte"},
		"base":         {"datos/postgres"},
		"herramientas": {"herramientas", "descargas", "config"},
	},
	"dev-docker": {
		"codigo": {"instancia", "instancia.parte", "descargas"},
	},
	"prod-windows": {
		"codigo": {"instancia", "instancia.parte", "descargas/flowless-codigo.zip", "descargas/flowless-codigo.zip.cifrado", "descargas/flowless-codigo.zip.parte", "descargas/flowless-codigo.zip.cifrado.parte"},
	},
	"prod-linux": {
		"codigo": {"instancia", "instancia.parte", "descargas/flowless-codigo.zip", "descargas/flowless-codigo.zip.cifrado", "descargas/flowless-codigo.zip.parte", "descargas/flowless-codigo.zip.cifrado.parte"},
	},
}

// Qué pasos se vuelven a hacer cuando se borra cada cosa.
var pasosDeLoBorrado = map[string][]string{
	"codigo":       {"codigo", "env"},
	"base":         {"base"},
	"herramientas": {"pila"},
}

// baseSegura: la carpeta de Flowless no puede ser la raíz de un disco ni la carpeta personal.
func baseSegura(base string) error {
	if strings.TrimSpace(base) == "" {
		return fmt.Errorf("no hay carpeta de Flowless")
	}
	b := filepath.Clean(base)
	home, _ := os.UserHomeDir()
	if b == filepath.Dir(b) || (home != "" && filepath.Clean(home) == b) || len(b) <= 3 {
		return fmt.Errorf("la carpeta %s no se borra (es una raíz o tu carpeta personal)", b)
	}
	return nil
}

// Borrar quita lo elegido de la carpeta de Flowless (y deja de dar esos pasos por hechos).
func (a *App) Borrar(t *Tarea, que []string) error {
	d := a.Estado.Copia()
	if err := baseSegura(d.Base); err != nil {
		return err
	}
	if d.Instalado && esProd(d.Perfil) {
		return fmt.Errorf("Flowless ya está instalado como servidor: sus servicios usan esas carpetas. Aquí solo se olvida el avance; para quitarlo del todo, detén y elimina sus servicios primero")
	}
	if a.nativo() {
		t.Linea("Deteniendo los servicios de Flowless…")
		a.supervisor().DetenerTodo()
	}
	var fallos []string
	for _, q := range que {
		rutas := borrables[d.Perfil][q]
		if rutas == nil {
			continue
		}
		for _, r := range rutas {
			ruta := filepath.Join(d.Base, filepath.FromSlash(r))
			if _, err := os.Stat(ruta); err != nil {
				continue
			}
			t.Linea("Borrando %s…", ruta)
			if err := borrarTodo(ruta); err != nil {
				fallos = append(fallos, fmt.Sprintf("%s (%v)", ruta, err))
				continue
			}
		}
		for _, p := range pasosDeLoBorrado[q] {
			p := p
			a.Estado.Cambiar(func(s *Estado) { delete(s.Hechos, p) })
		}
	}
	if len(fallos) > 0 {
		return fmt.Errorf("no se pudo borrar todo (¿algún programa lo tiene abierto? Cierra el editor o la terminal en esa carpeta y repite): %s", strings.Join(fallos, "; "))
	}
	t.Linea("Listo.")
	return nil
}

// borrarTodo: os.RemoveAll quitando antes el «solo lectura» (Windows no borra esos archivos).
func borrarTodo(ruta string) error {
	if err := os.RemoveAll(ruta); err == nil {
		return nil
	}
	_ = filepath.Walk(ruta, func(p string, info os.FileInfo, err error) error {
		if err == nil {
			_ = os.Chmod(p, 0o777)
		}
		return nil
	})
	return os.RemoveAll(ruta)
}

// limpiarPaso deja un paso como si nunca se hubiera hecho (lo que descargó o armó se borra).
func (a *App) limpiarPaso(t *Tarea, paso string) error {
	switch paso {
	case "codigo":
		return a.Borrar(t, []string{"codigo"})
	case "pila":
		if a.nativo() {
			return a.Borrar(t, []string{"herramientas"})
		}
	case "base":
		if a.nativo() {
			return a.Borrar(t, []string{"base"})
		}
	}
	return nil
}

// ── Diagnóstico ─────────────────────────────────────────────────────────────

type Prueba struct {
	Nombre  string `json:"nombre"`
	Estado  string `json:"estado"` // ok | mal | aviso | info
	Detalle string `json:"detalle"`
	Accion  string `json:"accion,omitempty"`
}

// Diagnostico prueba cada pieza de la instalación y dice qué falla, en concreto.
func (a *App) Diagnostico() []Prueba {
	d := a.Estado.Copia()
	var out []Prueba
	add := func(n, e, det, acc string) { out = append(out, Prueba{n, e, det, acc}) }

	// El propio instalador.
	if v, err := UltimaVersion(); err != nil {
		add("Flowless Install", "aviso", fmt.Sprintf("Versión %s. No pude preguntar a GitHub cuál es la última (%v).", Version, sinDetalle(err)), "")
	} else if EsMasNueva(v, Version) {
		add("Flowless Install", "aviso", fmt.Sprintf("Versión %s; hay una más nueva (%s). Cierra el programa y ábrelo de nuevo: se actualiza solo.", Version, v), "")
	} else {
		add("Flowless Install", "ok", fmt.Sprintf("Versión %s, la última publicada.", Version), "")
	}

	// El Flowless de origen y la sesión del token.
	switch {
	case d.Origen == "":
		add("Flowless de origen", "info", "Todavía no se usó ningún token.", "token")
	case a.Estado.Secretos().Sesion == "":
		add("Flowless de origen", "mal", fmt.Sprintf("Se habló con %s, pero no hay sesión guardada: hace falta un token.", d.Origen), "token")
	default:
		o, err := a.origen()
		if err != nil {
			add("Flowless de origen", "mal", err.Error(), "token")
			break
		}
		o.cli.Timeout = 15 * time.Second
		c, err := o.EstadoCodigo()
		var eo *ErrOrigen
		switch {
		case err == nil:
			det := fmt.Sprintf("%s responde y el token sigue vigente.", def(d.OrigenNombre, d.Origen))
			if d.SesionVence != "" {
				det += " La sesión vence el " + d.SesionVence + "."
			}
			add("Flowless de origen", "ok", det, "")
			switch {
			case c.Fuente == "github":
				add("Cómo se obtiene el código", "ok", "Se descarga cifrado del repositorio de Flowless Install; el origen solo da la llave.", "")
			case c.Disponible:
				add("Cómo se obtiene el código", "ok", "El origen lo ofrece para descargar ("+c.Nombre+").", "")
			case c.Error != "":
				add("Cómo se obtiene el código", "mal", "El origen dice: "+c.Error, "")
			default:
				add("Cómo se obtiene el código", "aviso", "El origen todavía no lo tiene listo (lo está preparando o no lo publica). Si dura, avisa a quien te dio el token.", "")
			}
			if c.Manifiesto != "" {
				out = append(out, probarManifiesto(c.Manifiesto))
			}
		case errors.As(err, &eo) && eo.SesionInvalida():
			add("Flowless de origen", "mal", fmt.Sprintf("%s responde, pero ya no reconoce este token: %s Usa otro token; lo ya hecho se conserva.", def(d.OrigenNombre, d.Origen), eo.Mensaje), "token")
		case errors.As(err, &eo):
			add("Flowless de origen", "mal", fmt.Sprintf("%s respondió %d: %s", d.Origen, eo.Status, eo.Mensaje), "")
		default:
			add("Flowless de origen", "mal", err.Error(), "")
		}
	}

	// La carpeta de instalación.
	if d.Base != "" {
		if err := os.MkdirAll(d.Base, 0o755); err != nil {
			add("Carpeta de Flowless", "mal", fmt.Sprintf("No se puede crear %s: %v", d.Base, err), "")
		} else if f, err := os.CreateTemp(d.Base, ".prueba-*"); err != nil {
			add("Carpeta de Flowless", "mal", fmt.Sprintf("No se puede escribir en %s: %v", d.Base, err), "")
		} else {
			f.Close()
			os.Remove(f.Name())
			add("Carpeta de Flowless", "ok", d.Base+" (se puede escribir).", "")
		}
	}

	// Lo hecho, comprobado en disco (no solo en el avance guardado).
	if d.Perfil != "" {
		if m := a.revisarSiLibre(); len(m) > 0 {
			add("Lo hecho, en disco", "aviso", strings.Join(m, " ")+" Pulsa «Instalar» o «Reintentar» para rehacerlo.", "")
			d = a.Estado.Copia()
		} else {
			add("Lo hecho, en disco", "ok", "Cada paso hecho tiene sus archivos en su sitio.", "")
		}
	}

	// Avance y último fallo.
	var hechos []string
	for _, p := range a.pasosDe(d.Perfil) {
		if d.Hechos[p.clave] {
			hechos = append(hechos, p.titulo)
		}
	}
	if d.Perfil != "" {
		det := "Nada hecho todavía."
		if len(hechos) > 0 {
			det = "Hecho: " + strings.Join(hechos, " · ") + "."
		}
		add("Avance", "info", det, "")
	}
	if ue := d.UltimoError; ue != nil {
		det := ue.Titulo + ": " + ue.Mensaje
		if ue.Tecnico != "" {
			det += " (" + ue.Tecnico + ")"
		}
		add("Último fallo", "mal", det, ue.Accion)
	}
	add("Dónde se guarda", "info", "Avance: "+carpetaEstado()+" · Registros: "+carpetaRegistros(), "")
	return out
}

func probarManifiesto(u string) Prueba {
	arch, err := archivoDelRelease(u)
	if err != nil {
		return Prueba{"Código publicado", "mal", err.Error(), ""}
	}
	req, _ := http.NewRequest(http.MethodGet, urlDeGitHub+arch, nil)
	req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
	res, err := (&http.Client{Timeout: 15 * time.Second}).Do(req)
	if err != nil {
		return Prueba{"Código publicado", "mal", "No pude llegar a GitHub: " + sinDetalle(err), ""}
	}
	defer res.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(res.Body, 1<<16))
	switch {
	case res.StatusCode == 200:
		return Prueba{"Código publicado", "ok", "GitHub tiene publicada la versión del código (" + u + ").", ""}
	case res.StatusCode == 404:
		return Prueba{"Código publicado", "mal", "GitHub no tiene publicado el código todavía (" + u + "). Quien administra el Flowless de origen tiene que publicarlo.", ""}
	}
	return Prueba{"Código publicado", "mal", fmt.Sprintf("GitHub respondió %d al pedir %s", res.StatusCode, u), ""}
}

// ComprobarSesion: rápida, al abrir el programa a mitad de una instalación. Solo avisa si
// el origen dice de verdad que el token ya no vale (sin red no se concluye nada).
func (a *App) ComprobarSesion() map[string]any {
	d := a.Estado.Copia()
	if d.Instalado || d.Origen == "" || d.AdminCorreo == "" {
		return map[string]any{"valida": true}
	}
	o, err := a.origen()
	if err != nil {
		return map[string]any{"valida": false, "mensaje": err.Error()}
	}
	o.cli.Timeout = 10 * time.Second
	_, err = o.EstadoCodigo()
	var eo *ErrOrigen
	if errors.As(err, &eo) && eo.SesionInvalida() {
		return map[string]any{"valida": false, "mensaje": eo.Mensaje}
	}
	return map[string]any{"valida": true}
}

// reiniciarDesdeLinea: «flowless-install --reiniciar» olvida el avance aunque la ventana no
// abra. Si hay otro Flowless Install abierto, primero se le pide que se cierre.
func reiniciarDesdeLinea() {
	if b, err := os.ReadFile(archivoCandado()); err == nil {
		var c candado
		if json.Unmarshal(b, &c) == nil && c.Puerto != 0 {
			req, _ := http.NewRequest("POST", fmt.Sprintf("http://127.0.0.1:%d/api/salir", c.Puerto), strings.NewReader(`{"detener":true}`))
			req.Header.Set("X-Token", c.Token)
			if res, err := (&http.Client{Timeout: 3 * time.Second}).Do(req); err == nil {
				res.Body.Close()
				time.Sleep(time.Second)
			}
		}
		_ = os.Remove(archivoCandado())
	}
	for _, f := range []string{"estado.json", "secretos.bin"} {
		_ = os.Remove(filepath.Join(carpetaEstado(), f))
	}
	fmt.Println("Se olvidó el avance de la instalación (las carpetas de Flowless no se tocaron).")
}

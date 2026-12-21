package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// configAparte: el avance y los registros de la prueba van a una carpeta temporal.
func configAparte(t *testing.T) {
	d := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", d)
	t.Setenv("HOME", d)
	t.Setenv("APPDATA", d)
}

const sesionRevocada = `{"type":"https://x/problems/install_session","title":"Sesión","detail":"La sesión de instalación no es válida o venció. Vuelve a empezar con un token nuevo."}`

func esperarTarea(t *testing.T, ta *Tarea) map[string]any {
	t.Helper()
	for fin := time.Now().Add(10 * time.Second); time.Now().Before(fin); time.Sleep(20 * time.Millisecond) {
		if v := ta.Vista(0); v["estado"] != "corriendo" {
			return v
		}
	}
	t.Fatal("la tarea no terminó")
	return nil
}

// Un token revocado A MITAD (el código ya se estaba bajando): el error dice el motivo del
// servidor, ofrece «usar otro token» y queda guardado en el registro en disco.
func TestTokenRevocadoAMitadDiceQueHacer(t *testing.T) {
	configAparte(t)
	commit := strings.Repeat("c", 40)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"commit":"` + commit + `","sha256":"` + strings.Repeat("a", 64) + `","firma":"` + strings.Repeat("b", 64) + `"}`))
	}))
	defer gh.Close()
	origen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(sesionRevocada))
	}))
	defer origen.Close()
	urlDeGitHub = gh.URL + "/"
	defer func() { urlDeGitHub = "https://github.com/" + RepoPublico + "/releases/download/" }()

	o, _ := NuevoOrigen(origen.URL)
	o.Sesion = "fis_revocada"
	c := CodigoInfo{Fuente: "github", Manifiesto: "https://github.com/" + RepoPublico + "/releases/download/codigo/ultimo.json"}
	ta := NuevasTareas().Lanzar("Instalar Flowless", func(ta *Tarea) error {
		err := codigoDeGitHub(ta, o, c, filepath.Join(t.TempDir(), "c.zip"), time.Second, 10*time.Millisecond)
		return fmt.Errorf("Código de Flowless: %w", err)
	})
	archivo := ta.Archivo()
	v := esperarTarea(t, ta)
	if v["estado"] != "fallo" || v["accion"] != "token" || !strings.Contains(v["error"].(string), "no es válida o venció") {
		t.Fatalf("el fallo tiene que decir el motivo y ofrecer otro token: %v", v)
	}
	b, _ := os.ReadFile(archivo)
	if !strings.Contains(string(b), "no es válida o venció") {
		t.Fatalf("el registro en disco no guardó el error: %s", b)
	}
}

// La descarga muestra el motivo que da el servidor (no «respondió 401») y no reintenta
// lo que repetir no arregla.
func TestDescargaDiceElMotivoDelServidor(t *testing.T) {
	var veces atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		veces.Add(1)
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(sesionRevocada))
	}))
	defer srv.Close()
	err := Descargar(tarea(), []string{srv.URL + "/codigo"}, filepath.Join(t.TempDir(), "x.zip"), "", nil)
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "no es válida o venció") {
		t.Fatalf("falta el motivo: %v", err)
	}
	if veces.Load() != 1 {
		t.Fatalf("un 401 no se reintenta (pidió %d veces)", veces.Load())
	}
}

// «Detener» corta una espera larga (GitHub todavía sin publicar) sin esperar el plazo.
func TestDetenerCortaLaEspera(t *testing.T) {
	configAparte(t)
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(404) }))
	defer gh.Close()
	ta := NuevasTareas().Lanzar("Instalar Flowless", func(ta *Tarea) error {
		_, err := esperarManifiesto(ta, gh.URL+"/codigo/ultimo.json", time.Hour, 50*time.Millisecond)
		return err
	})
	time.Sleep(150 * time.Millisecond)
	inicio := time.Now()
	ta.Detener()
	v := esperarTarea(t, ta)
	if v["estado"] != "detenida" || time.Since(inicio) > 3*time.Second {
		t.Fatalf("no se detuvo a tiempo: %v", v)
	}
}

// api arma la API local con un avance dado.
func apiDePrueba(t *testing.T, d Datos) (*App, func(ruta string, cuerpo any) map[string]any) {
	t.Helper()
	configAparte(t)
	e := &Estado{Datos: d}
	e.sec = Secretos{Sesion: "fis_vieja", Hash: "$2y$x"}
	a := &App{Estado: e, Token: "tk", Tareas: NuevasTareas()}
	mux := http.NewServeMux()
	a.Rutas(mux)
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return a, func(ruta string, cuerpo any) map[string]any {
		b, _ := json.Marshal(cuerpo)
		metodo := http.MethodPost
		if cuerpo == nil {
			metodo = http.MethodGet
		}
		req, _ := http.NewRequest(metodo, srv.URL+ruta, bytes.NewReader(b))
		req.Header.Set("X-Token", "tk")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		var out map[string]any
		_ = json.NewDecoder(res.Body).Decode(&out)
		return out
	}
}

// «Usar otro token» olvida la sesión y conserva lo hecho; el token nuevo del mismo origen
// sigue desde ahí (y si su tipo no admite el perfil elegido, hay que volver a elegir).
func TestOtroTokenConservaLoHecho(t *testing.T) {
	srv := origenFalso(t)
	defer srv.Close()
	base := t.TempDir()
	d := nuevosDatos()
	d.Origen, d.OrigenNombre, d.AdminCorreo, d.ClaveOK = strings.TrimRight(srv.URL, "/"), "Flowless", "ana@x.do", true
	d.Perfil, d.Base, d.Carpeta, d.PerfilToken = "dev-docker", base, filepath.Join(base, "instancia"), "dev"
	d.Hechos = map[string]bool{"docker": true, "codigo": true}
	d.UltimoError = &UltimoError{Paso: "env", Mensaje: "x", Accion: "token"}
	a, llamar := apiDePrueba(t, d)

	llamar("/api/otro-token", map[string]any{})
	s := a.Estado.Copia()
	if s.AdminCorreo != "" || s.ClaveOK || a.Estado.Secretos().Sesion != "" || a.Estado.Secretos().Hash != "" {
		t.Fatalf("tenía que olvidar la sesión: %+v", s)
	}
	if s.Perfil != "dev-docker" || s.Base != base || !s.Hechos["codigo"] || s.Origen == "" {
		t.Fatalf("tenía que conservar lo hecho: %+v", s)
	}

	llamar("/api/canjear", map[string]any{"origen": srv.URL, "token": "fit_bueno"})
	s = a.Estado.Copia()
	if !s.Hechos["codigo"] || s.Perfil != "dev-docker" || s.UltimoError != nil || a.Estado.Secretos().Sesion != "fis_1" {
		t.Fatalf("el token nuevo del mismo origen sigue desde donde iba: %+v", s)
	}
}

// Repetir un paso borra ese y los que le siguen; los anteriores quedan hechos.
func TestRepetirDesdeUnPaso(t *testing.T) {
	d := nuevosDatos()
	d.Perfil, d.Base, d.Carpeta = "dev-docker", t.TempDir(), "x"
	a, llamar := apiDePrueba(t, d)
	pasos := a.pasosDe("dev-docker") // fuera de Cambiar: pasosDe lee el estado
	a.Estado.Cambiar(func(s *Estado) {
		for _, p := range pasos {
			s.Hechos[p.clave] = true
		}
		s.Instalado = true
	})
	llamar("/api/repetir", map[string]any{"paso": "env"})
	s := a.Estado.Copia()
	if !s.Hechos["docker"] || !s.Hechos["codigo"] || s.Hechos["env"] || s.Hechos["aviso"] || s.Instalado {
		t.Fatalf("repetir desde «env»: %+v", s.Hechos)
	}
	if r := llamar("/api/repetir", map[string]any{"paso": "no-existe"}); r["error"] == nil {
		t.Fatal("un paso que no existe se rechaza")
	}
}

// Empezar de cero borrando el código: solo lo de adentro de la carpeta de Flowless.
func TestEmpezarDeCeroBorraSoloLoElegido(t *testing.T) {
	base := t.TempDir()
	for _, f := range []string{"instancia/composer.json", "descargas/flowless-codigo.zip", "otra-cosa/queda.txt"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(base, f)), 0o755)
		_ = os.WriteFile(filepath.Join(base, f), []byte("x"), 0o644)
	}
	d := nuevosDatos()
	d.Perfil, d.Base, d.Origen, d.AdminCorreo = "prod-linux", base, "https://x", "a@x"
	d.Hechos = map[string]bool{"codigo": true}
	a, llamar := apiDePrueba(t, d)
	r := llamar("/api/olvidar", map[string]any{"borrar": []string{"codigo"}})
	ta := a.Tareas.Buscar(r["id"].(string))
	if v := esperarTarea(t, ta); v["estado"] != "ok" {
		t.Fatalf("empezar de cero: %v", v)
	}
	if _, err := os.Stat(filepath.Join(base, "instancia")); err == nil {
		t.Fatal("el código tenía que borrarse")
	}
	if _, err := os.Stat(filepath.Join(base, "otra-cosa", "queda.txt")); err != nil {
		t.Fatal("lo que no se eligió no se toca")
	}
	if s := a.Estado.Copia(); s.Origen != "" || s.Perfil != "" || s.Base != base {
		t.Fatalf("tenía que olvidar el avance y recordar la carpeta: %+v", s)
	}
	for _, mala := range []string{"/", string(filepath.Separator), os.Getenv("HOME")} {
		if baseSegura(mala) == nil {
			t.Fatalf("%q no se puede borrar", mala)
		}
	}
}

// El diagnóstico dice, en concreto, que el origen ya no reconoce el token.
func TestDiagnosticoDetectaTokenRevocado(t *testing.T) {
	origen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/problem+json")
		w.WriteHeader(401)
		_, _ = w.Write([]byte(sesionRevocada))
	}))
	defer origen.Close()
	apiVersiones = origen.URL // no se pregunta a GitHub de verdad
	defer func() { apiVersiones = "https://api.github.com" }()
	d := nuevosDatos()
	d.Origen, d.OrigenNombre, d.AdminCorreo = origen.URL, "Flowless", "a@x"
	a, llamar := apiDePrueba(t, d)
	var hallada bool
	for _, p := range a.Diagnostico() {
		if p.Nombre == "Flowless de origen" && p.Estado == "mal" && p.Accion == "token" && strings.Contains(p.Detalle, "no es válida o venció") {
			hallada = true
		}
	}
	if !hallada {
		t.Fatalf("el diagnóstico no dijo que el token ya no vale: %+v", a.Diagnostico())
	}
	if r := llamar("/api/sesion", nil); r["valida"] != false {
		t.Fatalf("la comprobación al abrir tenía que avisar: %v", r)
	}
}

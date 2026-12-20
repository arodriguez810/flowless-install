package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Sin exportación ofrecida, el origen arma el código de su instancia: el instalador
// espera a que esté listo en vez de pedirle a nadie un repositorio.
func TestEsperaElCodigoQueArmaElOrigen(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("XDG_CONFIG_HOME", dir)
	t.Setenv("APPDATA", dir)

	var preguntas atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/instalacion/v1/codigo/estado" || r.Header.Get("Authorization") != "Bearer fis_1" {
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		if preguntas.Add(1) < 3 {
			_, _ = w.Write([]byte(`{"codigo":{"disponible":false,"preparando":true}}`))
			return
		}
		_, _ = w.Write([]byte(`{"codigo":{"disponible":true,"nombre":"Código de Flowless (abc12345)","peso":10,"sha256":"` + strings.Repeat("a", 64) + `","url":"/api/instalacion/v1/codigo"}}`))
	}))
	defer srv.Close()

	a := &App{Estado: &Estado{Datos: nuevosDatos()}}
	a.Estado.OrigenNombre = "Flowless"
	a.Estado.Codigo = CodigoInfo{Preparando: true}
	o, _ := NuevoOrigen(srv.URL)
	o.Sesion = "fis_1"
	tarea := &Tarea{Pct: -1}

	if err := esperarCodigo(tarea, a, o, 5*time.Second, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if c := a.Estado.Copia().Codigo; !c.Disponible || c.Nombre == "" || preguntas.Load() != 3 {
		t.Fatalf("debió esperar a que estuviera listo: %+v (%d preguntas)", c, preguntas.Load())
	}

	// Si el origen nunca termina, se avisa en palabras al vencer el plazo.
	a.Estado.Codigo = CodigoInfo{Preparando: true}
	preguntas.Store(-1000)
	err := esperarCodigo(tarea, a, o, 30*time.Millisecond, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "no terminó de preparar el código") {
		t.Fatalf("esperaba el aviso del plazo, vino %v", err)
	}

	// Si el origen no pudo armarlo, no se espera en vano: se dice por qué.
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"codigo":{"disponible":false,"preparando":false,"error":"git no está instalado"}}`))
	}))
	defer srv2.Close()
	o2, _ := NuevoOrigen(srv2.URL)
	o2.Sesion = "fis_1"
	a.Estado.Codigo = CodigoInfo{Preparando: true}
	err = esperarCodigo(tarea, a, o2, 5*time.Second, 10*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "git no está instalado") {
		t.Fatalf("esperaba el motivo del origen, vino %v", err)
	}
}

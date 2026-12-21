// Flowless Install — instala Flowless paso a paso (spec en Flowless:
// docs/spec-instalacion-facil-windows-nativo-y-flowless-install.md).
//
// Un solo ejecutable por plataforma, sin dependencias. Abre su interfaz en una
// ventana de aplicación (Edge/Chrome en modo --app) servida SOLO en 127.0.0.1 y
// con token. Para instalar hace falta un TOKEN de un solo uso que da un Flowless
// existente (FLOW → Instalaciones) y la contraseña del administrador.
//
//	flowless-install                  abre la ventana (o la del que ya corre)
//	flowless-install --panel          igual: el acceso del escritorio
//	flowless-install --servicios      levanta los servicios de la PC de desarrollo
//	flowless-install --sin-ventana    no abre ventana (arranque con Windows)
//	flowless-install --consola        imprime la dirección (servidores sin escritorio)
//	flowless-install --reiniciar      olvida el avance (si la ventana no abre o quedó trabada)
package main

import (
	"crypto/rand"
	"embed"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"time"
)

//go:embed web
var webFS embed.FS

//go:embed manifiesto.json
var manifiestoJSON []byte

// Version la fija el flujo de GitHub Actions con -ldflags "-X main.Version=…".
var Version = "dev"

type candado struct {
	Puerto int    `json:"puerto"`
	Token  string `json:"token"`
	PID    int    `json:"pid"`
}

func archivoCandado() string { return filepath.Join(carpetaEstado(), "en-uso.json") }

// otraInstancia: si ya hay un Flowless Install corriendo, devuelve su dirección.
func otraInstancia() string {
	b, err := os.ReadFile(archivoCandado())
	if err != nil {
		return ""
	}
	var c candado
	if json.Unmarshal(b, &c) != nil || c.Puerto == 0 {
		return ""
	}
	req, _ := http.NewRequest("GET", fmt.Sprintf("http://127.0.0.1:%d/api/ping", c.Puerto), nil)
	req.Header.Set("X-Token", c.Token)
	res, err := (&http.Client{Timeout: 2 * time.Second}).Do(req)
	if err != nil {
		return ""
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		return ""
	}
	return fmt.Sprintf("http://127.0.0.1:%d/?t=%s", c.Puerto, c.Token)
}

func main() {
	consola := flag.Bool("consola", false, "no abrir ventana: solo imprimir la dirección")
	sinVentana := flag.Bool("sin-ventana", false, "no abrir ventana")
	servicios := flag.Bool("servicios", false, "levantar los servicios de la PC de desarrollo al arrancar")
	_ = flag.Bool("panel", false, "abrir el panel (lo mismo que sin argumentos)")
	puerto := flag.Int("puerto", 0, "puerto local de la interfaz (0 = uno libre)")
	base := flag.String("base", "", "con --servicios: modo servicio de un servidor Windows (lo lanza la tarea «Flowless»)")
	desplegar := flag.Bool("desplegar", false, "con --base: despliega la rama (lo corre el workflow del CI/CD en el servidor)")
	rama := flag.String("rama", "main", "con --desplegar: la rama que se despliega")
	reiniciar := flag.Bool("reiniciar", false, "olvida el avance de la instalación y abre el programa desde el principio")
	flag.Parse()

	if *reiniciar {
		reiniciarDesdeLinea()
	}

	if *desplegar {
		m, err := leerManifiesto(manifiestoJSON)
		if err != nil {
			log.Fatalf("manifiesto.json inválido: %v", err)
		}
		if err := Desplegar(*base, *rama, m); err != nil {
			fmt.Fprintln(os.Stderr, "✗", err)
			os.Exit(1)
		}
		return
	}

	// Modo servicio del servidor Windows: sin interfaz, sin el estado de la persona.
	if *servicios && *base != "" {
		m, err := leerManifiesto(manifiestoJSON)
		if err != nil {
			log.Fatalf("manifiesto.json inválido: %v", err)
		}
		log.Fatal(ServirProduccion(*base, m))
	}

	// Una sola instancia: la segunda solo abre la ventana de la primera.
	if url := otraInstancia(); url != "" {
		if !*sinVentana && !*consola {
			_ = AbrirVentana(url)
		}
		fmt.Println("Flowless Install ya está abierto:", url)
		return
	}

	// Siempre la última versión: si hay una más nueva, se instala y se abre esa.
	if Actualizarse(os.Args[1:]) {
		return
	}

	m, err := leerManifiesto(manifiestoJSON)
	if err != nil {
		log.Fatalf("manifiesto.json inválido: %v", err)
	}
	estado, err := cargarEstado()
	if err != nil {
		log.Printf("no se pudo leer el avance guardado: %v (se empieza de cero)", err)
	}

	app := &App{Estado: estado, Token: aleatorio(16), Tareas: NuevasTareas(), Manifiesto: m}
	app.Salir = func(detener bool) {
		if detener && app.sup != nil {
			app.sup.DetenerTodo()
		}
		_ = os.Remove(archivoCandado())
		os.Exit(0)
	}

	mux := http.NewServeMux()
	web, _ := fs.Sub(webFS, "web")
	mux.Handle("/", app.Index(web))
	app.Rutas(mux)

	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", *puerto))
	if err != nil {
		log.Fatalf("no se pudo abrir el puerto local: %v", err)
	}
	pto := ln.Addr().(*net.TCPAddr).Port
	_ = os.MkdirAll(carpetaEstado(), 0o700)
	b, _ := json.Marshal(candado{Puerto: pto, Token: app.Token, PID: os.Getpid()})
	_ = os.WriteFile(archivoCandado(), b, 0o600)

	d := estado.Copia()
	if *servicios && d.Instalado && d.Perfil == "dev-windows" {
		go app.supervisor().IniciarTodo(app.excepto())
	}

	url := fmt.Sprintf("http://127.0.0.1:%d/?t=%s", pto, app.Token)
	fmt.Printf("Flowless Install %s\nAbre: %s\n", Version, url)
	if *consola && runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		// Servidor sin pantalla: la interfaz solo escucha en 127.0.0.1 (a propósito).
		fmt.Printf("\nEn un servidor sin pantalla, desde TU computadora:\n  ssh -L %d:127.0.0.1:%d usuario@este-servidor\ny abre la dirección de arriba en tu navegador.\n", pto, pto)
	}
	if !*consola && !*sinVentana {
		if err := AbrirVentana(url); err != nil {
			fmt.Printf("No pude abrir una ventana (%v): abre la dirección de arriba en tu navegador.\n", err)
		}
	}
	log.Fatal(http.Serve(ln, mux))
}

func aleatorio(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

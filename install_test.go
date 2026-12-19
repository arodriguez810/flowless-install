package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func tarea() *Tarea { return &Tarea{Pct: -1} }

func TestManifiestoCompleto(t *testing.T) {
	m, err := leerManifiesto(manifiestoJSON)
	if err != nil {
		t.Fatal(err)
	}
	vistas := map[string]bool{}
	for _, p := range m.Piezas {
		vistas[p.Clave] = true
		for _, u := range p.URLs {
			if !strings.HasPrefix(u, "https://") {
				t.Errorf("%s: %s no es https", p.Clave, u)
			}
		}
	}
	for _, c := range []string{"php", "postgres", "caddy", "mailpit", "node", "git", "composer"} {
		if !vistas[c] {
			t.Errorf("falta la pieza %s", c)
		}
	}
	if !strings.HasPrefix(m.Certificados.URL, "https://") || !strings.HasPrefix(m.Vcredist.URL, "https://") {
		t.Error("certificados y vcredist van por https")
	}
}

func TestDescargarCompruebaElSha(t *testing.T) {
	cuerpo := []byte(strings.Repeat("flowless", 1000))
	sum := sha256.Sum256(cuerpo)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer s" {
			w.WriteHeader(401)
			return
		}
		_, _ = w.Write(cuerpo)
	}))
	defer srv.Close()
	dir := t.TempDir()
	dest := filepath.Join(dir, "a.bin")
	cab := map[string]string{"Authorization": "Bearer s"}
	if err := Descargar(tarea(), []string{srv.URL}, dest, hex.EncodeToString(sum[:]), cab); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(dest); string(b) != string(cuerpo) {
		t.Fatal("contenido distinto")
	}
	malo := filepath.Join(dir, "b.bin")
	if err := Descargar(tarea(), []string{srv.URL}, malo, strings.Repeat("0", 64), cab); err == nil {
		t.Fatal("un sha distinto tiene que fallar")
	}
	if _, err := os.Stat(malo); err == nil {
		t.Fatal("un archivo con sha malo no puede quedar con el nombre bueno")
	}
}

func hacerZip(t *testing.T, ruta string, archivos map[string]string) {
	f, err := os.Create(ruta)
	if err != nil {
		t.Fatal(err)
	}
	z := zip.NewWriter(f)
	for n, c := range archivos {
		w, _ := z.Create(n)
		_, _ = w.Write([]byte(c))
	}
	_ = z.Close()
	_ = f.Close()
}

func TestDescomprimirConRaizYSinEscaparse(t *testing.T) {
	dir := t.TempDir()
	z := filepath.Join(dir, "x.zip")
	hacerZip(t, z, map[string]string{"pgsql/bin/postgres.exe": "x", "pgsql/doc/a.txt": "y", "otro/b.txt": "z"})
	dest := filepath.Join(dir, "out")
	if err := Descomprimir(z, dest, "pgsql"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "bin", "postgres.exe")); err != nil {
		t.Fatal("no quitó la raíz")
	}
	if _, err := os.Stat(filepath.Join(dest, "b.txt")); err == nil {
		t.Fatal("copió algo fuera de la raíz")
	}
	malo := filepath.Join(dir, "malo.zip")
	hacerZip(t, malo, map[string]string{"../fuera.txt": "x"})
	if err := Descomprimir(malo, filepath.Join(dir, "o2"), ""); err == nil {
		t.Fatal("un .zip con ../ tiene que rechazarse")
	}
}

func TestRaizDelCodigo(t *testing.T) {
	dir := t.TempDir()
	a := filepath.Join(dir, "a.zip")
	hacerZip(t, a, map[string]string{"composer.json": "{}", "app/x.php": ""})
	if r, err := raizDelCodigo(a); err != nil || r != "" {
		t.Fatalf("raíz: %q %v", r, err)
	}
	b := filepath.Join(dir, "b.zip")
	hacerZip(t, b, map[string]string{"flowless/composer.json": "{}"})
	if r, _ := raizDelCodigo(b); r != "flowless" {
		t.Fatalf("raíz con carpeta: %q", r)
	}
	c := filepath.Join(dir, "c.zip")
	hacerZip(t, c, map[string]string{"leeme.txt": ""})
	if _, err := raizDelCodigo(c); err == nil {
		t.Fatal("sin composer.json no es una instancia")
	}
}

// origenFalso imita la API de instalación de Flowless.
func origenFalso(t *testing.T) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		switch r.URL.Path {
		case "/api/instalacion/v1/canjear":
			if in["token"] != "fit_bueno" {
				w.Header().Set("Content-Type", "application/problem+json")
				w.WriteHeader(410)
				_, _ = w.Write([]byte(`{"type":"https://x/problems/install_used","title":"Token","detail":"Ese token ya se usó."}`))
				return
			}
			_, _ = w.Write([]byte(`{"sesion":"fis_1","perfil":"dev","administrador":{"nombre":"Ana","correo":"ana@x.do"},"origen":{"nombre":"Flowless"},"codigo":{"disponible":false}}`))
		case "/api/instalacion/v1/verificar":
			if r.Header.Get("Authorization") != "Bearer fis_1" {
				w.WriteHeader(401)
				return
			}
			if in["clave"] != "la-buena" {
				w.WriteHeader(422)
				_, _ = w.Write([]byte(`{"ok":false,"restantes":4,"mensaje":"La contraseña no coincide. Te quedan 4 intento(s)."}`))
				return
			}
			_, _ = w.Write([]byte(`{"ok":true,"hash":"$2y$12$abc"}`))
		case "/api/instalacion/v1/instalado":
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(404)
		}
	}))
}

func TestOrigenCanjeYContrasena(t *testing.T) {
	srv := origenFalso(t)
	defer srv.Close()
	o, err := NuevoOrigen(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := o.Canjear("fit_usado", ""); err == nil || !strings.Contains(err.Error(), "ya se usó") {
		t.Fatalf("el detalle del problem+json tiene que llegar en palabras: %v", err)
	}
	c, err := o.Canjear("fit_bueno", "")
	if err != nil || c.Administrador.Nombre != "Ana" || o.Sesion != "fis_1" {
		t.Fatalf("canje: %+v %v", c, err)
	}
	_, err = o.VerificarClave("otra")
	eo, ok := err.(*ErrOrigen)
	if !ok || eo.Restantes != 4 || !strings.Contains(eo.Mensaje, "4 intento") {
		t.Fatalf("contraseña mala: %#v", err)
	}
	if h, err := o.VerificarClave("la-buena"); err != nil || h != "$2y$12$abc" {
		t.Fatalf("contraseña buena: %q %v", h, err)
	}
	if err := o.Instalado("dev-windows", "http://localhost:8080", "PC"); err != nil {
		t.Fatal(err)
	}
}

func TestOrigenExigeHttpsFueraDeLaRed(t *testing.T) {
	if _, err := NuevoOrigen("http://flowless.empresa.com"); err == nil {
		t.Fatal("http a internet no se admite")
	}
	for _, ok := range []string{"https://flowless.empresa.com", "flowless.empresa.com", "http://localhost:8080", "http://192.168.1.10"} {
		if _, err := NuevoOrigen(ok); err != nil {
			t.Errorf("%s: %v", ok, err)
		}
	}
	if _, err := (&Origen{}).Canjear("sin-prefijo", ""); err == nil {
		t.Fatal("un token sin fit_ se rechaza antes de llamar")
	}
}

func TestEnvNativo(t *testing.T) {
	dir := t.TempDir()
	_ = os.WriteFile(filepath.Join(dir, ".env.example"), []byte("APP_KEY=\nDB_HOST=postgres\nMAIL_HOST=mailpit\n"), 0o644)
	c := Config{Modo: "nativo", Puerto: 8081, DBHost: "127.0.0.1", DBPuerto: 5433, DBClave: "secreta", Extra: map[string]string{"MAIL_HOST": "127.0.0.1"}}
	if _, err := EscribirEnv(dir, c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".env"))
	s := string(b)
	for _, want := range []string{"DB_HOST=127.0.0.1", "DB_PORT=5433", "DB_PASSWORD=secreta", "MAIL_HOST=127.0.0.1", "SESSION_DRIVER=database", "APP_URL=http://localhost:8081"} {
		if !strings.Contains(s, want) {
			t.Errorf("falta %s en:\n%s", want, s)
		}
	}
}

func TestPHPIniSoloLasQueExisten(t *testing.T) {
	m, _ := leerManifiesto(manifiestoJSON)
	p := &Pila{Base: t.TempDir(), M: m}
	ext := filepath.Join(p.Dir("php"), "ext")
	_ = os.MkdirAll(ext, 0o755)
	_ = os.MkdirAll(p.Ruta("config"), 0o755)
	for _, e := range []string{"pdo_pgsql", "gd", "opcache"} {
		_ = os.WriteFile(filepath.Join(ext, "php_"+e+".dll"), nil, 0o644)
	}
	if err := p.PHPIni(); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p.Ruta("config", "php.ini"))
	s := string(b)
	if !strings.Contains(s, "extension=pdo_pgsql") || !strings.Contains(s, "zend_extension=opcache") || strings.Contains(s, "extension=intl") {
		t.Fatalf("php.ini:\n%s", s)
	}
}

func TestCaddyfileRepartePHP(t *testing.T) {
	p := &Pila{Base: t.TempDir()}
	_ = os.MkdirAll(p.Ruta("config"), 0o755)
	if err := p.Caddyfile(8081); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p.Ruta("config", "Caddyfile"))
	s := string(b)
	if !strings.Contains(s, "http://localhost:8081") || !strings.Contains(s, "127.0.0.1:9101 127.0.0.1:9102") || !strings.Contains(s, "bind 127.0.0.1") {
		t.Fatalf("Caddyfile:\n%s", s)
	}
}

func TestPerfilesSegunTokenYSistema(t *testing.T) {
	for _, x := range PerfilesPara("prod") {
		p := x["perfil"].(Perfil)
		if p.Token == "dev" && x["elegible"].(bool) {
			t.Errorf("con un token de producción no se elige %s", p.Clave)
		}
	}
	alguno := false
	for _, x := range PerfilesPara("dev") {
		if x["elegible"].(bool) {
			alguno = true
		}
	}
	if !alguno {
		t.Fatal("con un token de desarrollo algún perfil se puede elegir en este sistema")
	}
}

func TestSupervisorReiniciaYSeDetiene(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("usa sh")
	}
	dir := t.TempDir()
	s := NuevoSupervisor(dir, []DefServicio{{
		Clave: "falla", Nombre: "Falla",
		Comando: func() (*exec.Cmd, error) { return exec.Command("sh", "-c", "echo hola; exit 3"), nil },
	}})
	_ = s.Iniciar("falla")
	time.Sleep(2500 * time.Millisecond)
	e := s.Estado()[0]
	if e["reinicios"].(int) < 1 {
		t.Fatalf("no reintentó: %+v", e)
	}
	s.Detener("falla")
	if s.Estado()[0]["estado"] != "detenido" {
		t.Fatal("no quedó detenido")
	}
	if l := s.Log("falla", 10); len(l) == 0 || !strings.Contains(strings.Join(l, "\n"), "hola") {
		t.Fatalf("el log no tiene la salida: %v", l)
	}
	if l := s.Log("../../etc/passwd", 5); l != nil {
		t.Fatal("el log no sale de su carpeta")
	}
}

func TestDescargaSiempreDelOrigenConQueSeHablo(t *testing.T) {
	o, _ := NuevoOrigen("http://192.168.1.20:8080")
	if got := o.urlPropia("http://localhost:8080/api/instalacion/v1/codigo"); got != "http://192.168.1.20:8080/api/instalacion/v1/codigo" {
		t.Fatalf("url: %s", got)
	}
	if got := o.urlPropia("https://otro-servidor.com/robar"); got != "http://192.168.1.20:8080/api/instalacion/v1/codigo" {
		t.Fatalf("la sesión no puede viajar a otro servidor: %s", got)
	}
}

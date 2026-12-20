package main

import (
	"archive/tar"
	"compress/gzip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestPiezasPorSistemaYProduccion(t *testing.T) {
	m, err := leerManifiesto(manifiestoJSON)
	if err != nil {
		t.Fatal(err)
	}
	claves := func(p *Pila) map[string]Pieza {
		out := map[string]Pieza{}
		for _, x := range p.Piezas() {
			if _, ya := out[x.Clave]; ya {
				t.Errorf("%s/%s: la pieza %s sale dos veces", p.goos, p.goarch, x.Clave)
			}
			out[x.Clave] = x
		}
		return out
	}
	win := claves(&Pila{M: m, goos: "windows", goarch: "amd64"})
	for _, c := range []string{"php", "postgres", "caddy", "mailpit", "node", "git", "composer"} {
		if _, ok := win[c]; !ok {
			t.Errorf("Windows de desarrollo necesita %s", c)
		}
	}
	srv := claves(&Pila{M: m, Prod: true, goos: "windows", goarch: "amd64"})
	if _, ok := srv["mailpit"]; ok {
		t.Error("un servidor no lleva Mailpit")
	}
	for _, arq := range []string{"amd64", "arm64"} {
		lin := claves(&Pila{M: m, Prod: true, goos: "linux", goarch: arq})
		if len(lin) != 2 || lin["node"].Exe != "bin/node" || lin["composer"].Clave == "" {
			t.Errorf("Linux %s: solo Node (del tarball) y Composer, salió %v", arq, lin)
		}
		if !strings.Contains(lin["node"].URLs[0], "linux-"+map[string]string{"amd64": "x64", "arm64": "arm64"}[arq]) {
			t.Errorf("Linux %s: Node de otra arquitectura: %s", arq, lin["node"].URLs[0])
		}
	}
}

func tarGz(t *testing.T, ruta string, entradas []tar.Header, contenido map[string]string) {
	t.Helper()
	f, err := os.Create(ruta)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(f)
	tw := tar.NewWriter(gz)
	for _, h := range entradas {
		h := h
		if h.Typeflag == tar.TypeReg {
			h.Size = int64(len(contenido[h.Name]))
		}
		if err := tw.WriteHeader(&h); err != nil {
			t.Fatal(err)
		}
		if h.Typeflag == tar.TypeReg {
			_, _ = tw.Write([]byte(contenido[h.Name]))
		}
	}
	_ = tw.Close()
	_ = gz.Close()
	_ = f.Close()
}

func TestDescomprimirTarGz(t *testing.T) {
	dir := t.TempDir()
	ok := filepath.Join(dir, "ok.tar.gz")
	tarGz(t, ok, []tar.Header{
		{Name: "node-v1/", Typeflag: tar.TypeDir, Mode: 0o755},
		{Name: "node-v1/bin/node", Typeflag: tar.TypeReg, Mode: 0o755},
		{Name: "node-v1/lib/node_modules/npm/bin/npm-cli.js", Typeflag: tar.TypeReg, Mode: 0o644},
		{Name: "node-v1/bin/npm", Typeflag: tar.TypeSymlink, Linkname: "../lib/node_modules/npm/bin/npm-cli.js"},
	}, map[string]string{"node-v1/bin/node": "binario", "node-v1/lib/node_modules/npm/bin/npm-cli.js": "js"})
	dest := filepath.Join(dir, "node")
	if err := DescomprimirTarGz(ok, dest, "node-v1"); err != nil {
		t.Fatal(err)
	}
	if i, err := os.Stat(filepath.Join(dest, "bin", "node")); err != nil || (runtime.GOOS != "windows" && i.Mode().Perm()&0o100 == 0) {
		t.Fatalf("node debe quedar ejecutable: %v %v", i, err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "bin", "npm")); err != nil || string(b) != "js" {
		t.Fatalf("el enlace de npm se pierde: %q %v", b, err)
	}

	for nombre, h := range map[string]tar.Header{
		"escape.tar.gz": {Name: "node-v1/../../fuera", Typeflag: tar.TypeReg, Mode: 0o644},
		"enlace.tar.gz": {Name: "node-v1/malo", Typeflag: tar.TypeSymlink, Linkname: "../../../etc/passwd"},
	} {
		malo := filepath.Join(dir, nombre)
		tarGz(t, malo, []tar.Header{h}, map[string]string{h.Name: "x"})
		if err := DescomprimirTarGz(malo, filepath.Join(dir, "x-"+nombre), "node-v1"); err == nil {
			t.Errorf("%s: debía rechazar una ruta que se sale de la carpeta", nombre)
		}
	}
}

func TestDistrosQueConoce(t *testing.T) {
	casos := map[string]bool{
		"ID=ubuntu\nVERSION_ID=\"24.04\"\nVERSION_CODENAME=noble\n": true,
		"ID=ubuntu\nVERSION_ID=\"22.04\"\nVERSION_CODENAME=jammy\n": true,
		"ID=debian\nVERSION_ID=\"12\"\nVERSION_CODENAME=bookworm\n": true,
		"ID=ubuntu\nVERSION_ID=\"20.04\"\n":                         false,
		"ID=rocky\nVERSION_ID=\"9.3\"\n":                            false,
		"PRETTY_NAME=\"Algo\"\nID=\"debian\"\nVERSION_ID=\"13\"\n":  true,
	}
	for texto, quiere := range casos {
		if d := leerDistro([]byte(texto)); d.Soportada() != quiere {
			t.Errorf("%q → %v, quería %v", texto, d.Soportada(), quiere)
		}
	}
	deb := scriptPaquetes(leerDistro([]byte("ID=debian\nVERSION_ID=12\nVERSION_CODENAME=bookworm\n")))
	if !strings.Contains(deb, "packages.sury.org/php/ bookworm main") || strings.Contains(deb, "ppa:ondrej") {
		t.Error("en Debian el repositorio de PHP es el de sury, con su nombre de versión")
	}
	ubu := scriptPaquetes(leerDistro([]byte("ID=ubuntu\nVERSION_ID=22.04\nVERSION_CODENAME=jammy\n")))
	for _, x := range []string{"set -euo pipefail", "ppa:ondrej/php", "php8.3-pgsql", "postgresql-16", "apt.postgresql.org.sh", "mupdf-tools", "poppler-utils"} {
		if !strings.Contains(ubu, x) {
			t.Errorf("al script de Ubuntu le falta %q", x)
		}
	}
}

func TestDominio(t *testing.T) {
	for entra, sale := range map[string]string{"": "", "Flowless.Ejemplo.com": "flowless.ejemplo.com", "https://a.b.co/": "a.b.co"} {
		if d, err := validarDominio(entra); err != nil || d != sale {
			t.Errorf("%q → %q %v", entra, d, err)
		}
	}
	for _, malo := range []string{"localhost", "10.0.0.15", "a b.com", "x.com:8080", "x.com/ruta"} {
		if _, err := validarDominio(malo); err == nil {
			t.Errorf("%q no es un dominio y pasó", malo)
		}
	}
}

func TestTareaDeWindowsEnUTF16(t *testing.T) {
	b := tareaXML(`C:\Flow & Co\flowless-install.exe`, `C:\Flow & Co`)
	if b[0] != 0xFF || b[1] != 0xFE || len(b)%2 != 0 {
		t.Fatal("schtasks quiere UTF-16 LE con su marca")
	}
	u := make([]uint16, (len(b)-2)/2)
	for i := range u {
		u[i] = uint16(b[2+2*i]) | uint16(b[3+2*i])<<8
	}
	s := string(utf16.Decode(u))
	for _, x := range []string{"<ExecutionTimeLimit>PT0S</ExecutionTimeLimit>", "<UserId>S-1-5-18</UserId>", "<BootTrigger>", `--servicios --base "C:\Flow &amp; Co"`, `C:\Flow &amp; Co\flowless-install.exe`} {
		if !strings.Contains(s, x) {
			t.Errorf("a la tarea le falta %q", x)
		}
	}
}

func TestCaddyfileDeProduccion(t *testing.T) {
	p := &Pila{Base: t.TempDir(), Prod: true}
	_ = os.MkdirAll(p.Ruta("config"), 0o755)
	leer := func() string { b, _ := os.ReadFile(p.Ruta("config", "Caddyfile")); return string(b) }

	if err := p.CaddyfileProd(Datos{Dominio: "flowless.ejemplo.com", CorreoTLS: "ti@ejemplo.com", PuertoWeb: 80}); err != nil {
		t.Fatal(err)
	}
	s := leer()
	if !strings.Contains(s, "\nflowless.ejemplo.com {") || !strings.Contains(s, "email ti@ejemplo.com") || strings.Contains(s, "auto_https off") || strings.Contains(s, "bind 127.0.0.1") {
		t.Fatalf("con dominio: HTTPS automático para todos:\n%s", s)
	}
	_ = p.CaddyfileProd(Datos{PuertoWeb: 8080})
	if s := leer(); !strings.Contains(s, "\n:8080 {") || !strings.Contains(s, "auto_https off") {
		t.Fatalf("sin dominio: HTTP en el puerto, para todas las interfaces:\n%s", s)
	}
}

func TestPasosDeProduccionEnOrden(t *testing.T) {
	m, _ := leerManifiesto(manifiestoJSON)
	for perfil, quiere := range map[string][]string{
		"prod-windows": {"sistema", "pila", "codigo", "base", "env", "composer", "npm", "migrar", "sembrar", "enlace", "compilar", "optimizar", "admin", "servicios", "aviso"},
		"prod-linux":   {"sistema", "paquetes", "usuario", "pila", "codigo", "base", "env", "composer", "npm", "migrar", "sembrar", "enlace", "compilar", "optimizar", "admin", "web", "https", "aviso"},
		"dev-windows":  {"pila", "codigo", "base", "env", "composer", "npm", "migrar", "sembrar", "enlace", "compilar", "admin", "servicios", "aviso"},
	} {
		e := &Estado{Datos: nuevosDatos()}
		e.Perfil, e.Base = perfil, t.TempDir()
		a := &App{Estado: e, Manifiesto: m}
		var got []string
		for _, p := range a.pasosDe(perfil) {
			got = append(got, p.clave)
		}
		if strings.Join(got, ",") != strings.Join(quiere, ",") {
			t.Errorf("%s:\n got %v\nwant %v", perfil, got, quiere)
		}
	}
}

func TestEjecutorDeLinuxCorreComoFlowless(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("solo en Linux")
	}
	m, _ := leerManifiesto(manifiestoJSON)
	e := &Estado{Datos: nuevosDatos()}
	e.Perfil, e.Base = "prod-linux", "/opt/flowless"
	ej := (&App{Estado: e, Manifiesto: m}).ejecutor()
	// Como root (el instalador) se baja a flowless; como flowless (el despliegue del CI/CD) ya lo es.
	quiere := ""
	if os.Geteuid() == 0 {
		quiere = "flowless"
	}
	if ej.usuario != quiere || ej.dir != filepath.Join("/opt/flowless", "instancia") {
		t.Fatalf("en Linux de producción los comandos corren como flowless en la instancia: %+v", ej)
	}
	if !contieneTexto(ej.env, "HOME=/opt/flowless/datos/home") {
		t.Errorf("sin HOME propio, composer y npm escriben en /root: %v", ej.env)
	}
}

func contieneTexto(l []string, v string) bool {
	for _, x := range l {
		if x == v {
			return true
		}
	}
	return false
}

func TestEnvDeProduccion(t *testing.T) {
	m, _ := leerManifiesto(manifiestoJSON)
	base := t.TempDir()
	inst := filepath.Join(base, "instancia")
	_ = os.MkdirAll(inst, 0o755)
	_ = os.WriteFile(filepath.Join(inst, ".env.example"), []byte("APP_ENV=local\nAPP_DEBUG=true\nMODSEEDER_AUTHOR=yo\n"), 0o644)
	e := &Estado{Datos: nuevosDatos()}
	e.Perfil, e.Base, e.Dominio, e.URL, e.PuertoDB = "prod-linux", base, "flowless.ejemplo.com", "https://flowless.ejemplo.com", 5432
	a := &App{Estado: e, Manifiesto: m}
	if err := a.escribirEnvProd(tarea(), "linux"); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(inst, ".env"))
	s := string(b)
	for _, x := range []string{"APP_ENV=production", "APP_DEBUG=false", "MODSEEDER_AUTHOR=\n", "APP_URL=https://flowless.ejemplo.com", "SESSION_SECURE_COOKIE=true", "CACHE_STORE=redis", "QUEUE_CONNECTION=database", "MAIL_MAILER=log"} {
		if !strings.Contains(s, x) {
			t.Errorf("al .env de producción le falta %q:\n%s", x, s)
		}
	}
}

func TestArchivosDeLinux(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("archivos de un servidor Linux")
	}
	p := &Pila{Base: "/opt/flowless", Prod: true, goos: "linux", goarch: "amd64"}
	n := sitioNginx(p.Instancia(), "")
	if !strings.Contains(n, "server_name _;") || !strings.Contains(n, "root /opt/flowless/instancia/public;") || !strings.Contains(n, "unix:/run/php/flowless.sock") {
		t.Errorf("nginx:\n%s", n)
	}
	if !strings.Contains(sitioNginx(p.Instancia(), "a.b.co"), "server_name a.b.co;") {
		t.Error("con dominio, server_name es el dominio (certbot lo busca ahí)")
	}
	u := unidadSystemd(p, "Cola", "queue:work")
	if !strings.Contains(u, "User=flowless") || !strings.Contains(u, "Restart=always") || !strings.Contains(u, "artisan queue:work") {
		t.Errorf("unidad:\n%s", u)
	}
	if f := poolFPM(p); !strings.Contains(f, "user = flowless") || !strings.Contains(f, "listen.owner = www-data") {
		t.Errorf("pool:\n%s", f)
	}
}

// Con FLOWLESS_SCRIPTS=<carpeta> deja los scripts de paquetes para probarlos en
// contenedores de verdad (sin systemd: la última línea de systemctl se quita ahí).
func TestEscribirScriptsDePaquetes(t *testing.T) {
	dir := os.Getenv("FLOWLESS_SCRIPTS")
	if dir == "" {
		t.Skip("solo con FLOWLESS_SCRIPTS")
	}
	for nombre, rel := range map[string]string{
		"ubuntu-22.04": "ID=ubuntu\nVERSION_ID=22.04\nVERSION_CODENAME=jammy\n",
		"ubuntu-24.04": "ID=ubuntu\nVERSION_ID=24.04\nVERSION_CODENAME=noble\n",
		"debian-12":    "ID=debian\nVERSION_ID=12\nVERSION_CODENAME=bookworm\n",
	} {
		_ = os.WriteFile(filepath.Join(dir, nombre+".sh"), []byte(scriptPaquetes(leerDistro([]byte(rel)))), 0o755)
	}
}

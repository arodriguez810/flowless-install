package main

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// La PILA NATIVA de Windows (spec §4.1): PHP, PostgreSQL, Caddy, Mailpit, Node,
// Git y Composer descargados en <base>\herramientas, sin instalar nada en el
// sistema salvo el runtime de Visual C++ (que firma Microsoft). Sin WSL, sin
// Docker, sin servicios de Windows: los procesos los cuida el supervisor.
//
//	<base>\herramientas\<clave>\<version>   cada pieza
//	<base>\datos\postgres                   la base de datos
//	<base>\config                           php.ini, Caddyfile, cacert.pem, bin\composer.bat
//	<base>\logs                             un .log por servicio
//	<base>\instancia                        el código de Flowless
//	<base>\descargas                        lo bajado (se puede borrar)

type Pieza struct {
	Clave   string   `json:"clave"`
	Nombre  string   `json:"nombre"`
	Version string   `json:"version"`
	URLs    []string `json:"urls"`
	Sha256  string   `json:"sha256"`
	Raiz    string   `json:"raiz"`
	Exe     string   `json:"exe"`
	Archivo string   `json:"archivo"` // si no es un .zip: se copia con este nombre
	// Sistemas: windows | linux-amd64 | linux-arm64 (vacío = todos).
	Sistemas []string `json:"sistemas"`
	SoloDev  bool     `json:"solo_dev"` // no va en un servidor de producción
}

// deAqui: la pieza es para este sistema (y esta arquitectura).
func (x Pieza) deAqui(goos, goarch string) bool {
	if len(x.Sistemas) == 0 {
		return true
	}
	for _, s := range x.Sistemas {
		if s == goos || s == goos+"-"+goarch {
			return true
		}
	}
	return false
}

type Manifiesto struct {
	Piezas       []Pieza `json:"piezas"`
	Certificados struct {
		URL       string `json:"url"`
		Sha256URL string `json:"sha256_url"`
	} `json:"certificados"`
	Vcredist struct {
		URL string `json:"url"`
	} `json:"vcredist"`
}

func leerManifiesto(b []byte) (*Manifiesto, error) {
	var m Manifiesto
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, err
	}
	for _, p := range m.Piezas {
		if p.Clave == "" || len(p.URLs) == 0 || len(p.Sha256) != 64 || p.Exe == "" {
			return nil, fmt.Errorf("pieza incompleta en el manifiesto: %q", p.Clave)
		}
	}
	return &m, nil
}

type Pila struct {
	Base string
	M    *Manifiesto
	// Prod: servidor de producción (sin Mailpit; PHP sin mostrar errores y con OPcache firme).
	Prod bool
	// goos/goarch: los de este equipo (se cambian en las pruebas).
	goos, goarch string
}

func (p *Pila) sistema() (string, string) {
	if p.goos != "" {
		return p.goos, p.goarch
	}
	return runtime.GOOS, runtime.GOARCH
}

// Piezas: las de este sistema y este tipo de instalación.
func (p *Pila) Piezas() []Pieza {
	goos, goarch := p.sistema()
	var out []Pieza
	for _, x := range p.M.Piezas {
		if x.deAqui(goos, goarch) && !(p.Prod && x.SoloDev) {
			out = append(out, x)
		}
	}
	return out
}

func (p *Pila) pieza(clave string) Pieza {
	for _, x := range p.Piezas() {
		if x.Clave == clave {
			return x
		}
	}
	return Pieza{}
}

func (p *Pila) Dir(clave string) string {
	x := p.pieza(clave)
	return filepath.Join(p.Base, "herramientas", clave, x.Version)
}

func (p *Pila) Exe(clave string) string {
	return filepath.Join(p.Dir(clave), filepath.FromSlash(strings.ReplaceAll(p.pieza(clave).Exe, `\`, "/")))
}

func (p *Pila) Ruta(partes ...string) string {
	return filepath.Join(append([]string{p.Base}, partes...)...)
}

func (p *Pila) Instancia() string { return p.Ruta("instancia") }

// Herramientas deja lista la pila (todo lo que falte; lo que ya está se salta).
func (p *Pila) Herramientas(t *Tarea) error {
	for _, d := range []string{"herramientas", "datos", "config", "logs", "descargas", filepath.Join("config", "bin")} {
		if err := os.MkdirAll(p.Ruta(d), 0o755); err != nil {
			return fmt.Errorf("no pude crear %s: %w", p.Ruta(d), err)
		}
	}
	windows := runtime.GOOS == "windows"
	if windows {
		if err := VCRedist(t, p.M.Vcredist.URL, p.Ruta("descargas")); err != nil {
			return err
		}
	}
	for _, x := range p.Piezas() {
		if _, err := os.Stat(p.Exe(x.Clave)); err == nil {
			t.Linea("✓ %s %s (ya está)", x.Nombre, x.Version)
			continue
		}
		t.Fase(fmt.Sprintf("Descargando %s %s", x.Nombre, x.Version))
		nombre := x.Archivo
		if nombre == "" {
			ext := ".zip"
			if strings.HasSuffix(x.URLs[0], ".tar.gz") {
				ext = ".tar.gz"
			}
			nombre = fmt.Sprintf("%s-%s%s", x.Clave, x.Version, ext)
		}
		archivo := p.Ruta("descargas", nombre)
		if err := Descargar(t, x.URLs, archivo, x.Sha256, nil); err != nil {
			return fmt.Errorf("%s: %w", x.Nombre, err)
		}
		dir := p.Dir(x.Clave)
		_ = os.RemoveAll(dir + ".parte")
		if x.Archivo != "" {
			if err := os.MkdirAll(dir+".parte", 0o755); err != nil {
				return err
			}
			if err := copiar(archivo, filepath.Join(dir+".parte", x.Archivo)); err != nil {
				return err
			}
		} else {
			t.Linea("Descomprimiendo %s…", x.Nombre)
			descomprimir := Descomprimir
			if strings.HasSuffix(archivo, ".tar.gz") {
				descomprimir = DescomprimirTarGz
			}
			if err := descomprimir(archivo, dir+".parte", x.Raiz); err != nil {
				return fmt.Errorf("%s: %w", x.Nombre, err)
			}
		}
		// Se renombra al final: una carpeta a medias nunca pasa por instalada.
		_ = os.RemoveAll(dir)
		if err := os.Rename(dir+".parte", dir); err != nil {
			return err
		}
		if _, err := os.Stat(p.Exe(x.Clave)); err != nil {
			return fmt.Errorf("%s se descomprimió pero no encuentro %s", x.Nombre, x.Exe)
		}
		t.Linea("✓ %s %s", x.Nombre, x.Version)
	}
	if !windows {
		// En Linux PHP, PostgreSQL y el servidor web vienen del gestor de paquetes,
		// con los certificados del sistema: aquí solo se traen Node y Composer.
		return nil
	}
	if err := p.Certificados(t); err != nil {
		return err
	}
	if err := p.PHPIni(); err != nil {
		return err
	}
	return p.Atajos()
}

// Certificados: PHP en Windows no usa los del sistema; se trae el paquete de
// curl.se y se compara con el sha256 que publica ahí mismo en ese momento.
func (p *Pila) Certificados(t *Tarea) error {
	destino := p.Ruta("config", "cacert.pem")
	if i, err := os.Stat(destino); err == nil && time.Since(i.ModTime()) < 90*24*time.Hour {
		return nil
	}
	t.Fase("Certificados raíz para HTTPS")
	cli := &http.Client{Timeout: 30 * time.Second}
	res, err := cli.Get(p.M.Certificados.Sha256URL)
	if err != nil {
		return fmt.Errorf("no pude leer el sha256 de los certificados: %w", err)
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
	res.Body.Close()
	sha := strings.Fields(string(b))
	if len(sha) == 0 || len(sha[0]) != 64 {
		return fmt.Errorf("curl.se no devolvió un sha256 válido para los certificados")
	}
	_ = os.Remove(destino)
	return Descargar(t, []string{p.M.Certificados.URL}, destino, sha[0], nil)
}

// PHPExtensiones: las que necesita Flowless (SystemRequirements::EXTENSIONES)
// más las útiles; solo se encienden las que la distribución trae como DLL (las
// demás vienen compiladas dentro de php.exe).
var PHPExtensiones = []string{"pdo_pgsql", "pgsql", "mbstring", "openssl", "fileinfo", "zip", "gd", "sodium", "curl", "intl", "exif", "bcmath", "sockets"}

func (p *Pila) PHPIni() error {
	php := p.Dir("php")
	ext := filepath.Join(php, "ext")
	var b strings.Builder
	b.WriteString("; Generado por Flowless Install: se reescribe al actualizar la pila.\n[PHP]\n")
	fmt.Fprintf(&b, "extension_dir = \"%s\"\n", ext)
	for _, e := range PHPExtensiones {
		if _, err := os.Stat(filepath.Join(ext, "php_"+e+".dll")); err == nil {
			fmt.Fprintf(&b, "extension=%s\n", e)
		}
	}
	if _, err := os.Stat(filepath.Join(ext, "php_opcache.dll")); err == nil {
		b.WriteString("zend_extension=opcache\n")
	}
	cert := p.Ruta("config", "cacert.pem")
	// En producción OPcache revisa los archivos cada 60 s (un despliegue reinicia
	// los procesos de PHP de todos modos); en desarrollo, en cada petición.
	revalidar := 0
	if p.Prod {
		revalidar = 60
	}
	fmt.Fprintf(&b, `memory_limit = 1024M
max_execution_time = 300
upload_max_filesize = 256M
post_max_size = 260M
max_input_vars = 10000
date.timezone = America/Santo_Domingo
display_errors = Off
log_errors = On
error_log = "%s"
curl.cainfo = "%s"
openssl.cafile = "%s"
realpath_cache_size = 16M
[opcache]
opcache.enable = 1
opcache.enable_cli = 0
opcache.memory_consumption = 256
opcache.max_accelerated_files = 40000
opcache.validate_timestamps = 1
opcache.revalidate_freq = %d
expose_php = Off
`, p.Ruta("logs", "php.log"), cert, cert, revalidar)
	return os.WriteFile(p.Ruta("config", "php.ini"), []byte(b.String()), 0o644)
}

// Atajos: composer.bat (php + composer.phar) para que `composer` exista en el PATH de la pila.
func (p *Pila) Atajos() error {
	bat := fmt.Sprintf("@echo off\r\n\"%s\" \"%s\" %%*\r\n", p.Exe("php"), p.Exe("composer"))
	return os.WriteFile(p.Ruta("config", "bin", "composer.bat"), []byte(bat), 0o755)
}

// Entorno: el de cada comando y servicio de la pila (PATH propio primero).
func (p *Pila) Entorno() []string {
	sep := string(os.PathListSeparator)
	rutas := []string{
		p.Ruta("config", "bin"),
		p.Dir("php"),
		p.Dir("node"),
		filepath.Join(p.Dir("git"), "cmd"),
		filepath.Join(p.Dir("postgres"), "bin"),
	}
	if goos, _ := p.sistema(); goos != "windows" {
		// Linux: PHP, git y PostgreSQL son del sistema; de la pila solo Node.
		rutas = []string{filepath.Join(p.Dir("node"), "bin")}
	}
	env := []string{
		"PATH=" + strings.Join(rutas, sep) + sep + os.Getenv("PATH"),
		"PHPRC=" + p.Ruta("config"),
		"COMPOSER_HOME=" + p.Ruta("datos", "composer"),
		"COMPOSER_ALLOW_SUPERUSER=1",
		"npm_config_cache=" + p.Ruta("datos", "npm"),
		"NODE_OPTIONS=--max-old-space-size=4096",
	}
	return env
}

// Comando de la pila: nombre absoluto para no depender del PATH del sistema.
func (p *Pila) PHP(args ...string) (string, []string) { return p.php(), args }

// php: el de la pila en Windows; en Linux el del sistema (php8.3 de los paquetes).
func (p *Pila) php() string {
	if goos, _ := p.sistema(); goos == "windows" {
		return p.Exe("php")
	}
	for _, c := range []string{"/usr/bin/php8.3", "/usr/bin/php"} {
		if _, err := os.Stat(c); err == nil {
			return c
		}
	}
	return "php"
}

func (p *Pila) Artisan(args ...string) (string, []string) {
	return p.php(), append([]string{"artisan"}, args...)
}

func (p *Pila) Composer(args ...string) (string, []string) {
	return p.php(), append([]string{p.Exe("composer")}, args...)
}

// npmCli: node + npm-cli.js (evita el npm.cmd, que necesita cmd.exe).
func (p *Pila) npmCli(args ...string) (string, []string) {
	cli := filepath.Join(p.Dir("node"), "node_modules", "npm", "bin", "npm-cli.js")
	if goos, _ := p.sistema(); goos != "windows" {
		cli = filepath.Join(p.Dir("node"), "lib", "node_modules", "npm", "bin", "npm-cli.js")
	}
	return p.Exe("node"), append([]string{cli}, args...)
}

func (p *Pila) pgBin(n string) string {
	ext := ""
	if runtime.GOOS == "windows" {
		ext = ".exe"
	}
	return filepath.Join(p.Dir("postgres"), "bin", n+ext)
}

func copiar(de, a string) error {
	in, err := os.Open(de)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(a)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func nombreEquipo() string {
	h, _ := os.Hostname()
	return h
}

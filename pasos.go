package main

import (
	"bufio"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ── Código ───────────────────────────────────────────────────────────────────

// Clonar trae el repositorio. El token (si es privado) viaja por variables de
// entorno del proceso (http.extraheader): no queda en la URL ni en .git/config.
// gitExe es el git que se usa: el de la pila en Windows nativo, el del sistema si no.
var gitExe = "git"

// envGit: el entorno de git (el de la pila en Windows nativo).
var envGit = func() []string { return os.Environ() }

func Clonar(t *Tarea, url, rama, destino, token string) error {
	if !regexp.MustCompile(`^https://`).MatchString(url) {
		return fmt.Errorf("la dirección del repositorio debe empezar con https://")
	}
	if _, err := os.Stat(filepath.Join(destino, "composer.json")); err == nil {
		t.Linea("La carpeta ya tiene una instancia de Flowless: no se clona otra vez.")
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(destino), 0o755); err != nil {
		return err
	}
	env := append(envGit(), "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		usuario := "x-access-token"
		if strings.Contains(url, "gitlab") {
			usuario = "oauth2"
		}
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraheader",
			"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+base64.StdEncoding.EncodeToString([]byte(usuario+":"+token)))
	}
	args := []string{"clone", "--progress", url, destino}
	if rama != "" {
		args = []string{"clone", "--progress", "--branch", rama, url, destino}
	}
	t.Fase("Clonando el repositorio")
	return t.Correr(filepath.Dir(destino), env, nil, 30*time.Minute, []string{token}, gitExe, args...)
}

// ── Configuración (.env) ─────────────────────────────────────────────────────

type Config struct {
	Modo         string `json:"modo"`
	Puerto       int    `json:"puerto"`
	URL          string `json:"url"`
	Boveda       string `json:"boveda"` // nueva | unirse
	BovedaClave  string `json:"boveda_clave"`
	Autor        string `json:"autor"` // default | <slug>
	Produccion   bool   `json:"produccion"`
	DBHost       string `json:"db_host"`
	DBPuerto     int    `json:"db_puerto"`
	DBNombre     string `json:"db_nombre"`
	DBUsuario    string `json:"db_usuario"`
	DBClave      string `json:"db_clave"`
	Sobrescribir bool   `json:"sobrescribir"`
	// Extra: variables que el perfil fija además de las de siempre (correo de
	// prueba, entorno…). Van al final y pisan a las de .env.example.
	Extra map[string]string `json:"-"`
}

// EscribirEnv genera el .env mínimo a partir de .env.example: llaves aleatorias,
// contraseña de base aleatoria (Docker) y la llave de la bóveda (nueva o la del
// equipo). Devuelve la llave de la bóveda si se generó una (para mostrarla UNA vez).
func EscribirEnv(dir string, c Config) (string, error) {
	destino := filepath.Join(dir, ".env")
	if _, err := os.Stat(destino); err == nil && !c.Sobrescribir {
		return "", fmt.Errorf("ya hay un .env en la carpeta: no se toca (marca «reemplazarlo» si de verdad quieres uno nuevo)")
	}
	// El .env compartido del equipo (si el repo lo trae) es la base: así la máquina
	// nueva hereda la llave de la bóveda y los ajustes del equipo. Si no, .env.example.
	base, equipo := envDelEquipo(dir)
	if base == nil {
		var err error
		if base, err = os.ReadFile(filepath.Join(dir, ".env.example")); err != nil {
			return "", fmt.Errorf("no encontré .env.example en la carpeta: ¿es una instancia de Flowless?")
		}
	}

	if c.Puerto == 0 {
		c.Puerto = 8080
	}
	if c.URL == "" {
		c.URL = fmt.Sprintf("http://localhost:%d", c.Puerto)
	}
	boveda := strings.TrimSpace(c.BovedaClave)
	if boveda == "" && equipo != "" {
		if k := valorEnv(base, "FLOWLESS_VAULT_KEY"); k != "" {
			c.Boveda, boveda = "unirse", k
		}
	}
	generada := ""
	if c.Boveda != "unirse" || boveda == "" {
		boveda = llave()
		generada = boveda
	}
	if !strings.HasPrefix(boveda, "base64:") {
		return "", fmt.Errorf("la llave de la bóveda empieza con base64: (cópiala completa del .env de tu equipo)")
	}
	autor := strings.TrimSpace(c.Autor)
	if autor == "" {
		autor = "default"
	}

	v := map[string]string{
		"APP_KEY":            llave(),
		"APP_URL":            c.URL,
		"APP_PORT":           fmt.Sprint(c.Puerto),
		"FLOWLESS_VAULT_KEY": boveda,
		"MODSEEDER_AUTHOR":   autor,
	}
	if c.Produccion {
		v["APP_ENV"], v["APP_DEBUG"], v["LOG_LEVEL"] = "production", "false", "warning"
	}
	if c.Modo == "nativo" {
		v["DB_HOST"] = def(c.DBHost, "127.0.0.1")
		v["DB_PORT"] = fmt.Sprint(defInt(c.DBPuerto, 5432))
		v["DB_DATABASE"] = def(c.DBNombre, "flowless")
		v["DB_USERNAME"] = def(c.DBUsuario, "flowless")
		v["DB_PASSWORD"] = c.DBClave
		// Sin Redis en Windows: sesión, caché y cola en la base.
		v["SESSION_DRIVER"], v["CACHE_STORE"], v["QUEUE_CONNECTION"] = "database", "database", "database"
	} else {
		v["DB_PASSWORD"] = texto(24)
		if uid, gid := os.Getuid(), os.Getgid(); uid >= 0 {
			v["HOST_UID"], v["HOST_GID"] = fmt.Sprint(uid), fmt.Sprint(gid)
		}
	}

	for k, val := range c.Extra {
		v[k] = val
	}

	var out strings.Builder
	vistos := map[string]bool{}
	sc := bufio.NewScanner(strings.NewReader(string(base)))
	for sc.Scan() {
		linea := sc.Text()
		if i := strings.Index(linea, "="); i > 0 && !strings.HasPrefix(strings.TrimSpace(linea), "#") {
			k := strings.TrimSpace(linea[:i])
			if val, ok := v[k]; ok {
				linea = k + "=" + comillas(val)
				vistos[k] = true
			}
		}
		out.WriteString(linea + "\n")
	}
	for k, val := range v {
		if !vistos[k] {
			out.WriteString(k + "=" + comillas(val) + "\n")
		}
	}
	if err := os.WriteFile(destino, []byte(out.String()), 0o600); err != nil {
		return "", err
	}
	return generada, nil
}

// EnvEquipo es donde el repo de esta organización guarda su .env compartido.
const EnvEquipo = "insumos/install/flowless"

// envDelEquipo devuelve el .env compartido si el repo lo trae y de verdad es un
// .env (no, por ejemplo, la página de error de una descarga).
func envDelEquipo(dir string) ([]byte, string) {
	ruta := filepath.Join(dir, filepath.FromSlash(EnvEquipo))
	b, err := os.ReadFile(ruta)
	if err != nil || !regexp.MustCompile(`(?m)^(APP_KEY|DB_CONNECTION|DB_DATABASE)=`).Match(b) {
		return nil, ""
	}
	return b, ruta
}

// valorEnv lee una variable de un .env ya cargado en memoria.
func valorEnv(b []byte, clave string) string {
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimRight(l, "\r")
		if strings.HasPrefix(l, clave+"=") {
			return strings.Trim(strings.TrimSpace(l[len(clave)+1:]), `"'`)
		}
	}
	return ""
}

func llave() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return "base64:" + base64.StdEncoding.EncodeToString(b)
}

func texto(n int) string {
	const letras = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	b := make([]byte, n)
	for i := range b {
		k, _ := rand.Int(rand.Reader, big.NewInt(int64(len(letras))))
		b[i] = letras[k.Int64()]
	}
	return string(b)
}

func comillas(s string) string {
	if strings.ContainsAny(s, " #\"'$") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func def(s, d string) string {
	if strings.TrimSpace(s) == "" {
		return d
	}
	return s
}

func defInt(n, d int) int {
	if n == 0 {
		return d
	}
	return n
}

// leerEnv devuelve una variable del .env de la instancia (para los pasos siguientes).
func leerEnv(dir, clave string) string {
	b, err := os.ReadFile(filepath.Join(dir, ".env"))
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, clave+"=") {
			return strings.Trim(strings.TrimSpace(l[len(clave)+1:]), `"`)
		}
	}
	return ""
}

// ── Levantar ─────────────────────────────────────────────────────────────────

type paso struct {
	clave, titulo string
	timeout       time.Duration
	opcional      string // clave de la opción que lo enciende ("" = siempre)
	tolerante     bool   // si falla, se sigue (con aviso)
	cmd           func(dir string) (string, []string)
}

// pasosLevantar: lo que primeravez.sh hacía, en orden y reanudable.
func pasosLevantar(modo string) []paso {
	if modo == "nativo" {
		art := func(a ...string) func(string) (string, []string) {
			return func(string) (string, []string) { return "php", append([]string{"artisan"}, a...) }
		}
		return []paso{
			{"composer", "Dependencias de PHP (composer install)", 30 * time.Minute, "", false, func(string) (string, []string) {
				return "composer", []string{"install", "--no-interaction", "--prefer-dist", "--optimize-autoloader", "--no-dev"}
			}},
			{"frontend", "Interfaz (npm install y npm run build)", 60 * time.Minute, "", false, npmBuild(false)},
			{"migrar", "Migraciones", 30 * time.Minute, "", false, art("migrate", "--force")},
			{"sembrar", "Configuración inicial (ModSeeder)", 30 * time.Minute, "", false, art("db:seed", "--force")},
			{"enlace", "Enlace de archivos públicos", 2 * time.Minute, "", true, art("storage:link")},
			{"recorte", "Modelo de recorte de fondo (178 MB)", 30 * time.Minute, "recorte", true, art("recorte:instalar")},
			{"swagger", "Visor de documentación de APIs", 10 * time.Minute, "swagger", true, art("api:instalar-swagger")},
		}
	}
	dc := func(a ...string) func(string) (string, []string) {
		return func(string) (string, []string) {
			return "docker", append([]string{"compose", "exec", "-T", "app"}, a...)
		}
	}
	return []paso{
		{"contenedores", "Contenedores (la primera vez construye la imagen: tarda)", 60 * time.Minute, "", false, func(string) (string, []string) {
			return "docker", []string{"compose", "up", "-d", "--build"}
		}},
		{"base", "Esperar a PostgreSQL", 5 * time.Minute, "", false, nil},                           // especial: espera
		{"permisos", "Permisos de las carpetas que escribe la app", 2 * time.Minute, "", true, nil}, // especial
		{"composer", "Dependencias de PHP (composer install)", 30 * time.Minute, "", false, dc("composer", "install", "--no-interaction", "--prefer-dist", "--optimize-autoloader")},
		{"frontend", "Interfaz (npm install y npm run build)", 60 * time.Minute, "", false, npmBuild(true)},
		{"migrar", "Migraciones", 30 * time.Minute, "", false, dc("php", "artisan", "migrate", "--force")},
		{"sembrar", "Configuración inicial (ModSeeder)", 30 * time.Minute, "", false, dc("php", "artisan", "db:seed", "--force")},
		{"enlace", "Enlace de archivos públicos", 2 * time.Minute, "", true, dc("php", "artisan", "storage:link")},
		{"recorte", "Modelo de recorte de fondo (178 MB)", 30 * time.Minute, "recorte", true, dc("php", "artisan", "recorte:instalar")},
		{"swagger", "Visor de documentación de APIs", 10 * time.Minute, "swagger", true, dc("php", "artisan", "api:instalar-swagger")},
	}
}

func npmBuild(docker bool) func(string) (string, []string) {
	return func(string) (string, []string) {
		if docker {
			return "docker", []string{"compose", "exec", "-T", "app", "sh", "-c", "npm install && npm run build"}
		}
		if sistema() == "windows" {
			return "cmd", []string{"/C", "npm install && npm run build"}
		}
		return "sh", []string{"-c", "npm install && npm run build"}
	}
}

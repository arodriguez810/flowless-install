package main

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"
)

// CI/CD DE LA MANO (spec §8.4, fase 6/7). Desde el panel de un servidor:
//
//  1. Repositorio PRIVADO en GitHub con el código instalado (lo crea o usa uno vacío).
//  2. Un workflow «Desplegar en producción» que corre EN EL SERVIDOR (runner propio).
//  3. El runner, registrado como servicio del sistema.
//  4. Una primera corrida, seguida en vivo.
//
// El despliegue lo hace este mismo programa (`--desplegar`): trae el código con el
// token TEMPORAL del job (nunca queda una credencial en el servidor), pone la app en
// mantenimiento, instala dependencias, compila, migra, fija las cachés y reinicia.
//
// El token de GitHub de la persona solo vive en memoria mientras se configura.

const (
	etiquetaRunner = "flowless-produccion"
	archivoFlujo   = "desplegar-produccion.yml"
	apiGitHub      = "https://api.github.com"
)

type GitHub struct {
	Token string
	API   string
	cli   *http.Client
}

func nuevoGitHub(token string) *GitHub {
	return &GitHub{Token: strings.TrimSpace(token), API: apiGitHub, cli: &http.Client{Timeout: 30 * time.Second}}
}

// pedir llama al API; los errores salen en palabras (nunca el cuerpo crudo).
func (g *GitHub) pedir(metodo, ruta string, cuerpo, salida any) (int, error) {
	var body io.Reader
	if cuerpo != nil {
		b, _ := json.Marshal(cuerpo)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(metodo, g.API+ruta, body)
	if err != nil {
		return 0, err
	}
	req.Header.Set("Authorization", "Bearer "+g.Token)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "flowless-install")
	if cuerpo != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := g.cli.Do(req)
	if err != nil {
		return 0, fmt.Errorf("no pude hablar con GitHub: %w", err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 4<<20))
	if res.StatusCode >= 300 {
		var e struct {
			Message string `json:"message"`
		}
		_ = json.Unmarshal(b, &e)
		switch res.StatusCode {
		case 401:
			return res.StatusCode, fmt.Errorf("GitHub no acepta ese token (¿venció o se copió incompleto?)")
		case 403:
			return res.StatusCode, fmt.Errorf("al token le faltan permisos: necesita «repo» y «workflow» (%s)", e.Message)
		case 404:
			return res.StatusCode, fmt.Errorf("GitHub no encuentra %s (o el token no tiene acceso)", ruta)
		}
		return res.StatusCode, fmt.Errorf("GitHub respondió %d: %s", res.StatusCode, e.Message)
	}
	if salida != nil && len(b) > 0 {
		if err := json.Unmarshal(b, salida); err != nil {
			return res.StatusCode, fmt.Errorf("GitHub respondió algo que no entiendo: %w", err)
		}
	}
	return res.StatusCode, nil
}

var reRepo = regexp.MustCompile(`^[A-Za-z0-9-]{1,39}/[A-Za-z0-9._-]{1,100}$`)

// partirRepo acepta «dueño/nombre» o la URL del repositorio.
func partirRepo(s string) (string, string, error) {
	s = strings.TrimSpace(s)
	s = strings.TrimSuffix(strings.TrimSuffix(s, "/"), ".git")
	s = strings.TrimPrefix(strings.TrimPrefix(s, "https://github.com/"), "http://github.com/")
	if !reRepo.MatchString(s) {
		return "", "", fmt.Errorf("escribe el repositorio como dueño/nombre (ejemplo: miempresa/flowless)")
	}
	d, n, _ := strings.Cut(s, "/")
	return d, n, nil
}

// ── El workflow ─────────────────────────────────────────────────────────────

func contenidoFlujo(base, rama, goos string) string {
	// La ruta es la del SERVIDOR destino (goos), no la de quien arma el flujo.
	exe := strings.TrimRight(base, "/") + "/flowless-install"
	run := fmt.Sprintf(`"%s" --desplegar --base "%s" --rama "%s"`, exe, base, rama)
	shell := "bash"
	if goos == "windows" {
		exe = strings.TrimRight(base, `\`) + `\flowless-install.exe`
		run = fmt.Sprintf(`"%s" --desplegar --base "%s" --rama "%s"`, exe, base, rama)
		shell = "cmd"
	}
	return `# Generado por Flowless Install: despliega en el servidor con cada push a «` + rama + `».
# Corre en el runner propio del servidor (etiqueta ` + etiquetaRunner + `). El código se trae
# con el token temporal de este job: en el servidor no queda ninguna credencial.
name: Desplegar en producción

on:
  push:
    branches: [` + rama + `]
  workflow_dispatch:

permissions:
  contents: read

concurrency:
  group: produccion
  cancel-in-progress: false

jobs:
  desplegar:
    runs-on: [self-hosted, ` + etiquetaRunner + `]
    timeout-minutes: 90
    steps:
      - name: Desplegar
        shell: ` + shell + `
        env:
          FLOWLESS_GIT_TOKEN: ${{ secrets.GITHUB_TOKEN }}
        run: ` + run + `
`
}

// ── Configurar (desde el panel) ─────────────────────────────────────────────

type PedidoCICD struct {
	Token string `json:"token"` // solo en memoria: nunca se guarda
	Repo  string `json:"repo"`
	Rama  string `json:"rama"`
	Crear bool   `json:"crear"`
}

func (a *App) git() string {
	if runtime.GOOS == "windows" {
		return a.pila().Exe("git")
	}
	return "git"
}

// gitCon: git con el token como cabecera (en el ENTORNO del proceso, nunca en la URL ni en .git/config).
func (a *App) gitCon(t *Tarea, dir, token string, timeout time.Duration, args ...string) error {
	env := append(os.Environ(), a.pila().Entorno()...)
	env = append(env, "GIT_TERMINAL_PROMPT=0")
	if token != "" {
		env = append(env, "GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraheader",
			"GIT_CONFIG_VALUE_0=AUTHORIZATION: basic "+base64.StdEncoding.EncodeToString([]byte("x-access-token:"+token)))
	}
	full := append([]string{"-c", "safe.directory=*", "-c", "user.name=Flowless Install", "-c", "user.email=flowless-install@localhost"}, args...)
	return t.Correr(dir, env, nil, timeout, []string{token}, a.git(), full...)
}

func (a *App) ConfigurarCICD(t *Tarea, in PedidoCICD) error {
	d := a.Estado.Copia()
	if !esProd(d.Perfil) || !d.Instalado {
		return fmt.Errorf("el CI/CD se arma sobre un servidor de producción ya instalado")
	}
	if !esAdministrador() {
		return fmt.Errorf("abre este programa como administrador (Windows) o con sudo (Linux): hay que registrar un servicio")
	}
	duenio, nombre, err := partirRepo(in.Repo)
	if err != nil {
		return err
	}
	rama := def(strings.TrimSpace(in.Rama), "main")
	g := nuevoGitHub(in.Token)
	p := a.pila()
	inst := p.Instancia()

	// 1. ¿Quién es y el repositorio?
	t.Fase("Cuenta y repositorio de GitHub")
	var yo struct {
		Login string `json:"login"`
	}
	if _, err := g.pedir("GET", "/user", nil, &yo); err != nil {
		return err
	}
	t.Linea("Token de %s.", yo.Login)
	var repo struct {
		Private bool   `json:"private"`
		HTMLURL string `json:"html_url"`
		Size    int    `json:"size"`
	}
	ruta := "/repos/" + duenio + "/" + nombre
	estado, err := g.pedir("GET", ruta, nil, &repo)
	switch {
	case estado == 404 && in.Crear:
		crear := "/user/repos"
		if !strings.EqualFold(duenio, yo.Login) {
			crear = "/orgs/" + duenio + "/repos"
		}
		if _, err := g.pedir("POST", crear, map[string]any{"name": nombre, "private": true, "description": "Instancia de Flowless (Flowless Install)"}, &repo); err != nil {
			return err
		}
		t.Linea("Repositorio privado creado: %s", repo.HTMLURL)
	case err != nil:
		if estado == 404 {
			return fmt.Errorf("no existe %s/%s: marca «Crearlo» o escribe uno que exista", duenio, nombre)
		}
		return err
	case !repo.Private:
		return fmt.Errorf("%s es PÚBLICO: el código de tu instancia no debe quedar a la vista. Usa uno privado", repo.HTMLURL)
	default:
		t.Linea("Se usa %s.", repo.HTMLURL)
	}

	// 2. El código al repositorio, con el workflow.
	t.Fase("Código y workflow al repositorio")
	if _, err := os.Stat(filepath.Join(inst, ".git")); err != nil {
		if err := a.gitCon(t, inst, "", time.Minute, "init", "-b", rama); err != nil {
			return err
		}
	}
	if exec.Command(a.git(), "-C", inst, "-c", "safe.directory=*", "check-ignore", "-q", ".env").Run() != nil {
		f, err := os.OpenFile(filepath.Join(inst, ".gitignore"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return err
		}
		_, _ = f.WriteString("\n# Flowless Install: nunca al repositorio\n.env\n/vendor\n/node_modules\n/public/build\n/public/hot\n/public/storage\n")
		_ = f.Close()
		t.Linea(".gitignore: se agregó .env (y lo generado) para que nunca suba.")
	}
	flujo := filepath.Join(inst, ".github", "workflows", archivoFlujo)
	if err := os.MkdirAll(filepath.Dir(flujo), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(flujo, []byte(contenidoFlujo(d.Base, rama, runtime.GOOS)), 0o644); err != nil {
		return err
	}
	if err := a.gitCon(t, inst, "", 5*time.Minute, "add", "-A"); err != nil {
		return err
	}
	if out, _ := exec.Command(a.git(), "-C", inst, "-c", "safe.directory=*", "status", "--porcelain").Output(); len(bytes.TrimSpace(out)) > 0 {
		if err := a.gitCon(t, inst, "", 5*time.Minute, "commit", "-q", "-m", "Instancia de Flowless y despliegue a producción (Flowless Install)"); err != nil {
			return err
		}
	}
	_ = exec.Command(a.git(), "-C", inst, "-c", "safe.directory=*", "remote", "remove", "origin").Run()
	if err := a.gitCon(t, inst, "", time.Minute, "remote", "add", "origin", "https://github.com/"+duenio+"/"+nombre+".git"); err != nil {
		return err
	}
	if err := a.gitCon(t, inst, g.Token, 30*time.Minute, "push", "-u", "origin", "HEAD:refs/heads/"+rama); err != nil {
		return fmt.Errorf("no pude subir el código (si el repositorio ya tenía otra historia, usa uno vacío): %w", err)
	}
	if runtime.GOOS == "linux" {
		_ = t.Correr(inst, nil, nil, 5*time.Minute, nil, "chown", "-R", usuarioLinux+":"+usuarioLinux, filepath.Join(inst, ".git"), filepath.Join(inst, ".github"), filepath.Join(inst, ".gitignore"))
	}

	// 3. El runner en este servidor.
	if err := a.instalarRunner(t, g, duenio, nombre); err != nil {
		return err
	}
	a.Estado.Cambiar(func(s *Estado) { s.CICDRepo, s.CICDRama = duenio+"/"+nombre, rama })

	// 4. Primera corrida, en vivo.
	return a.primeraCorrida(t, g, duenio, nombre, rama)
}

// ── El runner ───────────────────────────────────────────────────────────────

type liberacionRunner struct {
	Tag    string `json:"tag_name"`
	Body   string `json:"body"`
	Assets []struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

// paqueteRunner: el archivo del runner para este sistema y su sha256, leído de
// las notas de la versión de GitHub (<!-- BEGIN SHA linux-x64 -->…).
func paqueteRunner(l liberacionRunner, goos, goarch string) (url, sha string, err error) {
	so := map[string]string{"windows": "win", "linux": "linux", "darwin": "osx"}[goos]
	arq := map[string]string{"amd64": "x64", "arm64": "arm64"}[goarch]
	clave := so + "-" + arq
	m := regexp.MustCompile(`<!-- BEGIN SHA ` + regexp.QuoteMeta(clave) + ` -->([0-9a-f]{64})<!-- END SHA`).FindStringSubmatch(l.Body)
	if m == nil {
		return "", "", fmt.Errorf("GitHub no publica el sha256 del runner para %s: no se instala sin comprobarlo", clave)
	}
	for _, a := range l.Assets {
		if strings.HasPrefix(a.Name, "actions-runner-"+clave+"-") && (strings.HasSuffix(a.Name, ".zip") || strings.HasSuffix(a.Name, ".tar.gz")) {
			return a.URL, m[1], nil
		}
	}
	return "", "", fmt.Errorf("no encuentro el runner de GitHub para %s", clave)
}

func (a *App) instalarRunner(t *Tarea, g *GitHub, duenio, nombre string) error {
	p := a.pila()
	dir := p.Ruta("runner")
	t.Fase("Runner de GitHub en este servidor")
	if _, err := os.Stat(filepath.Join(dir, ".runner")); err == nil {
		t.Linea("Ya hay un runner configurado en %s: se reemplaza por uno de %s/%s.", dir, duenio, nombre)
		a.quitarServicioRunner(t, dir)
	}
	var l liberacionRunner
	if _, err := (&GitHub{API: apiGitHub, cli: g.cli, Token: g.Token}).pedir("GET", "/repos/actions/runner/releases/latest", nil, &l); err != nil {
		return err
	}
	url, sha, err := paqueteRunner(l, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	archivo := p.Ruta("descargas", filepath.Base(url))
	if err := Descargar(t, []string{url}, archivo, sha, nil); err != nil {
		return err
	}
	_ = os.RemoveAll(dir)
	if strings.HasSuffix(archivo, ".zip") {
		err = Descomprimir(archivo, dir, "")
	} else {
		err = DescomprimirTarGz(archivo, dir, "")
	}
	if err != nil {
		return err
	}
	var reg struct {
		Token string `json:"token"`
	}
	if _, err := g.pedir("POST", "/repos/"+duenio+"/"+nombre+"/actions/runners/registration-token", nil, &reg); err != nil {
		return err
	}
	nombreRunner := strings.ToLower(regexp.MustCompile(`[^A-Za-z0-9-]`).ReplaceAllString(nombreEquipo(), "-")) + "-flowless"
	conf := []string{"--unattended", "--url", "https://github.com/" + duenio + "/" + nombre, "--token", reg.Token,
		"--name", nombreRunner, "--labels", etiquetaRunner, "--work", "_work", "--replace"}
	ocultar := []string{reg.Token}
	if runtime.GOOS == "windows" {
		// Como SYSTEM: el despliegue reinicia la tarea «Flowless», que pide administrador.
		conf = append(conf, "--runasservice", "--windowslogonaccount", `NT AUTHORITY\SYSTEM`)
		return t.Correr(dir, nil, nil, 10*time.Minute, ocultar, "cmd.exe", append([]string{"/c", "config.cmd"}, conf...)...)
	}
	// Linux: dependencias como root, el runner como «flowless», servicio de systemd.
	if err := t.Correr(dir, nil, nil, 15*time.Minute, nil, "bash", "bin/installdependencies.sh"); err != nil {
		t.Linea("⚠ Las dependencias del runner no se instalaron solas (%v): se sigue.", err)
	}
	if err := t.Correr(dir, nil, nil, 2*time.Minute, nil, "chown", "-R", usuarioLinux+":"+usuarioLinux, dir); err != nil {
		return err
	}
	if err := t.Correr(dir, nil, nil, 10*time.Minute, ocultar, "runuser", append([]string{"-u", usuarioLinux, "--", "./config.sh"}, conf...)...); err != nil {
		return err
	}
	// Lo único que el despliegue hace como root: reiniciar los servicios de Flowless.
	regla := fmt.Sprintf("# Flowless Install: el despliegue reinicia PHP, la cola y las tareas.\n%s ALL=(root) NOPASSWD: /usr/bin/systemctl restart %s\n", usuarioLinux, strings.Join(serviciosReinicioLinux, " "))
	if err := os.WriteFile("/etc/sudoers.d/flowless-despliegue", []byte(regla), 0o440); err != nil {
		return err
	}
	if err := t.Correr(dir, nil, nil, time.Minute, nil, "./svc.sh", "install", usuarioLinux); err != nil {
		return err
	}
	return t.Correr(dir, nil, nil, time.Minute, nil, "./svc.sh", "start")
}

var serviciosReinicioLinux = []string{"php" + phpLinux + "-fpm", "flowless-queue", "flowless-scheduler"}

func (a *App) quitarServicioRunner(t *Tarea, dir string) {
	if runtime.GOOS == "windows" {
		// El servicio se llama actions.runner.<dueño>-<repo>.<nombre>: se busca por el prefijo.
		_ = t.Correr(dir, nil, nil, time.Minute, nil, "powershell", "-NoProfile", "-NonInteractive", "-Command",
			"Get-Service actions.runner.* | Where-Object { $_.BinaryPathName -like '*"+strings.ReplaceAll(dir, "'", "''")+"*' } | ForEach-Object { Stop-Service $_.Name -Force; sc.exe delete $_.Name }")
		return
	}
	_ = t.Correr(dir, nil, nil, time.Minute, nil, "./svc.sh", "stop")
	_ = t.Correr(dir, nil, nil, time.Minute, nil, "./svc.sh", "uninstall")
}

// ── Primera corrida ─────────────────────────────────────────────────────────

type corrida struct {
	ID         int64  `json:"id"`
	Status     string `json:"status"`
	Conclusion string `json:"conclusion"`
	HTMLURL    string `json:"html_url"`
	Creada     string `json:"created_at"`
}

func (a *App) primeraCorrida(t *Tarea, g *GitHub, duenio, nombre, rama string) error {
	t.Fase("Primera corrida del despliegue")
	base := "/repos/" + duenio + "/" + nombre + "/actions/workflows/" + archivoFlujo
	desde := time.Now().Add(-time.Minute)
	// El push ya la dispara; si GitHub no la creó (workflow recién subido), se lanza a mano.
	var ultima corrida
	for i := 0; i < 12; i++ {
		var lista struct {
			Runs []corrida `json:"workflow_runs"`
		}
		if _, err := g.pedir("GET", base+"/runs?per_page=1", nil, &lista); err == nil && len(lista.Runs) > 0 {
			if c, err := time.Parse(time.RFC3339, lista.Runs[0].Creada); err == nil && c.After(desde) {
				ultima = lista.Runs[0]
				break
			}
		}
		if i == 4 {
			_, _ = g.pedir("POST", base+"/dispatches", map[string]any{"ref": rama}, nil)
		}
		time.Sleep(5 * time.Second)
	}
	if ultima.ID == 0 {
		t.Linea("GitHub todavía no muestra la corrida. Mírala en https://github.com/%s/%s/actions", duenio, nombre)
		return nil
	}
	t.Linea("Corrida: %s", ultima.HTMLURL)
	visto := ""
	for limite := time.Now().Add(90 * time.Minute); time.Now().Before(limite); time.Sleep(10 * time.Second) {
		var c corrida
		if _, err := g.pedir("GET", "/repos/"+duenio+"/"+nombre+"/actions/runs/"+fmt.Sprint(ultima.ID), nil, &c); err != nil {
			continue
		}
		if c.Status != visto {
			visto = c.Status
			t.Linea("Estado: %s", map[string]string{"queued": "en cola (esperando al runner)", "in_progress": "desplegando…", "completed": "terminada"}[c.Status])
		}
		if c.Status == "completed" {
			if c.Conclusion != "success" {
				return fmt.Errorf("el despliegue terminó «%s»: el detalle está en %s", c.Conclusion, c.HTMLURL)
			}
			t.Linea("✓ Despliegue correcto. Desde ahora, cada push a «%s» se publica solo.", rama)
			return nil
		}
	}
	return fmt.Errorf("la corrida sigue sin terminar: mírala en %s", ultima.HTMLURL)
}

// ── Desplegar (lo corre el workflow en el servidor) ─────────────────────────

// Desplegar: trae la rama con el token del job, mantenimiento, dependencias,
// interfaz, migraciones, cachés y reinicio. La salida va a la consola del job.
func Desplegar(base, rama string, m *Manifiesto) error {
	d, err := leerConfigServicio(base)
	if err != nil {
		return err
	}
	d.Instalado = true
	a := &App{Estado: &Estado{Datos: d}, Manifiesto: m}
	p := a.pila()
	inst := p.Instancia()
	e := a.ejecutor()
	t := &Tarea{Pct: -1, Eco: os.Stdout}
	token := os.Getenv("FLOWLESS_GIT_TOKEN")
	if token == "" {
		return fmt.Errorf("falta FLOWLESS_GIT_TOKEN (el workflow lo pasa con secrets.GITHUB_TOKEN)")
	}
	rama = def(rama, "main")

	t.Fase("Trayendo «" + rama + "»")
	if err := a.gitCon(t, inst, token, 15*time.Minute, "fetch", "--depth=50", "origin", rama); err != nil {
		return err
	}
	art := func(args ...string) error {
		n, as := p.Artisan(args...)
		return e.correr(t, 30*time.Minute, nil, nil, n, as...)
	}
	_ = art("down", "--retry=15")
	defer func() { _ = art("up") }()
	if err := a.gitCon(t, inst, "", 5*time.Minute, "reset", "--hard", "FETCH_HEAD"); err != nil {
		return err
	}
	pasos := []struct {
		titulo string
		fn     func() error
	}{
		{"Dependencias de PHP", func() error {
			n, as := p.Composer("install", "--no-interaction", "--prefer-dist", "--optimize-autoloader", "--no-progress", "--no-dev")
			return e.correr(t, 40*time.Minute, nil, nil, n, as...)
		}},
		{"Dependencias de la interfaz", func() error {
			n, as := p.npmCli("ci", "--no-audit", "--no-fund")
			return e.correr(t, 40*time.Minute, nil, nil, n, as...)
		}},
		{"Interfaz compilada", func() error {
			n, as := p.npmCli("run", "build")
			return e.correr(t, 90*time.Minute, nil, nil, n, as...)
		}},
		{"Migraciones", func() error { return art("migrate", "--force") }},
		{"Cachés", func() error { return a.optimizar(t) }},
		{"Reinicio de PHP, la cola y las tareas", func() error {
			if d.Perfil == "prod-linux" {
				args := append([]string{"-n", "/usr/bin/systemctl", "restart"}, serviciosReinicioLinux...)
				if os.Geteuid() == 0 {
					return t.Correr("/", nil, nil, 2*time.Minute, nil, "/usr/bin/systemctl", args[2:]...)
				}
				return t.Correr("/", nil, nil, 2*time.Minute, nil, "sudo", args...)
			}
			return tareaWindowsAccion("reiniciar")
		}},
	}
	for _, x := range pasos {
		t.Fase(x.titulo)
		if err := x.fn(); err != nil {
			return fmt.Errorf("%s: %w", x.titulo, err)
		}
	}
	t.Linea("✓ Desplegado.")
	return nil
}

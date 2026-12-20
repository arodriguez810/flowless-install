package main

import (
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestVersiones(t *testing.T) {
	casos := []struct {
		otra, actual string
		nueva        bool
	}{
		{"v0.2.3", "0.2.2", true}, {"v0.2.2", "0.2.2", false}, {"v0.2.10", "0.2.9", true},
		{"v0.3.0", "0.2.99", true}, {"v1.0.0", "0.9.9", true}, {"v0.2.1", "0.2.2", false},
		{"v0.2.3-rc1", "0.2.2", true},
	}
	for _, c := range casos {
		if EsMasNueva(c.otra, c.actual) != c.nueva {
			t.Errorf("EsMasNueva(%q, %q) debió ser %v", c.otra, c.actual, c.nueva)
		}
	}
}

// Los nombres tienen que ser EXACTAMENTE los que publica .github/workflows/compilar.yml.
func TestNombresComoLosPublicaElFlujo(t *testing.T) {
	flujo, err := os.ReadFile(".github/workflows/compilar.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range [][2]string{{"windows", "amd64"}, {"windows", "arm64"}, {"linux", "amd64"}, {"linux", "arm64"}, {"darwin", "arm64"}, {"darwin", "amd64"}} {
		n := NombreDelEjecutable(p[0], p[1])
		if !strings.Contains(string(flujo), n) {
			t.Errorf("%s/%s → %s, que el flujo no publica", p[0], p[1], n)
		}
	}
}

func TestShaPublicadoYReemplazo(t *testing.T) {
	nuevo := []byte("ejecutable nuevo")
	h := sha256.Sum256(nuevo)
	nombre := NombreDelEjecutable(runtime.GOOS, runtime.GOARCH)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/" + RepoPublico + "/releases/latest":
			_, _ = w.Write([]byte(`{"tag_name":"v9.9.9"}`))
		case "/" + RepoPublico + "/releases/download/v9.9.9/SHA256SUMS.txt":
			_, _ = w.Write([]byte("0000000000000000000000000000000000000000000000000000000000000000  otro\n" + hex.EncodeToString(h[:]) + "  " + nombre + "\n"))
		case "/" + RepoPublico + "/releases/download/v9.9.9/" + nombre:
			_, _ = w.Write(nuevo)
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	apiVersiones, descargasGitHub = srv.URL, srv.URL
	defer func() { apiVersiones, descargasGitHub = "https://api.github.com", "https://github.com" }()

	tag, err := UltimaVersion()
	if err != nil || tag != "v9.9.9" {
		t.Fatalf("UltimaVersion: %q %v", tag, err)
	}
	sha, err := shaPublicado(tag, nombre)
	if err != nil || sha != hex.EncodeToString(h[:]) {
		t.Fatalf("shaPublicado: %q %v", sha, err)
	}

	// El reemplazo deja el nuevo en su lugar (en Windows, el viejo como .anterior).
	dir := t.TempDir()
	exe := filepath.Join(dir, nombre)
	_ = os.WriteFile(exe, []byte("viejo"), 0o755)
	t2 := &Tarea{Pct: -1}
	if err := bajar(t2, descargasGitHub+"/"+RepoPublico+"/releases/download/"+tag+"/"+nombre, exe+".nuevo", sha, nil); err != nil {
		t.Fatal(err)
	}
	if err := Reemplazar(exe, exe+".nuevo"); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(exe); string(b) != string(nuevo) {
		t.Fatalf("quedó %q", b)
	}
	limpiarVersionAnterior(exe)
	if _, err := os.Stat(exe + ".anterior"); err == nil {
		t.Fatal("la copia anterior debió borrarse")
	}

	// Un archivo que no coincide con su sha256 nunca reemplaza al que funciona.
	if err := bajar(t2, descargasGitHub+"/"+RepoPublico+"/releases/download/"+tag+"/"+nombre, exe+".nuevo", strings.Repeat("b", 64), nil); err == nil {
		t.Fatal("debió rechazar un sha256 distinto")
	}
}

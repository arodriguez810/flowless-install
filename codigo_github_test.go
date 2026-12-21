package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// derivar: la MISMA derivación que CodigoPublicado (PHP) y publicar-codigo.sh (openssl).
func derivar(llave []byte, commit string) Llave {
	m := func(s string) string {
		h := hmac.New(sha256.New, llave)
		h.Write([]byte(s))
		return hex.EncodeToString(h.Sum(nil))
	}
	return Llave{Commit: commit, Cifrar: m("cifrar:" + commit), Firmar: m("firmar:" + commit), IV: m("iv:" + commit)[:32]}
}

// Vector fijo calculado con openssl (como el script de publicación): si cambia la
// derivación de un lado y no del otro, esto falla.
func TestDerivacionComoOpenssl(t *testing.T) {
	llave, _ := hex.DecodeString(strings.Repeat("ab", 32))
	l := derivar(llave, "0e6594c13ca76f478021dd6723ca3403fcb75cfb")
	if l.Cifrar != vectorCifrar || l.IV != vectorIV {
		t.Fatalf("derivación distinta a openssl: %s %s", l.Cifrar, l.IV)
	}
}

func TestCodigoDesdeGitHubCifrado(t *testing.T) {
	llave, _ := hex.DecodeString(strings.Repeat("ab", 32))
	commit := "0e6594c13ca76f478021dd6723ca3403fcb75cfb"
	l := derivar(llave, commit)

	// Un .zip de verdad, cifrado como lo publica GitHub Actions.
	dir := t.TempDir()
	plano := []byte("PK\x05\x06" + strings.Repeat("\x00", 18)) // zip vacío válido
	k, _ := hex.DecodeString(l.Cifrar)
	iv, _ := hex.DecodeString(l.IV)
	b, _ := aes.NewCipher(k)
	cif := make([]byte, len(plano))
	cipher.NewCTR(b, iv).XORKeyStream(cif, plano)
	kf, _ := hex.DecodeString(l.Firmar)
	hm := hmac.New(sha256.New, kf)
	hm.Write(cif)
	shaPlano := sha256.Sum256(plano)
	shaCif := sha256.Sum256(cif)
	manifiesto := `{"commit":"` + commit + `","sha256":"` + hex.EncodeToString(shaPlano[:]) + `","peso":22,"sha256_cifrado":"` + hex.EncodeToString(shaCif[:]) + `","peso_cifrado":22,"firma":"` + hex.EncodeToString(hm.Sum(nil)) + `"}`

	var listo atomic.Bool
	var pidioLlave atomic.Int32
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/codigo/ultimo.json") && !listo.Load():
			listo.Store(true) // la primera vez todavía no está publicado
			w.WriteHeader(404)
		case strings.HasSuffix(r.URL.Path, "/codigo/ultimo.json"):
			_, _ = w.Write([]byte(manifiesto))
		case strings.HasSuffix(r.URL.Path, "/codigo/flowless-"+commit+".cifrado"):
			_, _ = w.Write(cif)
		default:
			w.WriteHeader(404)
		}
	}))
	defer gh.Close()
	origen := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/instalacion/v1/codigo/llave" && r.URL.Query().Get("commit") == commit && r.Header.Get("Authorization") == "Bearer fis_1" {
			pidioLlave.Add(1)
			_, _ = w.Write([]byte(`{"llave":{"commit":"` + commit + `","cifrar":"` + l.Cifrar + `","firmar":"` + l.Firmar + `","iv":"` + l.IV + `"}}`))
			return
		}
		w.WriteHeader(404) // el origen NO sirve el código
	}))
	defer origen.Close()
	urlDeGitHub = gh.URL + "/"
	defer func() { urlDeGitHub = "https://github.com/" + RepoPublico + "/releases/download/" }()

	o, _ := NuevoOrigen(origen.URL)
	o.Sesion = "fis_1"
	// El origen NO dice su commit: solo dónde está la última versión publicada.
	c := CodigoInfo{Disponible: true, Fuente: "github", Nombre: "Código", Manifiesto: "https://github.com/" + RepoPublico + "/releases/download/codigo/ultimo.json"}
	zip := filepath.Join(dir, "descargas", "flowless.zip")
	if err := codigoDeGitHub(&Tarea{Pct: -1}, o, c, zip, 5*time.Second, 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(zip)
	if string(got) != string(plano) || pidioLlave.Load() != 1 {
		t.Fatalf("no quedó el zip descifrado (llave pedida %d veces)", pidioLlave.Load())
	}

	// Una firma falsa (o una llave equivocada) nunca deja un código instalable.
	malo := c
	l2 := derivar([]byte("otra llave de 32 bytes.........."), commit)
	origen2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"llave":{"commit":"` + commit + `","cifrar":"` + l2.Cifrar + `","firmar":"` + l2.Firmar + `","iv":"` + l2.IV + `"}}`))
	}))
	defer origen2.Close()
	o2, _ := NuevoOrigen(origen2.URL)
	zip2 := filepath.Join(dir, "otro.zip")
	if err := codigoDeGitHub(&Tarea{Pct: -1}, o2, malo, zip2, time.Second, 10*time.Millisecond); err == nil || !strings.Contains(err.Error(), "firma") {
		t.Fatalf("debió rechazar la firma, vino %v", err)
	}
	if _, err := os.Stat(zip2); err == nil {
		t.Fatal("no debió quedar ningún zip")
	}

	// Solo del repositorio de Flowless Install: otra dirección se rechaza.
	otro := c
	otro.Manifiesto = "https://example.com/ultimo.json"
	if err := codigoDeGitHub(&Tarea{Pct: -1}, o, otro, zip2, time.Second, 10*time.Millisecond); err == nil {
		t.Fatal("debió rechazar una dirección fuera del repositorio")
	}
}

// Calculados con: printf 'cifrar:<commit>' | openssl dgst -sha256 -mac HMAC -macopt hexkey:abab…ab
const (
	vectorCifrar = "07c748c10984545fda8aaac77dc319031a61840c141b6c7cb03dac31c6cfa7ef"
	vectorIV     = "46b67cb92cf1097d9af43e22e6446da5"
)

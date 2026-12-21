package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"
)

// El código de Flowless se baja del repositorio de Flowless Install (release «codigo»),
// CIFRADO: ese repositorio es público y el código no. El Flowless de origen no lo sirve
// —así una instalación no carga su servidor—: solo comprueba la contraseña, entrega la
// llave de ESE commit y anota el estado. Lo publica GitHub Actions en cada push a la rama
// de producción (scripts/instalacion/publicar-codigo.sh en el repositorio de Flowless).
//
// Cifrado: AES-256-CTR; firma: HMAC-SHA256 sobre el archivo cifrado (en el manifiesto,
// que es público pero no se puede falsificar sin la llave); y el sha256 del .zip ya
// descifrado debe coincidir con el del manifiesto.

// Llave del commit que entrega el origen (hex).
type Llave struct {
	Commit string `json:"commit"`
	Cifrar string `json:"cifrar"`
	Firmar string `json:"firmar"`
	IV     string `json:"iv"`
}

// ManifiestoCodigo es el .json que acompaña al archivo cifrado en el release.
type ManifiestoCodigo struct {
	Commit        string `json:"commit"`
	Sha256        string `json:"sha256"`
	Peso          int64  `json:"peso"`
	Sha256Cifrado string `json:"sha256_cifrado"`
	PesoCifrado   int64  `json:"peso_cifrado"`
	Firma         string `json:"firma"`
}

// Llave pide al origen la llave de ESE commit (solo con la contraseña ya comprobada).
func (o *Origen) Llave(commit string) (Llave, error) {
	var r struct {
		Llave Llave `json:"llave"`
	}
	err := o.pedir(http.MethodGet, "codigo/llave?commit="+commit, nil, &r)
	return r.Llave, err
}

func esCommit(c string) bool {
	if len(c) != 40 {
		return false
	}
	_, err := hex.DecodeString(c)
	return err == nil
}

// urlDeGitHub: el código solo se baja del repositorio de Flowless Install (nunca de otro
// sitio que diga el origen). En las pruebas se cambia.
var urlDeGitHub = "https://github.com/" + RepoPublico + "/releases/download/"

func archivoDelRelease(u string) (string, error) {
	if !strings.HasPrefix(u, "https://github.com/"+RepoPublico+"/releases/download/") {
		return "", fmt.Errorf("el código solo se descarga del repositorio de Flowless Install")
	}
	return u[strings.Index(u, "/releases/download/")+len("/releases/download/"):], nil
}

// esperarManifiesto: GitHub publica el código unos minutos después de cada publicación;
// mientras no esté, se espera (no es un error).
func esperarManifiesto(t *Tarea, u string, plazo, cada time.Duration) (ManifiestoCodigo, error) {
	var m ManifiestoCodigo
	cli := &http.Client{Timeout: 30 * time.Second}
	fin := time.Now().Add(plazo)
	avisado := false
	for {
		req, _ := http.NewRequestWithContext(t.Contexto(), http.MethodGet, u, nil)
		req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
		res, err := cli.Do(req)
		if err == nil {
			b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
			res.Body.Close()
			if res.StatusCode == http.StatusOK {
				if err := json.Unmarshal(b, &m); err != nil || len(m.Sha256) != 64 || len(m.Firma) != 64 {
					return m, fmt.Errorf("el manifiesto del código no se entiende")
				}
				return m, nil
			}
			if res.StatusCode != http.StatusNotFound && res.StatusCode < 500 {
				return m, fmt.Errorf("GitHub respondió %d al pedir el manifiesto del código (%s)", res.StatusCode, u)
			}
		} else if t.Contexto().Err() != nil {
			return m, ErrDetenida
		}
		if !avisado {
			t.Linea("GitHub todavía está publicando esta versión del código (tarda unos minutos después de cada publicación): espero…")
			avisado = true
		}
		if time.Now().After(fin) {
			return m, fmt.Errorf("esta versión del código todavía no está publicada en GitHub (%s). Vuelve a intentarlo en unos minutos (o avisa a quien te dio el token)", u)
		}
		if err := t.Esperar(cada); err != nil {
			return m, err
		}
	}
}

// firmaDe calcula la firma HMAC-SHA256 de un archivo.
func firmaDe(ruta string, llave []byte) (string, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := hmac.New(sha256.New, llave)
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Descifrar deja en `destino` el .zip del archivo cifrado (AES-256-CTR) y devuelve su sha256.
func Descifrar(cifrado, destino string, l Llave) (string, error) {
	k, err1 := hex.DecodeString(l.Cifrar)
	iv, err2 := hex.DecodeString(l.IV)
	if err1 != nil || err2 != nil || len(k) != 32 || len(iv) != aes.BlockSize {
		return "", fmt.Errorf("la llave del código no es válida")
	}
	bloque, err := aes.NewCipher(k)
	if err != nil {
		return "", err
	}
	in, err := os.Open(cifrado)
	if err != nil {
		return "", err
	}
	defer in.Close()
	out, err := os.Create(destino)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	w := io.MultiWriter(out, h)
	if _, err := io.Copy(w, &cipher.StreamReader{S: cipher.NewCTR(bloque, iv), R: in}); err != nil {
		out.Close()
		return "", err
	}
	if err := out.Close(); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// codigoDeGitHub lee qué versión está publicada (el manifiesto que da el origen: «ultimo.json»),
// pide al origen la llave de ESA versión, baja el cifrado, comprueba su firma, lo descifra y deja
// el .zip en `zip`. El origen no tiene que saber su propio commit (detrás de IIS git no responde).
func codigoDeGitHub(t *Tarea, o *Origen, c CodigoInfo, zip string, espera, cada time.Duration) error {
	archManifiesto, err := archivoDelRelease(c.Manifiesto)
	if err != nil {
		return err
	}
	m, err := esperarManifiesto(t, urlDeGitHub+archManifiesto, espera, cada)
	if err != nil {
		return err
	}
	if !esCommit(m.Commit) {
		return fmt.Errorf("el manifiesto del código no dice qué versión es")
	}
	t.Linea("Versión publicada: %s. Pido su llave a %s…", m.Commit[:8], o.Base)
	l, err := o.Llave(m.Commit)
	if err != nil {
		return err
	}
	if l.Commit != m.Commit {
		return fmt.Errorf("la llave que entregó el Flowless de origen es de otra versión del código: vuelve a empezar con un token nuevo")
	}
	carpeta := path.Dir(archManifiesto) // el release («codigo»)
	cifrado := zip + ".cifrado"
	t.Linea("Descargando el código de Flowless (versión %s) desde el repositorio de Flowless Install%s.", m.Commit[:8], tamano(m.PesoCifrado))
	if err := Descargar(t, []string{urlDeGitHub + carpeta + "/flowless-" + m.Commit + ".cifrado"}, cifrado, m.Sha256Cifrado, nil); err != nil {
		return err
	}
	kf, _ := hex.DecodeString(l.Firmar)
	firma, err := firmaDe(cifrado, kf)
	if err != nil {
		return err
	}
	if !hmac.Equal([]byte(firma), []byte(strings.ToLower(m.Firma))) {
		_ = os.Remove(cifrado)
		return fmt.Errorf("la firma del código descargado no coincide: no se usa")
	}
	t.Linea("Firma comprobada. Descifrando el código…")
	sha, err := Descifrar(cifrado, zip+".parte", l)
	if err != nil {
		return err
	}
	if sha != strings.ToLower(m.Sha256) {
		_ = os.Remove(zip + ".parte")
		return fmt.Errorf("el código descifrado no coincide con el publicado: no se usa")
	}
	_ = os.Remove(cifrado)
	_ = os.Remove(zip)
	if err := os.MkdirAll(filepath.Dir(zip), 0o755); err != nil {
		return err
	}
	return os.Rename(zip+".parte", zip)
}

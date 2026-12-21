package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// clienteHTTP: descargas largas (PostgreSQL pesa ~380 MB): sin tope total, pero
// con tope para conectar y para la primera respuesta.
var clienteHTTP = &http.Client{
	Timeout: 0,
	Transport: &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		ResponseHeaderTimeout: 60 * time.Second,
		TLSHandshakeTimeout:   30 * time.Second,
		IdleConnTimeout:       90 * time.Second,
	},
}

// Descargar baja `urls` (la primera que responda) a `destino`, comprobando el
// sha256 si se da. Escribe a `destino.parte` y solo renombra si el hash coincide:
// un archivo a medias nunca queda con el nombre bueno. Si ya existe con el hash
// correcto, no vuelve a bajarlo.
func Descargar(t *Tarea, urls []string, destino, sha string, cabeceras map[string]string) error {
	if sha != "" {
		if ok, _ := hashArchivo(destino); ok == strings.ToLower(sha) {
			t.Linea("✓ %s ya estaba descargado.", filepath.Base(destino))
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(destino), 0o755); err != nil {
		return err
	}
	var ultimo error
	for _, u := range urls {
		for intento := 1; intento <= 3; intento++ {
			err := bajar(t, u, destino, sha, cabeceras)
			if err == nil {
				return nil
			}
			if t.Contexto().Err() != nil {
				return ErrDetenida
			}
			var eo *ErrOrigen
			if errors.As(err, &eo) && eo.Status >= 400 && eo.Status < 500 && eo.Status != 404 && eo.Status != 429 {
				return err // el servidor dijo por qué no (sesión, permiso…): repetir no lo arregla
			}
			ultimo = err
			t.Linea("⚠ %v (intento %d de 3)", err, intento)
			if strings.Contains(err.Error(), "sha256") {
				break // el archivo de esa dirección no es el esperado: probar la siguiente
			}
			if err := t.Esperar(time.Duration(intento*2) * time.Second); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("no se pudo descargar %s: %w", filepath.Base(destino), ultimo)
}

func bajar(t *Tarea, u, destino, sha string, cabeceras map[string]string) error {
	req, err := http.NewRequestWithContext(t.Contexto(), http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
	for k, v := range cabeceras {
		req.Header.Set(k, v)
	}
	res, err := clienteHTTP.Do(req)
	if err != nil {
		return fmt.Errorf("sin conexión con %s: %w", host(u), err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return errorDeRespuesta(res, host(u))
	}
	parte := destino + ".parte"
	f, err := os.Create(parte)
	if err != nil {
		return err
	}
	h := sha256.New()
	total := res.ContentLength
	var leido int64
	ultimoAviso := -1
	buf := make([]byte, 256*1024)
	t.Linea("Descargando %s%s…", filepath.Base(destino), tamano(total))
	for {
		n, rerr := res.Body.Read(buf)
		if n > 0 {
			if _, werr := f.Write(buf[:n]); werr != nil {
				f.Close()
				return werr
			}
			h.Write(buf[:n])
			leido += int64(n)
			if total > 0 {
				if p := int(leido * 100 / total); p/10 != ultimoAviso {
					ultimoAviso = p / 10
					t.Progreso(p)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			f.Close()
			return fmt.Errorf("la descarga se cortó: %w", rerr)
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if sha != "" && got != strings.ToLower(sha) {
		_ = os.Remove(parte)
		return fmt.Errorf("el sha256 de %s no coincide (llegó %s…): no se usa", filepath.Base(destino), got[:12])
	}
	_ = os.Remove(destino)
	return os.Rename(parte, destino)
}

func hashArchivo(ruta string) (string, error) {
	f, err := os.Open(ruta)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Descomprimir saca `zipPath` en `destino`. Con `raiz`, se queda solo con lo que
// hay dentro de esa carpeta (la quita del camino). Protegido contra zip-slip.
func Descomprimir(zipPath, destino, raiz string) error {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("el archivo %s no es un .zip válido: %w", filepath.Base(zipPath), err)
	}
	defer r.Close()
	destAbs, _ := filepath.Abs(destino)
	raiz = strings.Trim(strings.ReplaceAll(raiz, `\`, "/"), "/")
	for _, f := range r.File {
		nombre := strings.ReplaceAll(f.Name, `\`, "/")
		if raiz != "" {
			if !strings.HasPrefix(nombre, raiz+"/") {
				continue
			}
			nombre = strings.TrimPrefix(nombre, raiz+"/")
		}
		if nombre == "" {
			continue
		}
		ruta := filepath.Join(destAbs, filepath.FromSlash(nombre))
		if !strings.HasPrefix(ruta, destAbs+string(os.PathSeparator)) && ruta != destAbs {
			return fmt.Errorf("el .zip trae una ruta fuera de su carpeta (%s): no se usa", f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(ruta, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
			return err
		}
		if err := extraer(f, ruta); err != nil {
			return err
		}
	}
	return nil
}

// DescomprimirTarGz: lo mismo que Descomprimir para un .tar.gz (Node en Linux),
// con la misma protección contra rutas que se salen de la carpeta. Conserva los
// enlaces simbólicos que apuntan DENTRO (npm, npx, corepack) y el bit de ejecución.
func DescomprimirTarGz(archivo, destino, raiz string) error {
	f, err := os.Open(archivo)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return fmt.Errorf("el archivo %s no es un .tar.gz válido: %w", filepath.Base(archivo), err)
	}
	defer gz.Close()
	destAbs, _ := filepath.Abs(destino)
	dentro := func(r string) bool { return r == destAbs || strings.HasPrefix(r, destAbs+string(os.PathSeparator)) }
	raiz = strings.Trim(raiz, "/")
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(archivo), err)
		}
		nombre := strings.TrimPrefix(h.Name, "./")
		if raiz != "" {
			if !strings.HasPrefix(nombre, raiz+"/") {
				continue
			}
			nombre = strings.TrimPrefix(nombre, raiz+"/")
		}
		if nombre == "" {
			continue
		}
		ruta := filepath.Join(destAbs, filepath.FromSlash(nombre))
		if !dentro(ruta) {
			return fmt.Errorf("el archivo trae una ruta fuera de su carpeta (%s): no se usa", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(ruta, 0o755); err != nil {
				return err
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || !dentro(filepath.Join(filepath.Dir(ruta), h.Linkname)) {
				return fmt.Errorf("el archivo trae un enlace fuera de su carpeta (%s): no se usa", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
				return err
			}
			_ = os.Remove(ruta)
			if err := os.Symlink(h.Linkname, ruta); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(ruta), 0o755); err != nil {
				return err
			}
			out, err := os.OpenFile(ruta, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode).Perm()|0o200)
			if err != nil {
				return err
			}
			if _, err := io.Copy(out, tr); err != nil {
				out.Close()
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
	}
}

func extraer(f *zip.File, ruta string) error {
	rc, err := f.Open()
	if err != nil {
		return err
	}
	defer rc.Close()
	modo := f.Mode().Perm()
	if modo == 0 {
		modo = 0o644
	}
	out, err := os.OpenFile(ruta, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, modo|0o200)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, rc); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func host(u string) string {
	s := strings.TrimPrefix(strings.TrimPrefix(u, "https://"), "http://")
	if i := strings.Index(s, "/"); i > 0 {
		return s[:i]
	}
	return s
}

func tamano(n int64) string {
	if n <= 0 {
		return ""
	}
	return fmt.Sprintf(" (%.1f MB)", float64(n)/(1<<20))
}

// errorDeRespuesta convierte una respuesta de error en un ErrOrigen con el motivo que dio
// el servidor (problem+json de Flowless: «detail»; o el comienzo del texto), no solo el número.
func errorDeRespuesta(res *http.Response, quien string) error {
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<16))
	var p struct {
		Type, Title, Detail, Mensaje, Code string
	}
	_ = json.Unmarshal(b, &p)
	codigo := codigoDelProblema(p.Code, p.Type)
	motivo := firstNonEmpty(p.Mensaje, p.Detail, p.Title)
	if motivo == "" && strings.Contains(res.Header.Get("Content-Type"), "text/plain") {
		motivo = strings.TrimSpace(string(b))
		if len(motivo) > 200 {
			motivo = motivo[:200] + "…"
		}
	}
	msg := fmt.Sprintf("%s respondió %d", quien, res.StatusCode)
	if motivo != "" {
		msg += ": " + motivo
	}
	return &ErrOrigen{Status: res.StatusCode, Codigo: codigo, Mensaje: msg}
}

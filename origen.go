package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"runtime"
	"strings"
	"time"
)

// El Flowless de ORIGEN es la instancia que emitió el token de instalación
// (FLOW → Instalaciones). Su API (`/api/instalacion/v1`) responde JSON y, si algo
// sale mal, problem+json (RFC 9457) con un `detail` que ya está en palabras.

type Canje struct {
	Sesion        string `json:"sesion"`
	SesionVence   string `json:"sesion_vence"`
	Administrador struct {
		Nombre string `json:"nombre"`
		Correo string `json:"correo"`
	} `json:"administrador"`
	Perfil string `json:"perfil"` // dev | prod | any
	Origen struct {
		Nombre string `json:"nombre"`
		URL    string `json:"url"`
	} `json:"origen"`
	Codigo CodigoInfo `json:"codigo"`
}

// EstadoCodigo pregunta si el código ya está listo (mientras el origen lo arma).
func (o *Origen) EstadoCodigo() (CodigoInfo, error) {
	var r struct {
		Codigo CodigoInfo `json:"codigo"`
	}
	err := o.pedir(http.MethodGet, "codigo/estado", nil, &r)
	return r.Codigo, err
}

// Origen habla con un Flowless (la base es su dirección, p. ej. https://flowless.empresa.com).
type Origen struct {
	Base   string
	Sesion string
	cli    *http.Client
}

func NuevoOrigen(base string) (*Origen, error) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil, fmt.Errorf("escribe la dirección del Flowless que te dio el token")
	}
	if !strings.Contains(base, "://") {
		base = "https://" + base
	}
	u, err := url.Parse(base)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("«%s» no parece una dirección", base)
	}
	// Por http solo a la propia máquina o a la red local: el token y la contraseña
	// viajan en el cuerpo y no deben cruzar internet sin cifrar.
	if u.Scheme == "http" && !redLocal(u.Hostname()) {
		return nil, fmt.Errorf("la dirección tiene que empezar con https:// (por http solo se admite la red local)")
	}
	return &Origen{Base: u.Scheme + "://" + u.Host + strings.TrimRight(u.Path, "/"), cli: &http.Client{Timeout: 60 * time.Second}}, nil
}

func redLocal(h string) bool {
	if h == "localhost" || strings.HasSuffix(h, ".local") || strings.HasSuffix(h, ".test") || strings.HasSuffix(h, ".internal") {
		return true
	}
	for _, p := range []string{"127.", "10.", "192.168.", "172.16.", "172.17.", "172.18.", "172.19.", "172.2", "172.30.", "172.31.", "[::1]", "::1"} {
		if strings.HasPrefix(h, p) {
			return true
		}
	}
	return false
}

// ErrOrigen es un error del Flowless de origen ya traducido a palabras.
type ErrOrigen struct {
	Status    int
	Codigo    string
	Mensaje   string
	Restantes int
}

func (e *ErrOrigen) Error() string { return e.Mensaje }

// AccionSugerida: una sesión que el origen ya no reconoce (token revocado, vencido o
// usado en otro equipo) solo se arregla con otro token; lo demás, reintentando.
func (e *ErrOrigen) AccionSugerida() string {
	if e.SesionInvalida() {
		return "token"
	}
	return ""
}

func (e *ErrOrigen) SesionInvalida() bool {
	return e.Status == 401 || e.Codigo == "install_session" || e.Codigo == "install_token"
}

func (o *Origen) pedir(metodo, ruta string, cuerpo any, salida any) error {
	var rd io.Reader
	if cuerpo != nil {
		b, _ := json.Marshal(cuerpo)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(metodo, o.Base+"/api/instalacion/v1/"+ruta, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "FlowlessInstall/"+Version)
	if o.Sesion != "" {
		req.Header.Set("Authorization", "Bearer "+o.Sesion)
	}
	res, err := o.cli.Do(req)
	if err != nil {
		return fmt.Errorf("no pude hablar con %s: revisa la dirección y la conexión (%s)", o.Base, sinDetalle(err))
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if res.StatusCode >= 400 {
		var p struct {
			Type, Title, Detail, Mensaje, Code string
			Restantes                          int
		}
		_ = json.Unmarshal(b, &p)
		msg := firstNonEmpty(p.Mensaje, p.Detail, p.Title)
		if msg == "" {
			switch {
			case res.StatusCode == 404:
				msg = "esa dirección no es un Flowless con instalaciones (o la versión es anterior a los tokens)"
			case res.StatusCode == 429:
				msg = "demasiados intentos seguidos: espera un minuto"
			default:
				msg = fmt.Sprintf("el Flowless de origen respondió %d", res.StatusCode)
			}
		}
		codigo := codigoDelProblema(p.Code, p.Type)
		return &ErrOrigen{Status: res.StatusCode, Codigo: codigo, Mensaje: msg, Restantes: p.Restantes}
	}
	if salida != nil {
		if err := json.Unmarshal(b, salida); err != nil {
			return fmt.Errorf("el Flowless de origen respondió algo que no entiendo (¿es la dirección correcta?)")
		}
	}
	return nil
}

// Canjear gasta el token (es de UN uso) y abre la sesión de instalación.
func (o *Origen) Canjear(token, perfil string) (*Canje, error) {
	token = strings.TrimSpace(token)
	if !strings.HasPrefix(token, "fit_") {
		return nil, fmt.Errorf("el token empieza con fit_: cópialo completo de FLOW → Instalaciones")
	}
	var c Canje
	err := o.pedir("POST", "canjear", map[string]string{
		"token": token, "perfil": perfil, "sistema": runtime.GOOS + "/" + runtime.GOARCH, "version": Version, "equipo": nombreEquipo(),
	}, &c)
	if err != nil {
		return nil, err
	}
	o.Sesion = c.Sesion
	return &c, nil
}

// VerificarClave comprueba la contraseña del administrador EN el origen y, si
// coincide, devuelve su hash (bcrypt): la instancia nueva se crea con ese hash,
// la contraseña en claro no se guarda en ningún sitio.
func (o *Origen) VerificarClave(clave string) (string, error) {
	var r struct {
		Ok   bool   `json:"ok"`
		Hash string `json:"hash"`
	}
	if err := o.pedir("POST", "verificar", map[string]string{"clave": clave}, &r); err != nil {
		return "", err
	}
	if !r.Ok || r.Hash == "" {
		return "", fmt.Errorf("la contraseña no coincide")
	}
	return r.Hash, nil
}

// DescargarCodigo baja el .zip de la instancia comprobando su sha256.
func (o *Origen) DescargarCodigo(t *Tarea, c *Canje, destino string) error {
	if !c.Codigo.Disponible {
		return fmt.Errorf("el Flowless de origen no tiene ningún código marcado «para instalar»")
	}
	return Descargar(t, []string{o.urlPropia(c.Codigo.URL)}, destino, c.Codigo.Sha256, map[string]string{
		"Authorization": "Bearer " + o.Sesion, "User-Agent": "FlowlessInstall/" + Version,
	})
}

// urlPropia: la descarga va SIEMPRE a la dirección con la que se habló, sin
// importar la que dé el origen: su APP_URL puede ser «localhost» (inalcanzable
// desde otra máquina) y la sesión nunca debe viajar a otro servidor.
func (o *Origen) urlPropia(string) string {
	return o.Base + "/api/instalacion/v1/codigo"
}

// Instalado avisa al origen (le llega como evento `comunidad.instancia_instalada`).
func (o *Origen) Instalado(perfil, urlInstancia, instancia string) error {
	return o.pedir("POST", "instalado", map[string]string{
		"perfil": perfil, "sistema": runtime.GOOS + "/" + runtime.GOARCH, "version": Version, "url": urlInstancia, "instancia": instancia,
	}, nil)
}

// raizDelCodigo: la carpeta del .zip donde está composer.json ("" = en la raíz).
func raizDelCodigo(zipPath string) (string, error) {
	r, err := zip.OpenReader(zipPath)
	if err != nil {
		return "", err
	}
	defer r.Close()
	mejor := "-"
	for _, f := range r.File {
		n := strings.ReplaceAll(f.Name, `\`, "/")
		if n == "composer.json" {
			return "", nil
		}
		if strings.HasSuffix(n, "/composer.json") && strings.Count(n, "/") == 1 {
			mejor = strings.TrimSuffix(n, "/composer.json")
		}
	}
	if mejor == "-" {
		return "", fmt.Errorf("el .zip no trae una instancia de Flowless (no tiene composer.json)")
	}
	return mejor, nil
}

// codigoDelProblema: el código del error de Flowless («install_session»). Viene en «code» y,
// con guiones, al final de «type» (…/errors/install-session).
func codigoDelProblema(code, tipo string) string {
	if code != "" {
		return code
	}
	if i := strings.LastIndex(tipo, "/"); i >= 0 {
		tipo = tipo[i+1:]
	}
	return strings.ReplaceAll(tipo, "-", "_")
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

// sinDetalle recorta el error de red a algo legible (sin la URL completa).
func sinDetalle(err error) string {
	s := err.Error()
	if i := strings.LastIndex(s, ": "); i >= 0 {
		s = s[i+2:]
	}
	return s
}

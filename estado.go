package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
)

// Estado es el avance de Flowless Install. Vive en la carpeta de configuración
// del usuario (no en la instancia): si hay que cerrar a mitad, al volver retoma.
// Lo secreto (sesión con el origen, hash del administrador, clave de la base)
// va aparte y SELLADO: DPAPI en Windows, archivo 0600 en Mac/Linux.
type Estado struct {
	mu sync.Mutex
	Datos
	sec Secretos
}

type Datos struct {
	Base         string          `json:"base"`   // carpeta raíz (C:\Flowless)
	Perfil       string          `json:"perfil"` // dev-windows | dev-docker | prod-windows | prod-linux
	Carpeta      string          `json:"carpeta"`
	Origen       string          `json:"origen"` // dirección del Flowless que dio el token
	OrigenNombre string          `json:"origen_nombre"`
	PerfilToken  string          `json:"perfil_token"` // dev | prod | any
	AdminNombre  string          `json:"admin_nombre"`
	AdminCorreo  string          `json:"admin_correo"`
	ClaveOK      bool            `json:"clave_ok"`
	Codigo       CodigoInfo      `json:"codigo"`
	SesionVence  string          `json:"sesion_vence"`
	PuertoWeb    int             `json:"puerto_web"`
	PuertoDB     int             `json:"puerto_db"`
	URL          string          `json:"url"`
	Dominio      string          `json:"dominio"`    // producción: el nombre con que se entra (HTTPS automático)
	CorreoTLS    string          `json:"correo_tls"` // producción: aviso de Let's Encrypt
	CICDRepo     string          `json:"cicd_repo"`  // dueño/nombre del repositorio que despliega aquí
	CICDRama     string          `json:"cicd_rama"`
	Hechos       map[string]bool `json:"hechos"`
	Opciones     map[string]bool `json:"opciones"`
	Instalado    bool            `json:"instalado"`
	Paso         string          `json:"paso"`
	// UltimoError: el último paso que falló, con su motivo y qué hacer (se ve al volver a abrir).
	UltimoError *UltimoError `json:"ultimo_error,omitempty"`
	// Revisado: pasos que estaban hechos y a los que les faltaban archivos (se rehacen al
	// instalar; se muestra hasta entonces).
	Revisado []string `json:"revisado,omitempty"`
}

type UltimoError struct {
	Paso     string `json:"paso"`
	Titulo   string `json:"titulo"`
	Mensaje  string `json:"mensaje"`
	Accion   string `json:"accion,omitempty"` // token | repetir | cero
	Tecnico  string `json:"tecnico,omitempty"`
	Fecha    string `json:"fecha"`
	Registro string `json:"registro,omitempty"` // el archivo con el registro completo
}

type CodigoInfo struct {
	Disponible bool   `json:"disponible"`
	Nombre     string `json:"nombre"`
	Archivo    string `json:"archivo"`
	Peso       int64  `json:"peso"`
	Sha256     string `json:"sha256"`
	URL        string `json:"url"`
	// Preparando: el origen todavía arma el código de su instancia (git archive, una vez
	// por commit). El paso «Código» espera a que esté; quien instala no indica nada.
	Preparando bool `json:"preparando"`
	// Error: el origen intentó armarlo y no pudo (su motivo): esperar no lo arregla.
	Error string `json:"error,omitempty"`
	// Fuente "github": el código está publicado CIFRADO en el repositorio de Flowless
	// Install; el origen solo entrega su llave (codigo_github.go).
	Fuente     string `json:"fuente,omitempty"`
	Commit     string `json:"commit,omitempty"`
	Manifiesto string `json:"manifiesto,omitempty"`
}

type Secretos struct {
	Sesion  string `json:"sesion"`
	Hash    string `json:"hash"`
	DBClave string `json:"db_clave"`
}

func carpetaEstado() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = os.TempDir()
	}
	return filepath.Join(dir, "flowless-install")
}

func archivoEstado() string { return filepath.Join(carpetaEstado(), "estado.json") }

func nuevosDatos() Datos {
	return Datos{Hechos: map[string]bool{}, Opciones: map[string]bool{"vite": true, "arranque": true, "acceso": true}}
}

func cargarEstado() (*Estado, error) {
	e := &Estado{Datos: nuevosDatos()}
	b, err := os.ReadFile(archivoEstado())
	if err != nil {
		if os.IsNotExist(err) {
			return e, nil
		}
		return e, err
	}
	if err := json.Unmarshal(b, &e.Datos); err != nil {
		return &Estado{Datos: nuevosDatos()}, err
	}
	if e.Hechos == nil {
		e.Hechos = map[string]bool{}
	}
	if e.Opciones == nil {
		e.Opciones = map[string]bool{}
	}
	if s, err := os.ReadFile(filepath.Join(carpetaEstado(), "secretos.bin")); err == nil {
		if claro, err := abrirSello(s); err == nil {
			_ = json.Unmarshal(claro, &e.sec)
		}
	}
	return e, nil
}

func (e *Estado) Guardar() error {
	if err := os.MkdirAll(carpetaEstado(), 0o700); err != nil {
		return err
	}
	b, _ := json.MarshalIndent(e.Datos, "", "  ")
	if err := os.WriteFile(archivoEstado(), b, 0o600); err != nil {
		return err
	}
	claro, _ := json.Marshal(e.sec)
	sellado, err := sellar(claro)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(carpetaEstado(), "secretos.bin"), sellado, 0o600)
}

func (e *Estado) Cambiar(fn func(*Estado)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	fn(e)
	_ = e.Guardar()
}

func (e *Estado) Copia() Datos {
	e.mu.Lock()
	defer e.mu.Unlock()
	c := e.Datos
	c.Hechos, c.Opciones = map[string]bool{}, map[string]bool{}
	for k, v := range e.Hechos {
		c.Hechos[k] = v
	}
	for k, v := range e.Opciones {
		c.Opciones[k] = v
	}
	return c
}

func (e *Estado) Secretos() Secretos {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.sec
}

// Olvidar borra lo de la instalación (no la instancia ni la pila descargada).
func (e *Estado) Olvidar() {
	e.Cambiar(func(s *Estado) {
		base := s.Base
		s.Datos = nuevosDatos()
		s.Base = base
		s.sec = Secretos{}
	})
}

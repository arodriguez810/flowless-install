package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// Tarea es algo largo que corre en segundo plano (instalar Docker, levantar los
// contenedores…) con su registro, que la interfaz lee cada segundo.
type Tarea struct {
	mu     sync.Mutex
	ID     string   `json:"id"`
	Titulo string   `json:"titulo"`
	Estado string   `json:"estado"` // corriendo | ok | fallo
	Paso   string   `json:"paso"`
	Pct    int      `json:"pct"` // avance de la descarga en curso (-1 = sin barra)
	Lineas []string `json:"lineas"`
	Error  string   `json:"error"`
	Inicio string   `json:"inicio"`
	Fin    string   `json:"fin"`
	// Accion: qué le conviene hacer a la persona tras un fallo («token», «repetir»…): la
	// interfaz pone ese botón junto al error. La fija un ErrAccion.
	Accion string `json:"accion"`
	// Eco: además del registro, cada línea se escribe aquí (el despliegue, en la consola del job).
	Eco io.Writer `json:"-"`

	ctx     context.Context
	cancel  context.CancelFunc
	archivo *os.File // registro en disco: se puede ver aunque se cierre el programa
}

// ErrAccion es un error que ya sabe qué botón ofrecer («token»: usar otro token;
// «cero»: empezar de cero; «repetir»: repetir el paso desde el principio).
type ErrAccion struct {
	Mensaje string
	Accion  string
}

func (e *ErrAccion) Error() string { return e.Mensaje }

func (e *ErrAccion) AccionSugerida() string { return e.Accion }

// ErrFalta: un programa o archivo que la instalación ya había puesto no está (alguien
// borró la carpeta). «Reintentar» lo vuelve a poner: antes de seguir se comprueba en disco
// todo lo hecho (comprobar.go).
type ErrFalta struct{ Ruta string }

func (e *ErrFalta) Error() string {
	return "no existe " + e.Ruta + " (se borró después de instalarse). Pulsa «Reintentar»: el instalador comprueba lo que ya estaba hecho y vuelve a poner lo que falte"
}

func (e *ErrFalta) AccionSugerida() string { return "reintentar" }

// ErrDetenida: la persona pidió detener la tarea.
var ErrDetenida = errors.New("se detuvo a pedido tuyo: lo hecho se conserva y se puede seguir cuando quieras")

// carpetaRegistros: los registros de cada tarea (los de la instalación sobreviven a un cierre).
func carpetaRegistros() string { return filepath.Join(carpetaEstado(), "registros") }

type Tareas struct {
	mu    sync.Mutex
	todas map[string]*Tarea
}

func NuevasTareas() *Tareas { return &Tareas{todas: map[string]*Tarea{}} }

// Lanzar corre fn en segundo plano y devuelve la tarea (para seguirla).
func (ts *Tareas) Lanzar(titulo string, fn func(t *Tarea) error) *Tarea {
	t := &Tarea{ID: aleatorio(6), Titulo: titulo, Estado: "corriendo", Pct: -1, Inicio: time.Now().Format(time.RFC3339)}
	t.ctx, t.cancel = context.WithCancel(context.Background())
	if os.MkdirAll(carpetaRegistros(), 0o700) == nil {
		nombre := time.Now().Format("2006-01-02_150405") + "_" + nombreArchivo(titulo) + ".log"
		if f, err := os.OpenFile(filepath.Join(carpetaRegistros(), nombre), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			t.archivo = f
			fmt.Fprintf(f, "Flowless Install %s · %s · %s\n", Version, titulo, t.Inicio)
		}
	}
	ts.mu.Lock()
	ts.todas[t.ID] = t
	ts.mu.Unlock()
	go func() {
		err := fn(t)
		if err == nil && t.ctx.Err() != nil {
			err = ErrDetenida
		}
		if err != nil && t.ctx.Err() != nil && !errors.Is(err, ErrDetenida) {
			err = fmt.Errorf("%w (%v)", ErrDetenida, err)
		}
		if err != nil {
			t.Linea("✗ %v", err) // también en el registro: se ve en «Ver el detalle» y en el archivo
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		t.Fin = time.Now().Format(time.RFC3339)
		if err != nil {
			t.Estado = "fallo"
			if errors.Is(err, ErrDetenida) {
				t.Estado = "detenida"
			}
			t.Error = err.Error()
			var ac interface{ AccionSugerida() string }
			if errors.As(err, &ac) {
				t.Accion = ac.AccionSugerida()
			}
		} else {
			t.Estado = "ok"
		}
		if t.archivo != nil {
			fmt.Fprintf(t.archivo, "── %s %s %s\n", t.Fin, t.Estado, t.Error)
			t.archivo.Close()
			t.archivo = nil
		}
		t.cancel()
	}()
	return t
}

// Detener pide a la tarea que se detenga: el comando en curso se corta y las esperas terminan.
func (t *Tarea) Detener() { t.cancel() }

// Contexto: el de la tarea (se cancela al detenerla). Una tarea armada a mano (pruebas) usa uno vacío.
func (t *Tarea) Contexto() context.Context {
	if t.ctx == nil {
		return context.Background()
	}
	return t.ctx
}

// Esperar duerme `d` salvo que la tarea se detenga (devuelve ErrDetenida).
func (t *Tarea) Esperar(d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-t.Contexto().Done():
		return ErrDetenida
	}
}

// Archivo: la ruta del registro en disco de la tarea ("" si no se pudo crear).
func (t *Tarea) Archivo() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.archivo == nil {
		return ""
	}
	return t.archivo.Name()
}

func nombreArchivo(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case r == ' ' || r == '-':
			b.WriteRune('-')
		}
	}
	return strings.Trim(b.String(), "-")
}

// AlgunaCorriendo: hay una tarea trabajando (instalar, borrar, preparar…).
func (ts *Tareas) AlgunaCorriendo() bool {
	ts.mu.Lock()
	todas := make([]*Tarea, 0, len(ts.todas))
	for _, t := range ts.todas {
		todas = append(todas, t)
	}
	ts.mu.Unlock()
	for _, t := range todas {
		if t.Vista(0)["estado"] == "corriendo" {
			return true
		}
	}
	return false
}

func (ts *Tareas) Buscar(id string) *Tarea {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.todas[id]
}

func (t *Tarea) Linea(format string, a ...any) {
	t.mu.Lock()
	defer t.mu.Unlock()
	linea := fmt.Sprintf(format, a...)
	t.Lineas = append(t.Lineas, linea)
	if t.archivo != nil {
		fmt.Fprintf(t.archivo, "%s %s\n", time.Now().Format("15:04:05"), linea)
	}
	if t.Eco != nil {
		fmt.Fprintln(t.Eco, linea)
	}
	if len(t.Lineas) > 4000 {
		t.Lineas = t.Lineas[len(t.Lineas)-3000:]
	}
}

func (t *Tarea) Fase(paso string) {
	t.mu.Lock()
	t.Paso = paso
	t.Pct = -1
	t.mu.Unlock()
	t.Linea("── %s", paso)
}

// Progreso deja el porcentaje de la descarga en curso (lo pinta la barra).
func (t *Tarea) Progreso(p int) {
	t.mu.Lock()
	t.Pct = p
	t.mu.Unlock()
}

// Vista es una copia segura para mandar a la interfaz (desde la línea `desde`).
func (t *Tarea) Vista(desde int) map[string]any {
	t.mu.Lock()
	defer t.mu.Unlock()
	if desde < 0 || desde > len(t.Lineas) {
		desde = 0
	}
	return map[string]any{
		"id": t.ID, "titulo": t.Titulo, "estado": t.Estado, "paso": t.Paso, "error": t.Error, "pct": t.Pct, "accion": t.Accion,
		"lineas": append([]string(nil), t.Lineas[desde:]...), "total": len(t.Lineas),
	}
}

// Correr ejecuta un comando volcando su salida al registro de la tarea. `stdin`
// (si no es nil) se le pasa por la entrada estándar: así viaja una contraseña,
// nunca como argumento. `ocultar` se enmascara si aparece en la salida.
func (t *Tarea) Correr(dir string, env []string, stdin io.Reader, timeout time.Duration, ocultar []string, nombre string, args ...string) error {
	// Lo que alguien borró a mano se dice tal cual (Windows solo diría «The directory
	// name is invalid»): la carpeta de trabajo se vuelve a crear, y un programa que ya no
	// está se reporta como tal para que «Reintentar» vuelva a poner las herramientas.
	if dir != "" {
		if _, err := os.Stat(dir); err != nil {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return fmt.Errorf("no existe la carpeta %s y no pude crearla: %w", dir, err)
			}
			t.Linea("(La carpeta %s no existía: se volvió a crear.)", dir)
		}
	}
	if filepath.IsAbs(nombre) {
		if _, err := os.Stat(nombre); err != nil {
			return &ErrFalta{Ruta: nombre}
		}
	}
	ctx, cancel := context.WithTimeout(t.Contexto(), timeout)
	defer cancel()
	cmd := comandoCtx(ctx, nombre, args...)
	sinVentana(cmd)
	cmd.Dir = dir
	if env != nil {
		cmd.Env = env
	}
	cmd.Stdin = stdin
	salida, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	t.Linea("$ %s %s", nombre, mascara(strings.Join(args, " "), ocultar))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("no se pudo ejecutar %s: %w", nombre, err)
	}
	sc := bufio.NewScanner(salida)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		t.Linea("%s", mascara(sc.Text(), ocultar))
	}
	if err := cmd.Wait(); err != nil {
		if t.Contexto().Err() != nil {
			return ErrDetenida
		}
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Errorf("%s tardó más de %s", nombre, timeout)
		}
		return fmt.Errorf("%s terminó con error: %w", nombre, err)
	}
	return nil
}

func mascara(s string, ocultar []string) string {
	for _, o := range ocultar {
		if o != "" {
			s = strings.ReplaceAll(s, o, "***")
		}
	}
	return s
}

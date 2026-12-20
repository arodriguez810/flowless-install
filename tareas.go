package main

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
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
	// Eco: además del registro, cada línea se escribe aquí (el despliegue, en la consola del job).
	Eco io.Writer `json:"-"`
}

type Tareas struct {
	mu    sync.Mutex
	todas map[string]*Tarea
}

func NuevasTareas() *Tareas { return &Tareas{todas: map[string]*Tarea{}} }

// Lanzar corre fn en segundo plano y devuelve la tarea (para seguirla).
func (ts *Tareas) Lanzar(titulo string, fn func(t *Tarea) error) *Tarea {
	t := &Tarea{ID: aleatorio(6), Titulo: titulo, Estado: "corriendo", Pct: -1, Inicio: time.Now().Format(time.RFC3339)}
	ts.mu.Lock()
	ts.todas[t.ID] = t
	ts.mu.Unlock()
	go func() {
		err := fn(t)
		t.mu.Lock()
		defer t.mu.Unlock()
		t.Fin = time.Now().Format(time.RFC3339)
		if err != nil {
			t.Estado = "fallo"
			t.Error = err.Error()
		} else {
			t.Estado = "ok"
		}
	}()
	return t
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
		"id": t.ID, "titulo": t.Titulo, "estado": t.Estado, "paso": t.Paso, "error": t.Error, "pct": t.Pct,
		"lineas": append([]string(nil), t.Lineas[desde:]...), "total": len(t.Lineas),
	}
}

// Correr ejecuta un comando volcando su salida al registro de la tarea. `stdin`
// (si no es nil) se le pasa por la entrada estándar: así viaja una contraseña,
// nunca como argumento. `ocultar` se enmascara si aparece en la salida.
func (t *Tarea) Correr(dir string, env []string, stdin io.Reader, timeout time.Duration, ocultar []string, nombre string, args ...string) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, nombre, args...)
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

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Borrar a mano lo que dejó un paso hecho lo desmarca (a él y a los que dependen de él):
// el avance guardado no basta, cuenta lo que hay en disco.
func TestLoHechoSeCompruebaEnDisco(t *testing.T) {
	base := t.TempDir()
	inst := filepath.Join(base, "instancia")
	d := nuevosDatos()
	d.Perfil, d.Base, d.Carpeta = "dev-docker", base, inst
	a, llamar := apiDePrueba(t, d)
	pasos := a.pasosDe("dev-docker")
	a.Estado.Cambiar(func(s *Estado) {
		for _, p := range pasos {
			s.Hechos[p.clave] = true
		}
		s.Instalado, s.Paso = true, "listo"
	})

	// Con todo en su sitio no se toca nada.
	for _, f := range []string{"composer.json", "artisan", ".env", "node_modules/vite/package.json"} {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(inst, f)), 0o755)
		_ = os.WriteFile(filepath.Join(inst, f), []byte("x"), 0o644)
	}
	if m := a.revisarHechos(); m != nil {
		t.Fatalf("con todo en su sitio no hay nada que rehacer: %v", m)
	}

	// Se borra la carpeta del código: el código y todo lo que va después se rehace.
	_ = os.RemoveAll(inst)
	r := llamar("/api/estado", nil)
	s := a.Estado.Copia()
	if !s.Hechos["docker"] || s.Hechos["codigo"] || s.Hechos["env"] || s.Hechos["admin"] || s.Instalado || s.Paso != "instalar" {
		t.Fatalf("faltaba el código: %+v", s)
	}
	if len(s.Revisado) == 0 || !strings.Contains(s.Revisado[0], "Código de Flowless") {
		t.Fatalf("tiene que decir qué faltaba: %v", s.Revisado)
	}
	for _, p := range r["pasos"].([]any) {
		if m := p.(map[string]any); m["clave"] == "codigo" && m["hecho"] == true {
			t.Fatal("la pantalla no puede mostrar el código como hecho")
		}
	}
}

// PC de desarrollo Windows: sin la carpeta de herramientas se rehace TODO (es lo primero).
func TestSinHerramientasSeRehaceTodo(t *testing.T) {
	base := t.TempDir()
	m, _ := leerManifiesto(manifiestoJSON)
	d := nuevosDatos()
	d.Perfil, d.Base, d.Carpeta = "dev-windows", base, filepath.Join(base, "instancia")
	a, _ := apiDePrueba(t, d)
	a.Manifiesto = m
	pasos := a.pasosDe("dev-windows")
	a.Estado.Cambiar(func(s *Estado) {
		for _, p := range pasos {
			s.Hechos[p.clave] = true
		}
	})
	if len(a.pila().Piezas()) == 0 {
		t.Skip("el manifiesto no tiene piezas para este sistema")
	}
	if m := a.revisarHechos(); len(m) == 0 {
		t.Fatal("sin herramientas tiene que rehacerse")
	}
	for _, p := range pasos {
		if a.Estado.Copia().Hechos[p.clave] {
			t.Fatalf("«%s» quedó como hecho sin herramientas", p.titulo)
		}
	}
}

// Un programa borrado se dice tal cual (no «The directory name is invalid»), y una carpeta
// de trabajo que falta se vuelve a crear.
func TestCorrerConCosasBorradas(t *testing.T) {
	configAparte(t)
	falta := filepath.Join(t.TempDir(), "herramientas", "postgres", "bin", "initdb")
	ta := NuevasTareas().Lanzar("x", func(ta *Tarea) error {
		return ta.Correr(t.TempDir(), nil, nil, 0, nil, falta)
	})
	esperarTarea(t, ta)
	if e := ta.Vista(0); !strings.Contains(e["error"].(string), "no existe "+falta) || e["accion"] != "reintentar" {
		t.Fatalf("tiene que decir qué falta y ofrecer reintentar: %v", e)
	}

	dir := filepath.Join(t.TempDir(), "datos", "borrada")
	var errC error
	ta = NuevasTareas().Lanzar("y", func(ta *Tarea) error {
		errC = ta.Correr(dir, nil, nil, 10e9, nil, "go", "version")
		return nil
	})
	esperarTarea(t, ta)
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("la carpeta de trabajo tenía que crearse: %v", err)
	}
	var ef *ErrFalta
	if errors.As(errC, &ef) {
		t.Fatalf("un programa del PATH no es «falta»: %v", errC)
	}
}

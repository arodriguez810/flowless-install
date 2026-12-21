package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// Lo «hecho» NO se cree a ciegas: el avance guardado dice qué pasos terminaron, pero si
// alguien borró sus archivos (la carpeta de herramientas, el código, la base) ese paso se
// vuelve a hacer. Cada paso que deja algo en disco dice aquí qué tiene que existir.
//
// Si un paso hecho ya no tiene lo suyo, se desmarca él y TODOS los que van después:
// dependen de él (una base nueva está vacía y hay que volver a migrar, sembrar y crear el
// administrador; un código nuevo no trae vendor ni .env). Todos los pasos son seguros de
// repetir: lo que ya está, se salta adentro.

// faltaDe dice qué falta en disco de un paso marcado como hecho ("" = está todo, o ese
// paso no deja nada que se pueda comprobar en un archivo).
func (a *App) faltaDe(perfil, clave string) string {
	d := a.Estado.Copia()
	if d.Base == "" {
		return ""
	}
	p := a.pila()
	inst := def(d.Carpeta, p.Instancia())
	falta := func(rutas ...string) string {
		for _, r := range rutas {
			if _, err := os.Stat(r); err != nil {
				return r
			}
		}
		return ""
	}
	nativo := perfil == "dev-windows" || perfil == "prod-windows" || perfil == "prod-linux"
	switch clave {
	case "pila":
		if !nativo {
			return ""
		}
		var rutas []string
		for _, x := range p.Piezas() {
			rutas = append(rutas, p.Exe(x.Clave))
		}
		if runtime.GOOS == "windows" {
			rutas = append(rutas, p.Ruta("config", "php.ini"), p.Ruta("config", "cacert.pem"))
		}
		return falta(rutas...)
	case "codigo":
		return falta(filepath.Join(inst, "composer.json"), filepath.Join(inst, "artisan"))
	case "base":
		if perfil == "dev-windows" || perfil == "prod-windows" {
			return falta(p.Ruta("datos", "postgres", "PG_VERSION"))
		}
	case "env":
		return falta(filepath.Join(inst, ".env"))
	case "composer":
		if nativo {
			return falta(filepath.Join(inst, "vendor", "autoload.php"))
		}
	case "npm":
		return falta(filepath.Join(inst, "node_modules", "vite", "package.json"))
	case "compilar":
		if !esProd(perfil) && d.Opciones["vite"] {
			return ""
		}
		return falta(filepath.Join(inst, "public", "build", "manifest.json"))
	}
	return ""
}

// revisarHechos compara el avance guardado con lo que de verdad hay en disco. Desmarca el
// primer paso hecho al que le falta algo y todos los siguientes, y devuelve por qué (una
// línea por paso desmarcado por falta de archivos). Si no hay nada que cambiar, no toca el estado.
func (a *App) revisarHechos() []string {
	d := a.Estado.Copia()
	pasos := a.pasosDe(d.Perfil)
	desde := -1
	var motivos []string
	for i, p := range pasos {
		if !d.Hechos[p.clave] || p.tolerante {
			continue
		}
		if r := a.faltaDe(d.Perfil, p.clave); r != "" {
			motivos = append(motivos, fmt.Sprintf("«%s» estaba hecho, pero ya no está %s: se vuelve a hacer.", p.titulo, r))
			if desde < 0 {
				desde = i
			}
		}
	}
	if desde < 0 {
		return nil
	}
	var claves []string
	for _, p := range pasos[desde:] {
		claves = append(claves, p.clave)
	}
	if len(claves) > 1 {
		motivos = append(motivos, fmt.Sprintf("Por eso también se repiten los %d pasos que van después (dependen de él; lo que ya esté, se salta).", len(claves)-1))
	}
	a.Estado.Cambiar(func(s *Estado) {
		s.Revisado = motivos
		for _, c := range claves {
			delete(s.Hechos, c)
		}
		if s.Instalado {
			s.Instalado = false
			s.Paso = "instalar"
		}
	})
	return motivos
}

// revisarSiLibre: revisarHechos solo si no hay una tarea trabajando (no se desmarca nada a
// mitad de una instalación o de un borrado).
func (a *App) revisarSiLibre() []string {
	if a.Tareas.AlgunaCorriendo() {
		return nil
	}
	return a.revisarHechos()
}

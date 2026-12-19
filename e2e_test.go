package main

import (
	"os"
	"path/filepath"
	"testing"
)

// TestContraUnFlowlessReal: el contrato contra un Flowless de verdad. Solo corre
// con FI_E2E_ORIGEN, FI_E2E_TOKEN y FI_E2E_CLAVE (gasta el token).
func TestContraUnFlowlessReal(t *testing.T) {
	origen, token, clave := os.Getenv("FI_E2E_ORIGEN"), os.Getenv("FI_E2E_TOKEN"), os.Getenv("FI_E2E_CLAVE")
	if origen == "" || token == "" {
		t.Skip("sin FI_E2E_ORIGEN / FI_E2E_TOKEN")
	}
	o, err := NuevoOrigen(origen)
	if err != nil {
		t.Fatal(err)
	}
	c, err := o.Canjear(token, "dev-windows")
	if err != nil {
		t.Fatalf("canjear: %v", err)
	}
	t.Logf("canje: admin=%s perfil=%s código=%+v", c.Administrador.Correo, c.Perfil, c.Codigo)
	if _, err := o.Canjear(token, "dev-windows"); err == nil {
		t.Fatal("el token es de un solo uso")
	} else {
		t.Logf("segundo canje: %v", err)
	}
	if _, err := o.VerificarClave("mala"); err == nil {
		t.Fatal("una contraseña mala no pasa")
	} else {
		t.Logf("contraseña mala: %v", err)
	}
	h, err := o.VerificarClave(clave)
	if err != nil || len(h) < 50 {
		t.Fatalf("contraseña buena: %q %v", h, err)
	}
	if c.Codigo.Disponible {
		dest := filepath.Join(t.TempDir(), "codigo.zip")
		if err := o.DescargarCodigo(&Tarea{Pct: -1}, c, dest); err != nil {
			t.Fatalf("descargar: %v", err)
		}
	}
	if err := o.Instalado("dev-windows", "http://localhost:8080", "prueba-e2e"); err != nil {
		t.Fatalf("instalado: %v", err)
	}
}

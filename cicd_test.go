package main

import (
	"os"
	"strings"
	"testing"
)

func TestPartirRepo(t *testing.T) {
	for _, c := range []struct{ in, d, n string }{
		{"miempresa/flowless", "miempresa", "flowless"},
		{"https://github.com/miempresa/flowless.git", "miempresa", "flowless"},
		{" https://github.com/a-b/c.d_e/ ", "a-b", "c.d_e"},
	} {
		d, n, err := partirRepo(c.in)
		if err != nil || d != c.d || n != c.n {
			t.Errorf("%q → %q %q %v", c.in, d, n, err)
		}
	}
	for _, malo := range []string{"", "solo", "a/b/c", "a b/c", "../x"} {
		if _, _, err := partirRepo(malo); err == nil {
			t.Errorf("%q debió rechazarse", malo)
		}
	}
}

func TestFlujoDelDespliegue(t *testing.T) {
	lin := contenidoFlujo("/opt/flowless", "main", "linux")
	for _, s := range []string{
		"branches: [main]", "workflow_dispatch", etiquetaRunner,
		`"/opt/flowless/flowless-install" --desplegar --base "/opt/flowless" --rama "main"`,
		"FLOWLESS_GIT_TOKEN: ${{ secrets.GITHUB_TOKEN }}", "shell: bash",
	} {
		if !strings.Contains(lin, s) {
			t.Errorf("al flujo de Linux le falta %q:\n%s", s, lin)
		}
	}
	if strings.Contains(lin, "actions/checkout") {
		t.Error("el flujo no debe hacer checkout: trae el código el propio despliegue")
	}
	win := contenidoFlujo(`C:\flowless`, "produccion", "windows")
	if !strings.Contains(win, `flowless-install.exe" --desplegar`) || !strings.Contains(win, "shell: cmd") || !strings.Contains(win, "branches: [produccion]") {
		t.Errorf("flujo de Windows:\n%s", win)
	}
}

func TestPaqueteDelRunner(t *testing.T) {
	sha := strings.Repeat("ab", 32)
	l := liberacionRunner{Tag: "v2.339.1", Body: "notas <!-- BEGIN SHA linux-x64 -->" + sha + "<!-- END SHA linux-x64 --> fin"}
	l.Assets = append(l.Assets, struct {
		Name string `json:"name"`
		URL  string `json:"browser_download_url"`
	}{"actions-runner-linux-x64-2.339.1.tar.gz", "https://ejemplo/runner.tar.gz"})
	url, s, err := paqueteRunner(l, "linux", "amd64")
	if err != nil || s != sha || url == "" {
		t.Fatalf("%q %q %v", url, s, err)
	}
	if _, _, err := paqueteRunner(l, "windows", "amd64"); err == nil {
		t.Error("sin la suma de win-x64 no se debe descargar nada")
	}
}

func TestDesplegarSinTokenNoTocaNada(t *testing.T) {
	base := t.TempDir()
	d := Datos{Perfil: "prod-linux", Base: base, URL: "http://x"}
	if err := guardarConfigServicio(d); err != nil {
		t.Fatal(err)
	}
	os.Unsetenv("FLOWLESS_GIT_TOKEN")
	m, _ := leerManifiesto(manifiestoJSON)
	err := Desplegar(base, "main", m)
	if err == nil || !strings.Contains(err.Error(), "FLOWLESS_GIT_TOKEN") {
		t.Fatalf("esperaba el aviso del token, vino %v", err)
	}
}

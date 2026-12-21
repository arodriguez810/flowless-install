# Flowless Install

Instala **Flowless** paso a paso en Windows, macOS o Linux, sin saber de PHP, bases de datos ni servidores web.

### ⬇️ [Descargar para Windows — última versión](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-windows-amd64.exe)

Ese enlace siempre baja la versión más nueva. Y el programa **se actualiza solo**: cada vez que se abre revisa si hay
una versión nueva, la baja (comprobando su huella) y se vuelve a abrir ya actualizado. La versión que tienes se ve
debajo del nombre, arriba a la izquierda.

## Descargar

| Sistema | Archivo |
|---|---|
| **Windows** (10, 11, Server 2016 o más nuevo) | [flowless-install-windows-amd64.exe](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-windows-amd64.exe) |
| Windows en ARM | [flowless-install-windows-arm64.exe](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-windows-arm64.exe) |
| macOS (Apple Silicon) | [flowless-install-macos-arm64](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-macos-arm64) |
| macOS (Intel) | [flowless-install-macos-intel](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-macos-intel) |
| Linux (x64) | [flowless-install-linux-amd64](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-linux-amd64) |
| Linux (ARM) | [flowless-install-linux-arm64](https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-linux-arm64) |

Todas las versiones y sus huellas (`SHA256SUMS.txt`): [Releases](../../releases).

> **Windows avisa la primera vez** («Windows protegió su PC») porque el programa todavía no está firmado:
> pulsa **Más información → Ejecutar de todas formas**.
>
> **macOS y Linux:** dale permiso de ejecución antes de abrirlo: `chmod +x flowless-install-*`.
> En macOS, si dice que no se puede abrir: clic derecho → **Abrir**.

## Qué hace falta

1. Un **token de instalación**: lo da quien administra un Flowless que ya funciona, en **FLOW → Instalaciones → Nuevo token**. Sirve una sola vez y vence en unos días.
2. La **contraseña del administrador** de la instancia nueva: se la dan junto con el token. Se comprueba en ese Flowless; este programa nunca la guarda.

Sin token no se puede instalar. El código de Flowless se descarga **cifrado** de este repositorio (release «codigo», lo publica
GitHub en cada versión de producción): solo se abre con la llave que entrega el Flowless que emitió el token, después de
comprobar la contraseña. Así ese servidor no carga con las descargas, y el código no queda a la vista.

## Qué se puede instalar

| Tipo | Sistema | Cómo queda |
|---|---|---|
| PC de desarrollo | Windows 10/11 | **Todo nativo**: PHP 8.3, PostgreSQL 16, Node 22, Caddy, Mailpit, Git y Composer en una carpeta (`C:\Flowless`). Sin WSL, sin Docker, sin servicios de Windows. Solo pide permiso de administrador para el runtime de Visual C++ si falta. |
| PC de desarrollo | Linux o macOS | Con Docker, los contenedores de siempre del equipo. |
| Servidor de producción | Windows Server 2016+ | La misma pila nativa (sin herramientas de desarrollo), PostgreSQL como **servicio de Windows** y un servidor web con **HTTPS automático** (Let's Encrypt) si le das un dominio. Arranca solo al encender el servidor (tarea «Flowless» como SYSTEM). Se abre **como administrador**. |
| Servidor de producción | Ubuntu 22.04/24.04 o Debian 12 | nginx, PHP 8.3 (FPM), PostgreSQL 16 y Redis del sistema; un usuario `flowless`; la cola y las tareas como servicios de **systemd**; HTTPS con **certbot** si le das un dominio. Se abre con **sudo**. |

## Cómo se usa

1. Abre el programa: aparece una ventana.
2. Pega la dirección del Flowless de origen y el token.
3. Comprueba la contraseña del administrador.
4. Elige qué instalar y dónde.
5. Pulsa **Instalar**. La primera vez descarga unos 600 MB y tarda entre 10 y 30 minutos; si se corta, al volver retoma donde iba.

Al terminar, el mismo programa es el **panel de Flowless Dev**: abrir Flowless, los correos de prueba, iniciar o detener cada servicio, ver su registro y correr el mantenimiento (migraciones, dependencias, compilar la interfaz). En Windows arranca solo con la sesión (se puede apagar) y deja un acceso «Flowless Dev» en el escritorio.

## Si algo sale mal

**Lo hecho se comprueba en disco.** Si borras a mano la carpeta de Flowless (o una parte: las herramientas, el
código, la base), el instalador lo nota al abrir y al pulsar «Instalar»: vuelve a descargar y configurar lo que falte
y lo que dependa de eso. No hace falta reiniciar nada.

Abajo de cada pantalla está **«¿Algo no va bien?»**:

- **Diagnóstico**: prueba cada pieza (este programa, el Flowless de origen y tu token, el código publicado en
  GitHub, la carpeta) y dice en concreto qué falla y qué hacer. «Copiar el diagnóstico» lo deja listo para enviarlo.
- **Usar otro token**: si el token se revocó, venció o se usó en otro equipo. **Lo ya hecho se conserva**: con
  el token nuevo se sigue donde ibas.
- **Empezar de cero**: olvida el avance y, si quieres, borra el código descargado, la base de datos o las
  herramientas (solo dentro de la carpeta de Flowless).
- **Detener** lo que corre, **Repetir** un paso (y los siguientes) o repetirlo **desde el principio**.
- **Registros de la instalación**: cada intento queda en un archivo, aunque cierres el programa.

Si el programa ni siquiera abre su ventana, ejecútalo con `--reiniciar` (olvida el avance; las carpetas no se
tocan). En Windows: tecla Windows + R y escribe la ruta del archivo seguida de ` --reiniciar`.

## En un servidor Linux sin pantalla

```bash
curl -LO https://github.com/arodriguez810/flowless-install/releases/latest/download/flowless-install-linux-amd64
chmod +x flowless-install-linux-amd64
sudo ./flowless-install-linux-amd64 --consola
```

El programa imprime una dirección `http://127.0.0.1:…` y la línea `ssh -L …` para abrirla desde **tu** computadora
(la interfaz nunca escucha fuera del servidor). Con dominio: antes de instalar, el dominio tiene que apuntar al
servidor y los puertos 80 y 443 estar abiertos.

## Publicar cambios solos (CI/CD)

En un servidor ya instalado, el panel ofrece **«Publicar cambios solos (CI/CD)»**. Con un token de GitHub
(`repo` + `workflow`, o de grano fino con Contents, Workflows y Administration):

1. Sube el código instalado a un repositorio **privado** (lo crea si no existe) con el flujo
   `.github/workflows/desplegar-produccion.yml`.
2. Registra en el servidor un runner de GitHub Actions como servicio (etiqueta `flowless-produccion`),
   descargado de GitHub y comprobado con su sha256.
3. Lanza la primera corrida y te muestra cómo terminó.

Desde entonces, cada push a la rama corre `flowless-install --desplegar` en el propio servidor: modo
mantenimiento, trae el código con el token temporal del job (en el servidor no queda ninguna credencial),
dependencias, migraciones, compilar, cachés y reiniciar. El token que pegas en el panel no se guarda.

## Seguridad

- La interfaz se sirve solo en `127.0.0.1`, con un token por sesión.
- Cada pieza que se descarga se compara con su **sha256** antes de usarse (`manifiesto.json`); el runtime de Visual C++ se comprueba por su firma de Microsoft.
- Lo secreto (la sesión con el origen, el hash del administrador, la clave de la base) queda **sellado**: con DPAPI en Windows, solo legible por tu usuario; con permisos `0600` en macOS y Linux.
- La base de datos y el sitio escuchan solo en `127.0.0.1`.

## Para quien mantiene este repositorio

- Actualizar una pieza de la pila de Windows: cambiar `version`, `urls` y `sha256` en `manifiesto.json` (el sha256 oficial de cada proveedor) y publicar una versión.
- Publicar: `./publicar.sh 0.2.5` (en una máquina de desarrollo con Docker y `gh` en la cuenta arodriguez810): prueba, compila los seis ejecutables con Go en Docker, sube el tag y crea la versión. **Nunca con GitHub Actions.**
- Pruebas locales sin Go instalado: `docker run --rm -v "$PWD":/src -w /src golang:1.26 go test ./...`.
- Prueba contra un Flowless real (gasta un token): `FI_E2E_ORIGEN=… FI_E2E_TOKEN=fit_… FI_E2E_CLAVE=… go test -run TestContraUnFlowlessReal -v`.

# Flowless Install

Instala **Flowless** paso a paso en Windows, macOS o Linux, sin saber de PHP, bases de datos ni servidores web.

**[Descargar la última versión →](../../releases/latest)**

## Qué hace falta

1. Un **token de instalación**: lo da quien administra un Flowless que ya funciona, en **FLOW → Instalaciones → Nuevo token**. Sirve una sola vez y vence en unos días.
2. La **contraseña del administrador** de la instancia nueva: se la dan junto con el token. Se comprueba en ese Flowless; este programa nunca la guarda.

Sin token no se puede instalar: el código de Flowless no está en este repositorio, lo entrega el Flowless que emite el token.

## Qué se puede instalar

| Tipo | Sistema | Cómo queda |
|---|---|---|
| PC de desarrollo | Windows 10/11 | **Todo nativo**: PHP 8.3, PostgreSQL 16, Node 22, Caddy, Mailpit, Git y Composer en una carpeta (`C:\Flowless`). Sin WSL, sin Docker, sin servicios de Windows. Solo pide permiso de administrador para el runtime de Visual C++ si falta. |
| PC de desarrollo | Linux o macOS | Con Docker, los contenedores de siempre del equipo. |
| Servidor de producción | Windows Server | Próxima versión. |
| Servidor de producción | Linux | Próxima versión. |

## Cómo se usa

1. Abre el programa: aparece una ventana.
2. Pega la dirección del Flowless de origen y el token.
3. Comprueba la contraseña del administrador.
4. Elige qué instalar y dónde.
5. Pulsa **Instalar**. La primera vez descarga unos 600 MB y tarda entre 10 y 30 minutos; si se corta, al volver retoma donde iba.

Al terminar, el mismo programa es el **panel de Flowless Dev**: abrir Flowless, los correos de prueba, iniciar o detener cada servicio, ver su registro y correr el mantenimiento (migraciones, dependencias, compilar la interfaz). En Windows arranca solo con la sesión (se puede apagar) y deja un acceso «Flowless Dev» en el escritorio.

## Seguridad

- La interfaz se sirve solo en `127.0.0.1`, con un token por sesión.
- Cada pieza que se descarga se compara con su **sha256** antes de usarse (`manifiesto.json`); el runtime de Visual C++ se comprueba por su firma de Microsoft.
- Lo secreto (la sesión con el origen, el hash del administrador, la clave de la base) queda **sellado**: con DPAPI en Windows, solo legible por tu usuario; con permisos `0600` en macOS y Linux.
- La base de datos y el sitio escuchan solo en `127.0.0.1`.

## Para quien mantiene este repositorio

- Actualizar una pieza de la pila de Windows: cambiar `version`, `urls` y `sha256` en `manifiesto.json` (el sha256 oficial de cada proveedor) y publicar una versión.
- Publicar: `git tag v0.2.0 && git push --tags`. El flujo `.github/workflows/compilar.yml` prueba (Linux y Windows), compila los seis ejecutables y crea la versión.
- Pruebas locales sin Go instalado: `docker run --rm -v "$PWD":/src -w /src golang:1.26 go test ./...`.
- Prueba contra un Flowless real (gasta un token): `FI_E2E_ORIGEN=… FI_E2E_TOKEN=fit_… FI_E2E_CLAVE=… go test -run TestContraUnFlowlessReal -v`.

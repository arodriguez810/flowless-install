## Novedades de la 0.2

- **0.2.7 — lo hecho se comprueba en disco, no en el avance guardado**: antes de instalar (y al abrir, y en el Diagnóstico) cada paso hecho se contrasta con sus archivos: herramientas, código, base de datos, `.env`, dependencias, interfaz compilada. Si borraste una carpeta, ese paso y los que dependen de él se vuelven a descargar y configurar solos. Arreglado: tras borrar la carpeta de herramientas, «Base de datos» fallaba con «The directory name is invalid» y repetir el paso no volvía a bajar PostgreSQL.
- **0.2.6 — salir de cualquier atasco sin pedir otra versión**: abajo de cada pantalla, «¿Algo no va bien?» con **Diagnóstico** (prueba el origen, tu token, el código publicado y la carpeta, y dice qué falla), **Usar otro token** (conserva lo ya hecho), **Empezar de cero** (y, si quieres, borrar el código, la base o las herramientas), **Detener**, **Repetir** un paso y los registros guardados en disco. Un token revocado o vencido se avisa al abrir y el error dice el motivo exacto del servidor (antes: «no se pudo descargar el código»). `--reiniciar` olvida el avance si la ventana no abre.
- **0.2.5**: el código siempre es la última versión publicada (el Flowless de origen ya no tiene que saber cuál es: solo entrega su llave). Arreglado: el paso «Código de Flowless» esperaba 15 minutos y terminaba con «no terminó de preparar el código».
- **El código se baja de GitHub, no del servidor de origen** (0.2.4): se descarga cifrado de este repositorio (release «codigo»); el Flowless de origen solo comprueba la contraseña, entrega la llave y anota el estado. Se comprueba la firma antes de abrirlo.
- **Se actualiza solo**: al abrirse revisa si hay una versión más nueva, la baja comprobando su huella y se vuelve a abrir ya actualizado (desde la 0.2.3; quien tenga una anterior la baja una última vez).
- **Si el Flowless de origen no pudo preparar el código**, se dice por qué en vez de esperar 15 minutos.
- **Nada que escribir sobre el código**: siempre se descarga del Flowless que dio el token (si allá no hay una instancia marcada «para instalar», se instala el código de esa instancia, que se prepara solo). Ya no se pide repositorio, rama ni token de git.
- **Sin ventanas negras**: ningún paso abre una ventana de comandos en Windows mientras se instala.
- **Servidores de producción**: Windows Server (ábrelo como administrador) y Linux (Ubuntu 22.04/24.04, Debian 12/13, con `sudo`). Flowless queda como servicio, arranca solo con el servidor y, con un dominio, sale con HTTPS.
- **Publicar cambios solos (CI/CD)**: desde el panel de un servidor, el código se sube a un repositorio privado de GitHub y cada push se despliega solo.
- En Linux sin pantalla: `sudo ./flowless-install-linux-amd64 --consola` y abre la dirección que imprime.

## Cómo instalar

1. Pide un **token de instalación** a quien administra un Flowless que ya funciona (FLOW → Instalaciones → Nuevo token). Te dará también la contraseña del administrador.
2. Descarga el archivo de tu sistema y ábrelo:
   - **Windows**: `flowless-install-windows-amd64.exe` (Windows puede avisar que es un programa nuevo: «Más información» → «Ejecutar de todas formas»).
   - **Mac**: `flowless-install-macos-arm64` (Apple M1 o más nuevo) o `-macos-intel`. La primera vez: clic derecho → Abrir.
   - **Linux**: `flowless-install-linux-amd64` (`chmod +x` y ejecútalo).
3. Pega la dirección de ese Flowless y el token, comprueba la contraseña, elige qué instalar y pulsa **Instalar**.

`SHA256SUMS.txt` trae la huella de cada archivo.

// Flowless Install: asistente de 5 pasos + panel, sobre la API local (/api/*,
// protegida con el token de esta sesión). Sin dependencias.
'use strict'

const TOKEN = new URLSearchParams(location.search).get('t') || ''
const PASOS = [
  ['token', 'Token'],
  ['clave', 'Administrador'],
  ['perfil', 'Qué instalar'],
  ['instalar', 'Instalar'],
  ['listo', 'Listo'],
]
let S = { estado: {}, perfiles: [], pasos: [] }
let actual = 'token'
let tarea = null
let lineas = []
let sondeo = null
let panel = null
let elegido = ''
let error = ''

const $ = (sel) => document.querySelector(sel)
const esc = (s) => String(s ?? '').replace(/[&<>"']/g, (c) => ({ '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' }[c]))
const peso = (b) => !b ? '' : b > 1e9 ? (b / 1e9).toFixed(1) + ' GB' : (b / 1e6).toFixed(0) + ' MB'

async function api(path, body) {
  const res = await fetch(path, {
    method: body === undefined ? 'GET' : 'POST',
    headers: { 'X-Token': TOKEN, 'Content-Type': 'application/json' },
    body: body === undefined ? undefined : JSON.stringify(body),
  })
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw Object.assign(new Error(data.error || 'Algo salió mal (' + res.status + ')'), data)
  return data
}

// El paso sale del avance guardado: si se cierra a mitad, al volver sigue ahí.
function pasoDelEstado(e) {
  if (e.instalado) return 'listo'
  if (!e.origen || !e.admin_correo) return 'token'
  if (!e.clave_ok || !S.tiene_hash) return 'clave'
  if (!e.perfil) return 'perfil'
  return 'instalar'
}

async function cargar(forzarPaso) {
  if (!TOKEN) {
    $('#vista').innerHTML = '<div class="malo">Abre Flowless Install desde su programa: esta página necesita la dirección completa que él te da.</div>'
    return
  }
  S = await api('/api/estado')
  $('#version').textContent = S.version
  actual = forzarPaso || pasoDelEstado(S.estado)
  if (S.tarea && !tarea) seguir(S.tarea)
  pintar()
}

function ir(p) { actual = p; error = ''; pintar(); window.scrollTo(0, 0) }

function pintarPasos() {
  const i = PASOS.findIndex(([k]) => k === actual)
  $('#pasos').innerHTML = PASOS.map(([k, t], n) =>
    `<li class="${k === actual ? 'actual' : n < i ? 'hecho' : ''}"><span class="n">${n + 1}</span>${esc(t)}</li>`).join('')
}

function pintar() {
  pintarPasos()
  const v = { token: vToken, clave: vClave, perfil: vPerfil, instalar: vInstalar, listo: vListo }[actual]
  $('#vista').innerHTML = v()
  enlazar()
}

const malo = () => error ? `<div class="malo">${esc(error)}</div>` : ''

// ── 1. Token ────────────────────────────────────────────────────────────────

function vToken() {
  const e = S.estado
  return `
  <h1>Instalar Flowless</h1>
  <p class="sub">Para instalar hace falta un <b>token</b> que te da alguien de un Flowless que ya funciona
  (<b>FLOW → Instalaciones → Nuevo token</b>). Sirve una sola vez y vence en unos días.</p>
  <div class="tarjeta">
    <label for="origen">Dirección de ese Flowless</label>
    <input type="text" id="origen" placeholder="https://flowless.tuempresa.com" value="${esc(e.origen || '')}" autocomplete="url">
    <label for="tok">Token de instalación</label>
    <input type="password" id="tok" placeholder="fit_…" autocomplete="off" spellcheck="false">
    ${malo()}
    <div class="acciones"><span></span><button class="btn" id="canjear">Continuar</button></div>
  </div>
  <p class="sub">El token se gasta al continuar. Si se te pierde a mitad, pide uno nuevo: el que ya se usó no vuelve a servir.</p>`
}

async function canjear() {
  error = ''
  const btn = $('#canjear'); btn.disabled = true; btn.textContent = 'Comprobando…'
  try {
    await api('/api/canjear', { origen: $('#origen').value, token: $('#tok').value.trim() })
    await cargar('clave')
  } catch (e) { error = e.message; pintar() }
}

// ── 2. Contraseña del administrador ─────────────────────────────────────────

function vClave() {
  const e = S.estado
  return `
  <h1>Administrador</h1>
  <p class="sub">El token es de <b>${esc(e.origen_nombre)}</b>. La instancia nueva tendrá este administrador:</p>
  <div class="tarjeta rejilla">
    <div class="dato"><small>Nombre</small><b>${esc(e.admin_nombre)}</b></div>
    <div class="dato"><small>Correo</small><b>${esc(e.admin_correo)}</b></div>
  </div>
  <div class="tarjeta">
    <label for="clave">Contraseña del administrador</label>
    <input type="password" id="clave" autocomplete="off">
    <p class="sub" style="margin:6px 0 0">Te la dio quien creó el token. Se comprueba en ${esc(e.origen_nombre)} y no se guarda en este equipo.</p>
    ${malo()}
    <div class="acciones"><button class="btn sec" id="otroToken">Usar otro token</button><button class="btn" id="verificar">Comprobar</button></div>
  </div>`
}

async function verificar() {
  error = ''
  const btn = $('#verificar'); btn.disabled = true; btn.textContent = 'Comprobando…'
  try {
    await api('/api/clave', { clave: $('#clave').value })
    await cargar('perfil')
  } catch (e) {
    error = e.message
    if (e.restantes === 0 && e.codigo !== '') error += ' Usa «Usar otro token».'
    pintar()
  }
}

// ── 3. Qué instalar ─────────────────────────────────────────────────────────

function vPerfil() {
  const e = S.estado
  if (!elegido) elegido = e.perfil || (S.perfiles.find((p) => p.elegible) || {}).perfil?.clave || ''
  const cod = e.codigo || {}
  const ops = e.opciones || {}
  const cards = S.perfiles.map((x) => {
    const p = x.perfil
    return `<div class="opcion ${p.clave === elegido ? 'elegida' : ''} ${x.elegible ? '' : 'apagada'}" data-perfil="${esc(p.clave)}" data-ok="${x.elegible ? 1 : 0}">
      <h2>${esc(p.nombre)}</h2><p>${esc(p.descripcion)}</p>${x.motivo ? `<p class="sub" style="margin:6px 0 0">${esc(x.motivo)}</p>` : ''}</div>`
  }).join('')
  const nativo = elegido === 'dev-windows'
  const prod = elegido.startsWith('prod-')
  const baseDef = elegido === 'prod-linux' ? S.bases?.['prod-linux'] : S.base_sugerida
  const baseVal = e.perfil === elegido && e.base ? e.base : baseDef
  const ayudaBase = prod
    ? (elegido === 'prod-linux'
      ? 'Ahí quedan Node, el código y los registros. PHP, PostgreSQL y nginx se instalan del sistema.'
      : 'Ahí quedan las herramientas, la base de datos, los registros y el código (unos 3 GB). Mejor una ruta corta, sin espacios.')
    : nativo
      ? 'Ahí quedan las herramientas, la base de datos, los registros y el código (unos 3 GB). Mejor una ruta corta, sin espacios.'
      : 'Ahí queda el código; Docker guarda la base en sus volúmenes.'
  let aviso = ''
  if (elegido === 'prod-windows' && !S.admin) {
    aviso = `<div class="tarjeta aviso"><h2>Hace falta abrirlo como administrador</h2>
      <p>Un servidor instala servicios, abre el cortafuegos y crea una tarea que arranca con Windows.
      Reábrelo como administrador <b>con tu misma cuenta</b> (así sigue donde ibas):</p>
      <div class="acciones"><span></span><button class="btn" id="elevar">Reabrir como administrador</button></div></div>`
  } else if (elegido === 'prod-linux' && !S.admin) {
    aviso = `<div class="tarjeta aviso"><h2>Hace falta root</h2>
      <p>Cierra este programa y vuelve a abrirlo con <code>sudo</code>. En un servidor sin pantalla:
      <code>sudo ./flowless-install-linux-amd64 --consola</code> y sigue las instrucciones que imprime.</p></div>`
  }
  return `
  <h1>Qué instalar</h1>
  <p class="sub">Elige el tipo de instalación. Solo se pueden elegir las que sirven en este equipo con tu token.</p>
  <div class="rejilla" style="grid-template-columns:repeat(auto-fit,minmax(240px,1fr))">${cards}</div>
  <div class="tarjeta" style="margin-top:14px">
    <h2>Dónde</h2>
    <label for="base">Carpeta de Flowless</label>
    <input type="text" id="base" value="${esc(baseVal)}">
    <p class="sub" style="margin:6px 0 0">${ayudaBase}</p>
  </div>
  ${prod ? `<div class="tarjeta">
    <h2>Dirección</h2>
    <label for="dominio">Dominio (opcional)</label>
    <input type="text" id="dominio" value="${esc(e.dominio || '')}" placeholder="flowless.tuempresa.com" autocomplete="off">
    <p class="sub" style="margin:6px 0 0">Con dominio, Flowless queda con <b>HTTPS</b> (certificado gratuito de Let's Encrypt, se renueva solo).
    Antes de instalar, el dominio tiene que apuntar a este servidor y los puertos 80 y 443 estar abiertos.
    Sin dominio queda en <b>http://</b> con la dirección IP del servidor.</p>
    <label for="correoTls">Correo para avisos del certificado</label>
    <input type="text" id="correoTls" value="${esc(e.correo_tls || e.admin_correo || '')}" autocomplete="off">
  </div>` : ''}
  ${aviso}
  <div class="tarjeta">
    <h2>Código</h2>
    ${cod.disponible
      ? `<p>Se instala <b>${esc(cod.nombre)}</b> (${peso(cod.peso)}), la versión que ${esc(e.origen_nombre)} marcó «para instalar».</p>`
      : `<p>${esc(e.origen_nombre)} no tiene ninguna versión marcada «para instalar». Puedes traer el código de un repositorio:</p>
         <label for="repo">Repositorio (https://…)</label><input type="text" id="repo" value="${esc(cod.repo || '')}" placeholder="https://github.com/empresa/flowless.git">
         <div class="fila"><div style="flex:1"><label for="rama">Rama</label><input type="text" id="rama" value="${esc(cod.rama || '')}" placeholder="main"></div>
         <div style="flex:2"><label for="repoToken">Token del repositorio (si es privado)</label><input type="password" id="repoToken" autocomplete="off"></div></div>
         <p class="sub" style="margin:6px 0 0">El token del repositorio no se guarda: solo se usa para clonar.</p>`}
  </div>
  ${nativo ? `<div class="tarjeta">
    <h2>Opciones</h2>
    <label class="linea"><input type="checkbox" id="opVite" ${ops.vite !== false ? 'checked' : ''}> Servidor de desarrollo (Vite): ves al instante cada cambio de pantalla</label>
    <label class="linea"><input type="checkbox" id="opArranque" ${ops.arranque !== false ? 'checked' : ''}> Arrancar Flowless al entrar a Windows</label>
    <label class="linea"><input type="checkbox" id="opAcceso" ${ops.acceso !== false ? 'checked' : ''}> Acceso «Flowless Dev» en el escritorio</label>
  </div>` : ''}
  ${malo()}
  <div class="acciones"><span></span><button class="btn" id="elegir" ${elegido ? '' : 'disabled'}>Continuar</button></div>`
}

async function elegirPerfil() {
  error = ''
  const cuerpo = { perfil: elegido, base: $('#base').value, opciones: {} }
  if ($('#repo')) { cuerpo.repo = $('#repo').value; cuerpo.rama = $('#rama').value; cuerpo.repoToken = $('#repoToken').value }
  if ($('#opVite')) cuerpo.opciones = { vite: $('#opVite').checked, arranque: $('#opArranque').checked, acceso: $('#opAcceso').checked }
  if ($('#dominio')) { cuerpo.dominio = $('#dominio').value; cuerpo.correoTls = $('#correoTls').value }
  try {
    await api('/api/perfil', cuerpo)
    await cargar('instalar')
  } catch (e) { error = e.message; pintar() }
}

// ── 4. Instalar ─────────────────────────────────────────────────────────────

function vInstalar() {
  const t = tarea || {}
  const corriendo = t.estado === 'corriendo'
  const lista = (S.pasos || []).map((p) => {
    const ahora = corriendo && t.paso && pasoActualEs(p, t.paso)
    const ic = p.hecho ? '✓' : ahora ? '⏳' : '·'
    return `<li class="${ahora ? 'ahora' : ''}"><span class="ic">${ic}</span>${esc(p.titulo)}</li>`
  }).join('')
  const pct = corriendo && t.pct >= 0 ? `<div class="barra"><i style="width:${t.pct}%"></i></div>` : ''
  return `
  <h1>Instalar</h1>
  <p class="sub">${esc(S.estado.base)} · ${esc((S.perfiles.find((x) => x.perfil.clave === S.estado.perfil) || {}).perfil?.nombre || '')}.
  La primera vez descarga unos 600 MB y tarda entre 10 y 30 minutos. Si se corta, al volver retoma donde iba (no cierres el programa mientras instala).</p>
  <div class="tarjeta"><ul class="lista-pasos">${lista}</ul>${pct}</div>
  ${t.estado === 'fallo' ? `<div class="malo"><b>No se pudo terminar:</b> ${esc(t.error)}</div>` : ''}
  ${malo()}
  <details ${t.estado === 'fallo' ? 'open' : ''}><summary>Ver el detalle</summary><div class="registro" id="registro">${esc(lineas.join('\n'))}</div></details>
  <div class="acciones">
    <button class="btn sec" id="cambiar" ${corriendo ? 'disabled' : ''}>Cambiar qué instalar</button>
    <button class="btn" id="instalar" ${corriendo ? 'disabled' : ''}>${corriendo ? 'Instalando…' : t.estado === 'fallo' ? 'Reintentar' : 'Instalar'}</button>
  </div>`
}

function pasoActualEs(p, fase) {
  // La fase de la tarea es el título del paso (o una sub-fase de «Herramientas»).
  if (fase === p.titulo) return true
  const primero = (S.pasos || []).find((x) => !x.hecho)
  return primero && primero.clave === p.clave
}

async function instalar() {
  error = ''
  try {
    const t = await api('/api/instalar', {})
    seguir(t.id)
  } catch (e) { error = e.message; pintar() }
}

function seguir(id) {
  clearInterval(sondeo)
  lineas = []
  tarea = { id, estado: 'corriendo' }
  let ocupado = false
  sondeo = setInterval(async () => {
    if (ocupado) return
    ocupado = true
    try {
      const t = await api('/api/tarea?id=' + encodeURIComponent(id) + '&desde=' + lineas.length)
      lineas = lineas.concat(t.lineas || [])
      tarea = t
      if (t.estado !== 'corriendo') {
        clearInterval(sondeo)
        await cargar(t.estado === 'ok' && tarea.titulo === 'Instalar Flowless' ? 'listo' : undefined)
        return
      }
      S = await api('/api/estado')
      if (actual === 'instalar') {
        // Se repinta conservando el registro abierto y, si estaba al final, pegado al final.
        const r = $('#registro')
        const abierto = r && r.closest('details').open
        const abajo = !r || r.scrollTop + r.clientHeight >= r.scrollHeight - 20
        pintar()
        const r2 = $('#registro')
        if (r2) { if (abierto) r2.closest('details').open = true; if (abajo) r2.scrollTop = r2.scrollHeight }
      } else if (actual === 'listo') pintarPanelTarea()
    } catch (e) { /* la API puede tardar con el disco ocupado: se reintenta */ } finally { ocupado = false }
  }, 1000)
}

// ── 5. Listo / panel ────────────────────────────────────────────────────────

function vListo() {
  const e = S.estado
  const svc = S.servicios || []
  const prod = (e.perfil || '').startsWith('prod-')
  const porServicio = S.por_servicio !== false
  const filas = svc.map((s) => `
    <div class="servicio">
      <span class="punto ${esc(s.estado)}"></span>
      <div><b>${esc(s.nombre)}</b><small>${estadoTexto(s)}${s.error ? ' · ' + esc(s.error) : ''}</small></div>
      <div class="fila">
        ${!porServicio ? '' : s.estado === 'detenido'
          ? `<button class="btn peq" data-svc="${esc(s.clave)}" data-acc="iniciar">Iniciar</button>`
          : `<button class="btn sec peq" data-svc="${esc(s.clave)}" data-acc="reiniciar">Reiniciar</button><button class="btn sec peq" data-svc="${esc(s.clave)}" data-acc="detener">Detener</button>`}
        <button class="btn sec peq" data-log="${esc(s.clave)}">Registro</button>
      </div>
    </div>`).join('')
  return `
  <h1>Flowless está listo</h1>
  <p class="sub">Entra con <b>${esc(e.admin_correo)}</b> y la contraseña que te dieron.${prod ? ' Configura el correo de salida en Configuración → Correo: de fábrica los correos solo se anotan en el registro.' : ''}</p>
  <div class="tarjeta fila entre">
    <div class="dato"><small>Dirección</small><b class="grande">${esc(e.url)}</b></div>
    <div class="fila">
      <button class="btn" data-abrir="flowless">Abrir Flowless</button>
      ${e.perfil === 'dev-windows' ? '<button class="btn sec" data-abrir="correos">Correos de prueba</button>' : ''}
      <button class="btn sec" data-abrir="carpeta">Carpeta del código</button>
    </div>
  </div>
  ${svc.length ? `<div class="tarjeta"><div class="fila entre"><h2>Servicios</h2><div class="fila">
      <button class="btn sec peq" data-svc="todos" data-acc="reiniciar">Reiniciar todo</button>
      <button class="btn sec peq" data-svc="todos" data-acc="detener">Detener todo</button>
      <button class="btn peq" data-svc="todos" data-acc="iniciar">Iniciar todo</button></div></div>${filas}
      ${prod ? `<p class="sub" style="margin:12px 0 0">Arranca solo al encender el servidor${e.perfil === 'prod-linux' ? ' (systemd)' : ' (tarea «Flowless»)'}.${!S.admin ? ' Para iniciar o detener, abre este programa como administrador.' : ''}</p>`
        : `<label class="linea" style="margin-top:12px"><input type="checkbox" id="arranque" ${S.arranque ? 'checked' : ''}> Arrancar al entrar a ${S.sistema === 'windows' ? 'Windows' : 'la sesión'}</label>`}
    </div>` : `<div class="tarjeta"><h2>Contenedores</h2><div class="fila">
      <button class="btn peq" data-svc="todos" data-acc="iniciar">Iniciar</button>
      <button class="btn sec peq" data-svc="todos" data-acc="reiniciar">Reiniciar</button>
      <button class="btn sec peq" data-svc="todos" data-acc="detener">Detener</button></div></div>`}
  <div class="tarjeta"><h2>Mantenimiento</h2>
    <p class="sub">Después de traer cambios del código.</p>
    <div class="fila">
      <button class="btn sec peq" data-mant="migrar">Migraciones pendientes</button>
      <button class="btn sec peq" data-mant="dependencias">Actualizar dependencias</button>
      <button class="btn sec peq" data-mant="compilar">Compilar la interfaz</button>
      <button class="btn sec peq" data-mant="limpiar">Limpiar cachés</button>
      ${svc.length ? '<button class="btn sec peq" data-abrir="logs">Carpeta de registros</button>' : ''}
    </div>
    <div id="panelTarea"></div>
  </div>
  ${prod ? tarjetaCICD(e) : ''}
  <div id="log"></div>
  ${malo()}
  <div class="acciones"><button class="btn sec" id="olvidar">Instalar otra vez desde cero</button>
    <button class="btn sec" id="salir">${svc.length && !prod ? 'Cerrar y detener Flowless' : 'Cerrar'}</button></div>`
}

// CI/CD de la mano: un repositorio privado + un runner en este servidor. El token
// de GitHub viaja solo en esta petición y no se guarda.
function tarjetaCICD(e) {
  const listo = !!e.cicd_repo
  return `<div class="tarjeta"><h2>Publicar cambios solos (CI/CD)</h2>
    ${listo ? `<p class="sub">Cada push a <b>${esc(e.cicd_rama || 'main')}</b> de
      <a href="https://github.com/${esc(e.cicd_repo)}/actions" target="_blank" rel="noopener">${esc(e.cicd_repo)}</a>
      se despliega aquí solo (migra, compila y reinicia). Puedes volver a armarlo con otro repositorio.</p>` :
    `<p class="sub">Sube este código a un repositorio <b>privado</b> de GitHub y deja este servidor escuchando:
      cada push se publica solo. Necesitas un token de GitHub con permiso <code>repo</code> y <code>workflow</code>
      (classic) o, en uno de grano fino, «Contents», «Workflows» y «Administration» de lectura y escritura.</p>`}
    ${!S.admin ? `<p class="sub">Hay que ${S.sistema === 'windows' ? 'abrir este programa como administrador' : 'correr este programa con sudo'}: se registra un servicio.</p>` : ''}
    <label>Token de GitHub</label><input id="cicdToken" type="password" autocomplete="off" placeholder="ghp_… o github_pat_…">
    <label>Repositorio (dueño/nombre)</label><input id="cicdRepo" value="${esc(e.cicd_repo || '')}" placeholder="miempresa/flowless">
    <label class="linea"><input type="checkbox" id="cicdCrear" ${listo ? '' : 'checked'}> Crearlo si no existe (privado)</label>
    <label>Rama que se publica</label><input id="cicdRama" value="${esc(e.cicd_rama || 'main')}">
    <div class="fila" style="margin-top:12px"><button class="btn" id="cicd" ${!S.admin ? 'disabled' : ''}>${listo ? 'Volver a armar' : 'Armar el CI/CD'}</button></div>
  </div>`
}

function estadoTexto(s) {
  const t = { corriendo: 'Funcionando', detenido: 'Detenido', arrancando: 'Arrancando…', fallando: 'Se cayó: reintentando' }[s.estado] || s.estado
  const extra = []
  if (s.puerto) extra.push('puerto ' + s.puerto)
  if (s.reinicios > 0) extra.push(s.reinicios + ' reinicio(s)')
  return t + (extra.length ? ' · ' + extra.join(' · ') : '')
}

function pintarPanelTarea() {
  const box = $('#panelTarea')
  if (!box || !tarea) return
  const t = tarea
  box.innerHTML = `<p style="margin-top:10px"><b>${esc(t.titulo || '')}</b>: ${t.estado === 'corriendo' ? 'en curso…' : t.estado === 'ok' ? 'listo ✓' : esc(t.error)}</p>
    <div class="registro" style="height:200px">${esc(lineas.slice(-400).join('\n'))}</div>`
  const r = box.querySelector('.registro'); r.scrollTop = r.scrollHeight
}

async function refrescarPanel() {
  if (actual !== 'listo') return
  try {
    const n = await api('/api/estado')
    S = n
    // Solo se repinta la lista de servicios si no hay registro abierto (no perder el scroll).
    if (!$('#log').innerHTML && !(tarea && tarea.estado === 'corriendo')) pintar()
  } catch (e) { /* sin red local momentánea */ }
}

// ── Eventos ─────────────────────────────────────────────────────────────────

function enlazar() {
  const on = (id, fn) => { const el = $('#' + id); if (el) el.onclick = fn }
  on('canjear', canjear)
  on('verificar', verificar)
  on('otroToken', () => ir('token'))
  on('elegir', elegirPerfil)
  on('instalar', instalar)
  on('cambiar', () => ir('perfil'))
  on('olvidar', async () => {
    if (!confirmar('Esto detiene Flowless y olvida la instalación (la carpeta y la base NO se borran). ¿Seguir?')) return
    await api('/api/olvidar', {}); tarea = null; await cargar('token')
  })
  on('elevar', async () => {
    try {
      const r = await api('/api/elevar', {})
      if (r.ya) { await cargar('perfil'); return }
      $('#vista').innerHTML = '<h1>Abriendo como administrador…</h1><p class="sub">Acepta el aviso de Windows. Esta ventana se puede cerrar: la nueva sigue donde ibas.</p>'
    } catch (e) { error = e.message; pintar() }
  })
  on('cicd', async () => {
    const token = $('#cicdToken').value.trim()
    const repo = $('#cicdRepo').value.trim()
    if (!token || !repo) { error = 'Escribe el token de GitHub y el repositorio.'; pintar(); return }
    try {
      const t = await api('/api/cicd', { token, repo, rama: $('#cicdRama').value.trim(), crear: $('#cicdCrear').checked })
      $('#cicdToken').value = ''
      seguir(t.id)
    } catch (e) { error = e.message; pintar() }
  })
  on('salir', async () => {
    const prod = (S.estado.perfil || '').startsWith('prod-')
    await api('/api/salir', { detener: !prod })
    $('#vista').innerHTML = '<h1>Hasta luego</h1><p class="sub">Puedes cerrar esta ventana. Para volver, abre «Flowless Dev» o Flowless Install.</p>'
  })
  const tok = $('#tok'); if (tok) tok.onkeydown = (ev) => { if (ev.key === 'Enter') canjear() }
  const cl = $('#clave'); if (cl) { cl.focus(); cl.onkeydown = (ev) => { if (ev.key === 'Enter') verificar() } }
  document.querySelectorAll('[data-perfil]').forEach((el) => {
    el.onclick = () => { if (el.dataset.ok === '1') { elegido = el.dataset.perfil; pintar() } }
  })
  document.querySelectorAll('[data-abrir]').forEach((el) => {
    el.onclick = () => api('/api/abrir', { que: el.dataset.abrir }).catch((e) => { error = e.message; pintar() })
  })
  document.querySelectorAll('[data-svc]').forEach((el) => {
    el.onclick = async () => {
      el.disabled = true
      try {
        const r = await api('/api/servicio', { clave: el.dataset.svc, accion: el.dataset.acc })
        if (r && r.id) seguir(r.id)
        await refrescarPanel()
      } catch (e) { error = e.message; pintar() }
    }
  })
  document.querySelectorAll('[data-log]').forEach((el) => {
    el.onclick = async () => {
      const l = await api('/api/log?clave=' + encodeURIComponent(el.dataset.log)).catch((e) => [e.message])
      $('#log').innerHTML = `<div class="tarjeta"><div class="fila entre"><h2>Registro: ${esc(el.dataset.log)}</h2><button class="btn sec peq" id="cerrarLog">Cerrar</button></div>
        <div class="registro">${esc((l || []).join('\n'))}</div></div>`
      const r = $('#log .registro'); r.scrollTop = r.scrollHeight
      $('#cerrarLog').onclick = () => { $('#log').innerHTML = '' }
    }
  })
  document.querySelectorAll('[data-mant]').forEach((el) => {
    el.onclick = async () => {
      try { const t = await api('/api/mantenimiento', { accion: el.dataset.mant }); seguir(t.id) } catch (e) { error = e.message; pintar() }
    }
  })
  const arr = $('#arranque')
  if (arr) arr.onchange = () => api('/api/opciones', { arranque: arr.checked }).catch((e) => { error = e.message; pintar() })
  if (actual === 'listo') pintarPanelTarea()
}

// La ventana nativa de Windows (Edge --app) sí muestra confirm(); es lo único nativo que se usa.
function confirmar(texto) { return window.confirm(texto) }

setInterval(refrescarPanel, 4000)
cargar().catch((e) => { $('#vista').innerHTML = `<div class="malo">${esc(e.message)}</div>` })

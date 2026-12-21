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
let diag = null        // resultado del diagnóstico (null = cerrado)
let cero = null        // panel «Empezar de cero» ({opciones, bloqueado, base} o null)
let sesionMala = ''    // el origen dijo que el token ya no vale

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

// Al abrir a mitad de una instalación se pregunta (una vez) si el token sigue valiendo:
// así un token revocado o vencido se ve antes de instalar, no tras 10 minutos.
async function comprobarSesion() {
  if (!S.estado || S.estado.instalado || !S.estado.admin_correo) return
  try {
    const r = await api('/api/sesion')
    sesionMala = r.valida ? '' : (r.mensaje || 'El token de esta instalación ya no vale.')
    if (sesionMala) pintar()
  } catch (e) { /* sin red: no se concluye nada */ }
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
  $('#vista').innerHTML = avisoSesion() + v() + vAyuda()
  enlazar()
}

const malo = () => error ? `<div class="malo">${esc(error)}</div>` : ''

function avisoSesion() {
  if (!sesionMala || actual === 'token' || actual === 'listo') return ''
  return `<div class="tarjeta aviso"><h2>El token de esta instalación ya no vale</h2>
    <p>${esc(sesionMala)}</p>
    <p class="sub">Pide un token nuevo en <b>FLOW → Instalaciones</b> y úsalo aquí: <b>lo ya hecho se conserva</b>.</p>
    <div class="acciones"><span></span><button class="btn" data-ayuda="token">Usar otro token</button></div></div>`
}

// ── ¿Algo no va bien? (en todas las pantallas) ──────────────────────────────

const ICONO = { ok: '✓', mal: '✗', aviso: '!', info: 'i' }
const TXT_ACCION = { token: 'Usar otro token', cero: 'Empezar de cero', repetir: 'Repetir el paso desde el principio' }
const TXT_BORRAR = {
  codigo: ['El código descargado', 'La carpeta «instancia» y la descarga del código (se vuelve a bajar).'],
  base: ['La base de datos', 'Todo lo que guardaste en este Flowless se pierde.'],
  herramientas: ['Las herramientas', 'PHP, PostgreSQL, Node… (unos 600 MB que se vuelven a bajar).'],
}

function vAyuda() {
  const e = S.estado || {}
  const corriendo = tarea && tarea.estado === 'corriendo'
  const conToken = !!e.origen && !e.instalado && actual !== 'token'
  let html = `<details class="ayuda" ${diag || cero ? 'open' : ''}><summary>¿Algo no va bien? Diagnóstico, otro token o empezar de cero</summary>
    <div class="tarjeta">
      <div class="fila">
        <button class="btn sec peq" data-ayuda="diagnostico">Diagnóstico</button>
        ${conToken ? '<button class="btn sec peq" data-ayuda="token">Usar otro token</button>' : ''}
        <button class="btn sec peq" data-ayuda="cero">Empezar de cero…</button>
        <button class="btn sec peq" data-abrir="registros">Registros de la instalación</button>
        ${corriendo ? '<button class="btn sec peq" data-ayuda="detener">Detener lo que corre</button>' : ''}
      </div>
      <p class="sub" style="margin:8px 0 0">Usar otro token conserva lo ya hecho. Si el programa no abre, ejecútalo con
      <code>--reiniciar</code> (olvida el avance; las carpetas no se tocan).</p>`
  if (diag) {
    html += `<h2 style="margin-top:14px">Diagnóstico</h2>` + (diag === 'cargando' ? '<p class="sub">Probando cada pieza…</p>' :
      `<ul class="diag">${diag.map((p) => `<li class="d-${esc(p.estado)}"><span class="ic">${ICONO[p.estado] || '·'}</span>
        <div><b>${esc(p.nombre)}</b><small>${esc(p.detalle)}</small>
        ${p.accion && TXT_ACCION[p.accion] ? `<button class="btn peq" data-ayuda="${esc(p.accion)}">${TXT_ACCION[p.accion]}</button>` : ''}</div></li>`).join('')}</ul>
        <div class="fila"><button class="btn sec peq" data-ayuda="copiarDiag">Copiar el diagnóstico</button>
        <button class="btn sec peq" data-ayuda="cerrarDiag">Cerrar</button></div>`)
  }
  if (cero) {
    html += `<h2 style="margin-top:14px">Empezar de cero</h2>
      <p>Se olvida el avance (token, administrador, qué instalar) y se vuelve al primer paso.</p>`
    if (cero.bloqueado) {
      html += `<p class="sub">Flowless ya está instalado como servidor: aquí solo se olvida el avance; sus carpetas y servicios no se tocan.</p>`
    } else if ((cero.opciones || []).length) {
      html += `<p class="sub">Además, puedes borrar de <b>${esc(cero.base)}</b>:</p>` + cero.opciones.map((k) =>
        `<label class="linea"><input type="checkbox" data-borrar="${esc(k)}"> <b>${esc(TXT_BORRAR[k][0])}</b> — ${esc(TXT_BORRAR[k][1])}</label>`).join('')
    }
    html += `<div class="fila" style="margin-top:10px"><button class="btn sec peq" data-ayuda="cerrarCero">Cancelar</button>
      <button class="btn peq peligro" data-ayuda="confirmarCero">Empezar de cero</button></div>`
  }
  return html + '</div></details>'
}

async function ayuda(que) {
  error = ''
  try {
    switch (que) {
      case 'diagnostico':
        diag = 'cargando'; pintar()
        diag = (await api('/api/diagnostico')).pruebas || []
        break
      case 'cerrarDiag': diag = null; break
      case 'copiarDiag':
        await copiar((Array.isArray(diag) ? diag : []).map((p) => `[${p.estado}] ${p.nombre}: ${p.detalle}`).join('\n'))
        return
      case 'token':
        await api('/api/otro-token', {})
        tarea = null; diag = null; cero = null; sesionMala = ''
        await cargar('token')
        return
      case 'detener':
        await api('/api/detener', {})
        break
      case 'cero':
        cero = await api('/api/borrables')
        break
      case 'cerrarCero': cero = null; break
      case 'confirmarCero': {
        const borrar = [...document.querySelectorAll('[data-borrar]')].filter((x) => x.checked).map((x) => x.dataset.borrar)
        if (borrar.includes('base') && !confirmar('Se borra la base de datos de este Flowless: lo que guardaste se pierde. ¿Seguir?')) return
        const r = await api('/api/olvidar', { borrar })
        cero = null; diag = null; sesionMala = ''; tarea = null
        if (r && r.id && r.estado) { seguir(r.id); await cargar('instalar'); return }
        await cargar('token')
        return
      }
      case 'repetir':
        await repetir(tarea?.paso_clave || S.estado.ultimo_error?.paso, true)
        return
    }
  } catch (e) { error = e.message }
  pintar()
}

async function repetir(paso, limpiar) {
  if (!paso) return
  if (limpiar && !confirmar('Se borra lo que dejó ese paso y se vuelve a hacer desde el principio. ¿Seguir?')) return
  const r = await api('/api/repetir', { paso, limpiar })
  if (r && r.id && r.estado) seguir(r.id)
  else { tarea = null; await cargar('instalar') }
}

async function copiar(texto) {
  try { await navigator.clipboard.writeText(texto) } catch (e) {
    const ta = document.createElement('textarea'); ta.value = texto; document.body.appendChild(ta); ta.select()
    try { document.execCommand('copy') } catch (e2) { /* nada */ }
    ta.remove()
  }
}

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
  ${Object.values(e.hechos || {}).some(Boolean) ? `<p class="sub">Ya hay avance guardado en <b>${esc(e.base)}</b>: con el token nuevo se sigue desde ahí. Para empezar desde nada, abre «¿Algo no va bien?» → «Empezar de cero».</p>` : ''}
  <p class="sub">El token se gasta al continuar. Si se te pierde a mitad, pide uno nuevo: el que ya se usó no vuelve a servir.</p>`
}

async function canjear() {
  error = ''
  const btn = $('#canjear'); btn.disabled = true; btn.textContent = 'Comprobando…'
  try {
    await api('/api/canjear', { origen: $('#origen').value, token: $('#tok').value.trim() })
    sesionMala = ''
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
    sesionMala = ''
    await cargar()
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
    ${cod.fuente === 'github'
      ? `<p>Se instala <b>${esc(cod.nombre)}</b>, la versión publicada de ${esc(e.origen_nombre)}. Se descarga cifrada del repositorio de Flowless Install y se abre con la llave que da ${esc(e.origen_nombre)} tras comprobar la contraseña. No tienes que hacer nada.</p>`
      : cod.disponible
      ? `<p>Se instala <b>${esc(cod.nombre)}</b> (${peso(cod.peso)}), la versión que ${esc(e.origen_nombre)} marcó «para instalar».</p>`
      : `<p>Se instala el código de <b>${esc(e.origen_nombre)}</b>. Lo está preparando allá (se hace una sola vez):
         al instalar se descarga en cuanto esté listo. No tienes que hacer nada.</p>`}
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
  const instalando = corriendo && t.titulo === 'Instalar Flowless'
  const lista = (S.pasos || []).map((p) => {
    const ahora = instalando && t.paso && pasoActualEs(p, t.paso)
    const ic = p.hecho ? '✓' : ahora ? '⏳' : '·'
    const rep = !corriendo && p.hecho ? `<button class="enlace" data-repetir="${esc(p.clave)}" title="Volver a hacer este paso y los siguientes">Repetir</button>` : ''
    return `<li class="${ahora ? 'ahora' : ''}"><span class="ic">${ic}</span><span class="crece">${esc(p.titulo)}</span>${rep}</li>`
  }).join('')
  const pct = corriendo && t.pct >= 0 ? `<div class="barra"><i style="width:${t.pct}%"></i></div>` : ''
  // El fallo: el de la tarea en curso o, si se cerró el programa, el último guardado.
  const ue = S.estado.ultimo_error
  const fallo = t.estado === 'fallo' ? { titulo: t.paso, mensaje: t.error, accion: t.accion, tecnico: ue?.tecnico, paso: ue?.paso } : (!t.estado && ue ? ue : null)
  // El mensaje del servidor ya trae el nombre del paso delante («Código de Flowless: …»): no repetirlo.
  if (fallo && fallo.titulo && (fallo.mensaje || '').startsWith(fallo.titulo + ': ')) fallo.mensaje = fallo.mensaje.slice(fallo.titulo.length + 2)
  const accionFallo = fallo && (fallo.accion === 'token' || fallo.accion === 'reintentar') ? fallo.accion : ''
  const textoFallo = fallo ? `${fallo.titulo || ''}: ${fallo.mensaje || ''}${fallo.tecnico ? ' (' + fallo.tecnico + ')' : ''}` : ''
  return `
  <h1>Instalar</h1>
  <p class="sub">${esc(S.estado.base)} · ${esc((S.perfiles.find((x) => x.perfil.clave === S.estado.perfil) || {}).perfil?.nombre || '')}.
  La primera vez descarga unos 600 MB y tarda entre 10 y 30 minutos. Si se corta, al volver retoma donde iba.</p>
  ${!corriendo && (S.estado.revisado || []).length ? `<div class="tarjeta aviso"><b>Faltan archivos de pasos que ya estaban hechos.</b>
      ${(S.estado.revisado || []).map((m) => `<p style="margin:6px 0 0">${esc(m)}</p>`).join('')}
      <p style="margin:6px 0 0">Pulsa «${fallo ? 'Reintentar' : 'Instalar'}»: se vuelven a descargar y configurar.</p></div>` : ''}
  <div class="tarjeta"><ul class="lista-pasos">${lista}</ul>${pct}</div>
  ${t.estado === 'detenida' ? `<div class="tarjeta aviso"><b>Se detuvo.</b> Lo hecho se conserva: «Instalar» sigue desde donde iba.</div>` : ''}
  ${fallo ? `<div class="malo">
      <b>No se pudo terminar${fallo.titulo ? ' «' + esc(fallo.titulo) + '»' : ''}.</b>
      <p style="margin:6px 0">${esc(fallo.mensaje)}</p>
      ${fallo.tecnico ? `<p class="sub" style="margin:0">Detalle técnico: ${esc(fallo.tecnico)}</p>` : ''}
      ${fallo.fecha ? `<p class="sub" style="margin:0">Pasó el ${esc(new Date(fallo.fecha).toLocaleString())}.</p>` : ''}
      ${accionFallo === 'token' ? '<p style="margin:6px 0 0"><b>Qué hacer:</b> pide un token nuevo en FLOW → Instalaciones y pulsa «Usar otro token». Lo ya hecho se conserva.</p>' : ''}
      ${accionFallo === 'reintentar' ? '<p style="margin:6px 0 0"><b>Qué hacer:</b> pulsa «Reintentar». Antes de seguir se comprueba en disco todo lo ya hecho y se vuelve a poner lo que falte.</p>' : ''}
      <div class="fila" style="margin-top:10px">
        ${accionFallo === 'token' ? '<button class="btn peq" data-ayuda="token">Usar otro token</button>' : ''}
        ${(fallo.paso || ue?.paso) ? `<button class="btn sec peq" data-repetir-limpio="${esc(fallo.paso || ue.paso)}">Repetir ese paso desde el principio</button>` : ''}
        <button class="btn sec peq" data-ayuda="diagnostico">Diagnóstico</button>
        <button class="btn sec peq" id="copiarFallo" data-texto="${esc(textoFallo)}">Copiar el error</button>
        <button class="btn sec peq" data-abrir="registros">Registros</button>
      </div></div>` : ''}
  ${malo()}
  <details ${fallo ? 'open' : ''}><summary>Ver el detalle</summary><div class="registro" id="registro">${esc(lineas.join('\n'))}</div></details>
  <div class="acciones">
    <button class="btn sec" id="cambiar" ${corriendo ? 'disabled' : ''}>Cambiar qué instalar</button>
    <div class="fila">
      ${corriendo ? '<button class="btn sec" data-ayuda="detener">Detener</button>' : ''}
      <button class="btn" id="instalar" ${corriendo ? 'disabled' : ''}>${instalando ? 'Instalando…' : corriendo ? 'Esperando…' : fallo ? 'Reintentar' : 'Instalar'}</button>
    </div>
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
        if (t.estado === 'ok' && t.titulo === 'Empezar de cero') { tarea = null; await cargar('token'); return }
        if (t.estado === 'ok' && t.titulo === 'Preparar para repetir') { tarea = null; await cargar('instalar'); return }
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
  <div class="acciones"><button class="btn sec" data-ayuda="cero">Instalar otra vez desde cero…</button>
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
  on('otroToken', () => ayuda('token'))
  on('elegir', elegirPerfil)
  on('instalar', instalar)
  on('cambiar', () => ir('perfil'))
  document.querySelectorAll('[data-ayuda]').forEach((el) => { el.onclick = () => ayuda(el.dataset.ayuda) })
  document.querySelectorAll('[data-repetir]').forEach((el) => {
    el.onclick = () => repetir(el.dataset.repetir, false).catch((e) => { error = e.message; pintar() })
  })
  document.querySelectorAll('[data-repetir-limpio]').forEach((el) => {
    el.onclick = () => repetir(el.dataset.repetirLimpio, true).catch((e) => { error = e.message; pintar() })
  })
  on('copiarFallo', async () => { const b = $('#copiarFallo'); await copiar(b.dataset.texto); b.textContent = 'Copiado ✓' })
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
cargar().then(comprobarSesion).catch((e) => {
  // Si ni siquiera se puede pintar, al menos se puede empezar de cero desde aquí.
  $('#vista').innerHTML = `<div class="malo">${esc(e.message)}</div>
    <div class="acciones"><span></span><button class="btn sec" id="ceroDuro">Empezar de cero</button></div>`
  $('#ceroDuro').onclick = async () => { try { await api('/api/olvidar', {}); location.reload() } catch (e2) { alert(e2.message) } }
})

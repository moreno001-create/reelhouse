// Reelhouse's page. Everything shown comes from /api/all, then from the live events.
import { h, rate, clock, qualityName, play } from './player.js'

const $ = id => document.getElementById(id)
const videos = new Map()   // id -> video
const uploads = new Map()  // key -> upload under way or unfinished in this page
let me = {}, free = 0, trashDays = 14, sort = localStorage.sort || 'new', watching = null
let clicked = false // a click on a video is being handled: it plays by itself

async function api(method, path, body) {
  let r
  try {
    r = await fetch(path, { method, headers: { 'X-Reelhouse': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body && JSON.stringify(body), redirect: 'manual' })
  } catch { throw Object.assign(new Error("The server can't be reached."), { offline: true }) }
  if (r.type === 'opaqueredirect' || r.status === 401) throw Object.assign(new Error('Your sign-in ended. Load the page again to sign in.'), { status: 401 })
  if (r.status === 204) return null
  const j = await r.json().catch(() => ({}))
  if (!r.ok) throw Object.assign(new Error(j.error || `Something went wrong (${r.status}).`), { status: r.status, body: j })
  return j
}

// ---- words for numbers
const size = n => n >= 1e9 ? (n / 1e9).toFixed(n >= 1e10 ? 0 : 1) + ' GB' : n >= 1e6 ? (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + ' MB' : Math.max(1, Math.round(n / 1e3)) + ' KB'
function left(s) {
  if (!isFinite(s) || s <= 0) return ''
  if (s < 60) return `${Math.ceil(s)} s left`
  if (s < 3600) return `${Math.round(s / 60)} min left`
  return `${Math.floor(s / 3600)} h ${Math.round(s % 3600 / 60)} min left`
}
function ago(d) {
  const s = (Date.now() - new Date(d)) / 1000
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(d).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}
const lines = i => Math.min(i.width, i.height) + 'p'
const channels = n => ({ 1: 'mono', 2: 'stereo', 6: '5.1', 8: '7.1' })[n] || n + ' channels'
const making = v => !v.deleted && v.status === 'ready' && ['queued', 'making'].includes(v.streams?.status)
const mine = v => !me.guest && (v.owner === me.name || me.admin)
const marks = v => me.guest ? '' : [v.private && me.public ? 'only people with an account' : '', v.share ? 'shared with a link' : ''].filter(Boolean).join(' · ')
const busy = v => !v.deleted && ['checking', 'queued', 'converting'].includes(v.status)

// codecs says what a video is and what it's turned into: "HEVC (H.265) 2160p → H.264 1080p".
function codecs(v) {
  const s = v.source, p = v.plan
  if (!s || !p) return ''
  if (p.mode === 'copy') return `${s.video} ${lines(s)}, kept as it is`
  if (p.mode === 'audio') return `${s.video} ${lines(s)} kept, sound ${s.audio} → ${p.audio}`
  const sound = s.audio ? (s.audio === p.audio ? `, ${s.audio} sound kept` : `, sound ${s.audio} → ${p.audio}`) : ''
  return `${s.video} ${lines(s)} → ${p.video} ${lines(p)}${sound}`
}

function doing(v) {
  if (v.status === 'checking') return 'Checking which codecs it uses…'
  if (v.status === 'queued') return v.place > 1 ? `Waiting to convert, number ${v.place} in line` : 'Next to convert'
  const p = v.progress || { percent: 0 }
  const verb = v.plan?.mode === 'copy' ? 'Preparing' : 'Converting'
  return [`${verb} ${Math.floor(p.percent)}%`, p.speed ? `${p.speed.toFixed(1)}× real time` : '', p.fps ? `${Math.round(p.fps)} frames/s` : '',
    p.size ? `${size(p.size)} written` : '', left(p.left)].filter(Boolean).join(' · ')
}

function doingStreams(v) {
  const s = v.streams, p = s.progress || { percent: 0 }
  if (s.status === 'queued') return 'It can be watched already. Other qualities are made after the ones before it.'
  return [`${Math.floor(p.percent)}%`, p.speed ? `${p.speed.toFixed(1)}× real time` : '', left(p.left), 'it can be watched already'].filter(Boolean).join(' · ')
}
const streamsTitle = v => v.streams.qualities ? `Making qualities for streaming: ${v.streams.qualities.map(qualityName).join(', ')}` : 'Making qualities for streaming'

// ---- messages and dialogs
let toastTimer
function toast(text, label, action) {
  clearTimeout(toastTimer)
  $('toast').replaceChildren(h('span', {}, text), label ? h('button', { onclick: () => { $('toast').hidden = true; action() } }, label) : '')
  $('toast').hidden = false
  toastTimer = setTimeout(() => { $('toast').hidden = true }, label ? 9000 : 5000)
}
async function attempt(f) { try { return await f() } catch (e) { toast(e.message); return undefined } }

function dialog(...content) {
  $('dialog').replaceChildren(...content)
  if (!$('dialog').open) $('dialog').showModal()
}
const close = () => $('dialog').close()

function confirmThen(title, text, label, action) {
  dialog(h('form', { method: 'dialog', onsubmit: action }, h('h2', {}, title), h('p', {}, text),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'bad' }, label))))
}

// The choice of who can watch, when the site is open to anyone.
const whoChoice = (name, isPrivate) => h('label', {}, 'Who can watch', h('select', { name }, h('option', { value: '', selected: !isPrivate }, me.public ? 'Anyone who opens Reelhouse, without an account too' : 'Everyone who can open Reelhouse'),
  h('option', { value: '1', selected: isPrivate }, 'Only people with an account')),
  me.public ? h('span', { class: 'hint' }, 'Reelhouse is open to anyone on the internet who finds its address.') : h('span', { class: 'hint' }, 'This matters when an admin opens Reelhouse to anyone. Now it needs an account.'))

const sizes = [[0, 'Keep the original size'], [1440, 'At most 1440p'], [1080, 'At most 1080p'], [720, 'At most 720p'], [480, 'At most 480p']]
const sizeChoice = (name, value) => h('select', { name }, sizes.map(([n, t]) => h('option', { value: String(n), selected: n === value }, t)))

// ---- uploading: in pieces, each checked by the server, two files at a time
const PIECE = 16 * 1024 * 1024, AT_ONCE = 2
let serial = 0

function choose(files) {
  files = [...files].filter(f => f.size)
  if (!files.length) return
  // A file that was partly uploaded before goes on where it stopped.
  const fresh = []
  for (const f of files) {
    const u = [...uploads.values()].find(u => !u.file && u.name === f.name && u.size === f.size && u.modified === f.lastModified)
    if (u) { u.file = f; u.state = 'waiting'; toast(`Going on with “${u.title}” from ${Math.floor(u.got * 100 / u.size)}%.`) } else fresh.push(f)
  }
  showWork(); pump()
  if (!fresh.length) return
  const names = fresh.map(f => h('input', { type: 'text', value: f.name.replace(/\.[^.]+$/, '').replaceAll('_', ' '), maxlength: '200', required: true, 'aria-label': `Title for ${f.name}` }))
  const total = fresh.reduce((n, f) => n + f.size, 0)
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    const d = new FormData(e.target)
    localStorage.maxShort = d.get('max')
    if (d.has('private')) localStorage.private = d.get('private')
    fresh.forEach((f, i) => uploads.set('n' + ++serial, { file: f, name: f.name, size: f.size, modified: f.lastModified, title: names[i].value, got: 0,
      maxShort: Number(d.get('max')), keepSource: d.has('keep'), private: !!d.get('private'), state: 'waiting' }))
    showWork(); pump()
  } }, h('h2', {}, fresh.length > 1 ? `Upload ${fresh.length} videos (${size(total)})` : `Upload a video (${size(total)})`),
    h('label', {}, fresh.length > 1 ? 'Titles' : 'Title', h('div', { class: 'chosen' }, names)),
    h('label', {}, 'Picture size', sizeChoice('max', Number(localStorage.maxShort || 0)), h('span', { class: 'hint' }, 'A smaller size takes less room and starts faster away from home.')),
    me.public ? whoChoice('private', !!localStorage.private) : '',
    h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'keep' }), h('span', {}, 'Keep the uploaded file too', h('br'),
      h('span', { class: 'hint' }, 'You can then download it, or convert it again at another size. It takes extra room.'))),
    total > free ? h('p', { class: 'error' }, `Only ${size(free)} is free on the server.`) : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Upload'))))
}

function pump() {
  const list = [...uploads.entries()]
  let running = list.filter(([, u]) => u.state === 'sending').length
  for (const [key, u] of list) {
    if (running >= AT_ONCE) break
    if (u.state === 'waiting' && u.file) { running++; send(key, u) }
  }
}

const wait = ms => new Promise(r => setTimeout(r, ms))

async function send(key, u) {
  u.state = 'sending'; u.error = ''; u.marks = []
  let tries = 0
  while (u.state === 'sending') {
    try {
      if (!u.id) u.id = (await api('POST', '/api/uploads', { name: u.name, size: u.size, modified: u.modified, title: u.title, maxShort: u.maxShort, keepSource: u.keepSource, private: u.private })).id
      if (u.state !== 'sending') break
      if (tries) { // after a hiccup, the server says how much it has
        const s = await api('GET', `/api/uploads/${u.id}`)
        if (s.done) { u.done = true; break }
        u.got = s.got; u.marks = []
      }
      const r = await piece(u)
      u.got = r.got; tries = 0; u.error = ''
      if (r.done) { u.done = true; break }
    } catch (e) {
      if (u.state !== 'sending') break
      if (e.status === 409) { u.got = e.body.got; continue }
      if (e.status && e.status < 500) { u.state = 'failed'; u.error = e.message; break }
      tries++
      u.error = 'The connection was lost. Trying again…'
      showJob(key)
      await wait(Math.min(15000, 1000 * 2 ** Math.min(tries, 4)))
    }
  }
  if (u.done) uploads.delete(key)
  if (u.state === 'cancelled') { uploads.delete(key); if (u.id) attempt(() => api('DELETE', `/api/uploads/${u.id}`)) }
  showWork(); pump()
}

// piece sends the next part of the file. XMLHttpRequest, as fetch can't tell how much was sent.
function piece(u) {
  return new Promise((ok, fail) => {
    const x = u.xhr = new XMLHttpRequest(), from = u.got
    x.open('PUT', `/api/uploads/${u.id}?at=${from}`)
    x.setRequestHeader('X-Reelhouse', '1')
    x.setRequestHeader('Content-Type', 'application/octet-stream')
    x.upload.onprogress = e => { u.got = from + e.loaded; mark(u) }
    x.onload = () => {
      let j = {}
      try { j = JSON.parse(x.responseText) } catch { /* not ours: a proxy's page */ }
      if (x.status === 200 && 'got' in j) ok(j)
      else fail(Object.assign(new Error(j.error || `The upload was refused (${x.status}).`), { status: x.status, body: j }))
    }
    x.onerror = x.onabort = () => fail(new Error('The connection was lost.'))
    x.send(u.file.slice(from, from + PIECE))
  })
}

// mark keeps the last ten seconds, for the speed.
function mark(u) {
  const now = performance.now()
  u.marks.push([now, u.got])
  while (u.marks.length > 2 && now - u.marks[0][0] > 10000) u.marks.shift()
  const [t, n] = u.marks[0]
  u.speed = now - t > 500 ? (u.got - n) / (now - t) * 1000 : 0
  for (const [key, x] of uploads) if (x === u) showJob(key)
}

function pause(u) { u.state = 'paused'; u.speed = 0; u.xhr?.abort(); showWork(); pump() }
async function resume(u) {
  if (!u.file) { toast(`Choose “${u.name}” again to go on where it stopped.`); $('files').click(); return }
  if (u.id) {
    const s = await attempt(() => api('GET', `/api/uploads/${u.id}`))
    if (!s) return
    u.got = s.got ?? u.size
  }
  u.state = 'waiting'; showWork(); pump()
}
function cancelUpload(key, u) {
  confirmThen('Cancel this upload?', `What was uploaded of “${u.title}” is deleted from the server.`, 'Cancel the upload', () => {
    const sending = u.state === 'sending'
    u.state = 'cancelled'
    if (sending) u.xhr?.abort()
    else { uploads.delete(key); if (u.id) attempt(() => api('DELETE', `/api/uploads/${u.id}`)) }
    showWork(); pump()
  })
}

// ---- the panel of uploads and conversions
const small = (label, onclick) => h('button', { class: 'small', onclick }, label)

function bar(label) { return h('div', { class: 'bar', role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-label': label }, h('div')) }
function setBar(b, percent) { b.firstChild.style.width = percent + '%'; b.setAttribute('aria-valuenow', Math.floor(percent)) }

function jobs() {
  const out = [...uploads.entries()].map(([key, u]) => ({ key, u }))
  const order = { converting: 0, queued: 1, checking: 2 }
  const v = [...videos.values()].filter(v => busy(v)).sort((a, b) => order[a.status] - order[b.status] || a.place - b.place)
  const s = [...videos.values()].filter(making).sort((a, b) => a.streams.status.localeCompare(b.streams.status))
  return [...out, ...v.map(v => ({ key: 'v' + v.id, v })), ...s.map(v => ({ key: 's' + v.id, v, streams: true }))]
}

function showWork() {
  const list = jobs().filter(j => j.u || !location.hash.startsWith('#/v/')) // a video's own page shows its conversion
  $('work').hidden = !list.length
  $('work').replaceChildren(...list.map(({ key, u, v, streams }) => {
    const title = u ? u.title : v.title
    const buttons = u ? [u.state === 'sending' || u.state === 'waiting' ? small('Pause', () => pause(u)) : small(u.state === 'failed' ? 'Try again' : 'Resume', () => resume(u)), small('Cancel', () => cancelUpload(key, u))]
      : streams ? (mine(v) ? [small('Stop', () => stopStreams(v))] : [])
      : mine(v) && v.status !== 'checking' ? [small('Stop', () => attempt(() => api('POST', `/api/videos/${v.id}/stop`)))] : []
    return h('div', { class: 'job', id: 'job-' + key }, h('p', { class: 'name' }, u ? title : h('a', { href: '#/v/' + v.id }, title)), h('p', { class: 'detail' }),
      h('div', { class: 'buttons' }, buttons), bar(title))
  }))
  for (const { key } of list) showJob(key)
}

function showJob(key) {
  const e = $('job-' + key)
  if (!e) return
  const detail = e.querySelector('.detail'), u = uploads.get(key)
  if (u) {
    const percent = u.got * 100 / u.size
    const state = u.error || { waiting: 'Waiting to upload', paused: 'Paused', unfinished: 'Not finished: choose the file again to go on', sending: `Uploading ${Math.floor(percent)}%` }[u.state]
    detail.textContent = [state, `${size(u.got)} of ${size(u.size)}`, u.state === 'sending' && u.speed && !u.error ? `${size(u.speed)}/s · ${left((u.size - u.got) / u.speed)}` : ''].filter(Boolean).join(' · ')
    detail.classList.toggle('error', !!u.error)
    setBar(e.querySelector('.bar'), percent)
    return
  }
  const v = videos.get(key.slice(1))
  if (!v) return
  if (key[0] === 's') {
    if (!making(v)) return
    detail.replaceChildren(h('span', { class: 'codecs' }, streamsTitle(v)), h('br'), doingStreams(v))
    return setBar(e.querySelector('.bar'), v.streams.progress?.percent || 0)
  }
  detail.replaceChildren(h('span', { class: 'codecs' }, codecs(v)), v.source ? h('br') : '', doing(v))
  setBar(e.querySelector('.bar'), v.progress?.percent || 0)
}

// ---- the library
function shot(v) {
  const failed = v.status === 'failed'
  return h('a', { class: 'shot', href: '#/v/' + v.id, tabindex: '-1', 'aria-hidden': 'true' },
    v.picture ? h('img', { src: `/media/${v.id}/picture.jpg?v=${v.picture}`, alt: '', loading: 'lazy' }) : '',
    busy(v) || failed ? h('span', { class: 'state' }, failed ? 'Not converted' : v.status === 'converting' ? 'Converting' : 'Waiting') : '',
    v.source || v.result ? h('span', { class: 'time' }, clock((v.result || v.source).duration)) : '')
}

function library(trash) {
  trash &&= !me.guest
  const words = $('search').value.toLowerCase().split(/\s+/).filter(Boolean)
  const all = [...videos.values()].filter(v => !!v.deleted === trash)
  const list = all.filter(v => { const t = `${v.title} ${v.description} ${v.ownerName} ${v.source?.video || ''}`.toLowerCase(); return words.every(w => t.includes(w)) })
  const by = { new: (a, b) => b.added.localeCompare(a.added), old: (a, b) => a.added.localeCompare(b.added), name: (a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }),
    big: (a, b) => (b.result?.size || 0) - (a.result?.size || 0), long: (a, b) => (b.source?.duration || 0) - (a.source?.duration || 0) }
  list.sort(by[sort] || by.new)
  document.title = trash ? 'Trash · Reelhouse' : 'Reelhouse'
  if (!all.length && me.guest) {
    return $('view').replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'No videos to show'), h('p', { class: 'quiet' }, 'Sign in to see the ones for people with an account.')))
  }
  if (!all.length) {
    return $('view').replaceChildren(trash ? h('div', { class: 'empty' }, h('h1', {}, 'The trash is empty'), h('p', { class: 'quiet' }, `Deleted videos stay here for ${trashDays} days.`))
      : h('div', { class: 'empty' }, h('h1', {}, 'No videos yet'), h('p', { class: 'quiet' }, 'Drop a video here, or choose one. It’s converted so that it plays on every device.'),
        h('button', { class: 'main', onclick: () => $('files').click() }, 'Upload a video')))
  }
  const choice = h('select', { 'aria-label': 'Order', onchange: e => { sort = localStorage.sort = e.target.value; render() } },
    [['new', 'Newest first'], ['old', 'Oldest first'], ['name', 'By title'], ['long', 'Longest first'], ['big', 'Largest first']].map(([v, t]) => h('option', { value: v, selected: v === sort }, t)))
  $('view').replaceChildren(
    h('div', { class: 'bargroup' }, h('p', { class: 'quiet' }, trash ? `Deleted for good ${trashDays} days after being put here.` : `${list.length} ${list.length === 1 ? 'video' : 'videos'}${me.guest ? '' : ` · ${size(free)} free on the server`}`), choice),
    list.length ? h('div', { class: 'grid' }, list.map(v => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: '#/v/' + v.id }, v.title)),
      h('p', {}, trash ? `Deleted ${ago(v.deleted)}` : [v.ownerName, ago(v.added), marks(v)].filter(Boolean).join(' · ')),
      h('p', {}, v.source ? (v.plan.mode === 'copy' ? `${v.source.video} ${lines(v.source)}` : codecs(v).split(', sound')[0].split(', AAC')[0]) : ''),
      trash && mine(v) ? h('div', { class: 'row' }, small('Put back', () => restore(v)), small('Delete for good', () => erase(v))) : '')))
      : h('p', { class: 'quiet' }, 'Nothing matches that search.'))
}

const restore = v => attempt(() => api('POST', `/api/videos/${v.id}/restore`))
function erase(v) {
  confirmThen('Delete for good?', `“${v.title}” is removed from the server. This can’t be undone.`, 'Delete for good', () => attempt(async () => {
    await api('DELETE', `/api/videos/${v.id}`)
    toast('Deleted.')
    if (watching?.id === v.id) location.hash = '#/trash'
  }))
}
function remove(v) {
  confirmThen('Delete this video?', `“${v.title}” goes to the trash for ${trashDays} days, then it’s deleted for good.`, 'Delete', () => attempt(async () => {
    await api('POST', `/api/videos/${v.id}/trash`)
    location.hash = '#/'
    toast('Moved to the trash.', 'Undo', () => restore(v))
  }))
}

// ---- one video
function leave() {
  watching?.hls?.destroy()
  if (watching?.player) { watching.player.removeAttribute('src'); watching.player.load() } // stops downloading it
  watching = null
}

const stopStreams = v => attempt(() => api('DELETE', `/api/videos/${v.id}/streams`))
const makeStreams = v => attempt(() => api('POST', `/api/videos/${v.id}/streams`))

function streamsPanel(v) {
  const s = v.streams
  if (!s || v.deleted || v.status !== 'ready') return ''
  const head = h('h2', {}, 'Qualities for streaming')
  if (making(v)) {
    const b = bar('Making qualities'), e = [h('h2', {}, streamsTitle(v)), h('p', { class: 'quiet doing' }, doingStreams(v)), b, mine(v) ? h('div', { class: 'buttons' }, h('button', { onclick: () => stopStreams(v) }, 'Stop')) : '']
    setBar(b, s.progress?.percent || 0)
    return e
  }
  if (s.status === 'ready') return [head, h('p', { class: 'quiet' }, 'The player changes between these as the connection does.'),
    h('div', { class: 'tablebox' }, h('table', {}, h('thead', {}, h('tr', {}, ['Quality', 'Picture', 'Data rate', 'Size'].map(t => h('th', { scope: 'col' }, t)))),
      h('tbody', {}, s.qualities.map(q => h('tr', {}, h('th', { scope: 'row' }, qualityName(q)), h('td', {}, `${q.width} × ${q.height}`), h('td', {}, rate(q.bitrate)), h('td', {}, size(q.size))))))),
    mine(v) ? h('div', { class: 'buttons' }, h('button', { class: 'bad', onclick: () => confirmThen('Delete these qualities?', `This frees ${size(s.size)}. The video still plays, in one quality. They can be made again.`, 'Delete the qualities', () => stopStreams(v)) }, `Delete them (frees ${size(s.size)})`)) : '']
  if (Math.min(v.result.width, v.result.height) <= 480) return ''
  return [head, h('p', { class: s.error ? 'error' : 'quiet' }, s.error || 'It plays in one quality, whatever the connection.'), mine(v) ? h('div', { class: 'buttons' }, h('button', { onclick: () => makeStreams(v) }, 'Make qualities for streaming')) : '']
}
// showNext fills the list beside the player: the other videos, newest first, going on from the one that's open, so each
// click moves on to one not seen yet.
function showNext() {
  const w = watching, all = [...videos.values()].filter(v => v.result && !v.deleted || v.id === w.id).sort((a, b) => b.added.localeCompare(a.added))
  const here = all.findIndex(v => v.id === w.id), list = [...all.slice(here + 1), ...all.slice(0, here)].slice(0, 30)
  const now = JSON.stringify(list.map(v => [v.id, v.title, v.picture, v.private, !!v.share]))
  if (now === w.nextShown) return
  w.nextShown = now
  w.next.hidden = !list.length
  w.next.replaceChildren(h('h2', {}, 'More videos'), ...list.map(v => h('article', {}, shot(v), h('div', {}, h('h3', {}, h('a', { href: '#/v/' + v.id }, v.title)),
    h('p', {}, [v.ownerName, ago(v.added)].filter(Boolean).join(' · ')), marks(v) ? h('p', {}, marks(v)) : ''))))
}

function watch(v) {
  if (watching?.id !== v.id) {
    leave()
    watching = { id: v.id, screen: h('div', { class: 'screen' }), quality: h('div', { class: 'quality', hidden: true }), head: h('div', { class: 'head' }), about: h('p', { class: 'about' }), state: h('div', { class: 'panel' }), streamsBox: h('section', { class: 'panel' }), facts: h('section', { class: 'panel' }), next: h('aside', { class: 'next', 'aria-label': 'More videos' }) }
    $('view').replaceChildren(h('div', { class: 'watch' }, h('div', { class: 'part' }, watching.screen, watching.quality, watching.head, watching.about), watching.next,
      h('div', { class: 'part more' }, watching.state, watching.streamsBox, watching.facts)))
  }
  const w = watching
  document.title = `${v.title} · Reelhouse`
  showNext()

  // The player stays as it is while other things about the video change.
  const plays = v.result && !v.deleted ? `${v.id} ${v.result.size} ${v.took}` : ''
  const streams = v.streams?.status === 'ready' ? v.streams.version : ''
  // The qualities, once made, are used from the next time, unless it isn't playing yet. If they're gone, so is their player.
  const untouched = w.player && w.player.paused && !w.player.played.length
  if (plays !== w.plays || !plays || (streams !== w.streams && (untouched || w.streams))) {
    const at = plays === w.plays && w.player ? w.player.currentTime : 0 // the same video, played another way: go on there
    w.plays = plays
    w.streams = plays && streams
    if (plays) play(w, v, `/media/${v.id}`, at, clicked)
    else {
      w.hls?.destroy(); w.hls = null
      w.quality.hidden = true
      w.player = null
      w.screen.replaceChildren(h('p', {}, v.deleted ? 'This video is in the trash.' : v.status === 'failed' ? 'This video couldn’t be converted.' : 'It can be watched here as soon as it’s converted.'))
    }
  }

  w.head.replaceChildren(h('div', {}, h('h1', {}, v.title), h('p', { class: 'quiet' }, [v.ownerName ? `${v.ownerName} added it ${ago(v.added)}` : `Added ${ago(v.added)}`, marks(v), v.recorded ? `filmed ${new Date(v.recorded).toLocaleDateString(undefined, { dateStyle: 'long' })}` : ''].filter(Boolean).join(' · '))),
    h('div', { class: 'buttons' }, v.deleted ? (mine(v) ? [h('button', { onclick: () => restore(v) }, 'Put back'), h('button', { class: 'bad', onclick: () => erase(v) }, 'Delete for good')] : [])
      : [v.result ? h('a', { class: 'button', href: `/media/${v.id}/video.mp4?download` }, 'Download') : '',
        mine(v) && v.result ? h('button', { onclick: () => share(v) }, v.share ? 'Shared' : 'Share') : '', mine(v) ? h('button', { onclick: () => edit(v) }, 'Edit') : '', mine(v) ? h('button', { class: 'bad', onclick: () => remove(v) }, 'Delete') : '']))
  w.about.textContent = v.description
  w.about.hidden = !v.description

  const again = mine(v) && v.hasSource && !v.deleted && (v.status === 'failed' || v.status === 'ready')
  w.state.hidden = !(busy(v) || (v.error && !v.deleted))
  w.state.replaceChildren(...(busy(v) ? [h('h2', {}, codecs(v) || 'Checking the file'), h('p', { class: 'quiet doing' }, doing(v)), bar('Conversion')] :
    [h('p', { class: 'error' }, v.error), again && v.status === 'failed' ? h('div', { class: 'buttons' }, h('button', { onclick: () => convertAgain(v) }, 'Try again')) : '']))
  if (busy(v)) setBar(w.state.querySelector('.bar'), v.progress?.percent || 0)

  const box = streamsPanel(v)
  w.streamsBox.hidden = !box
  w.streamsBox.replaceChildren(...(box || []))

  w.facts.hidden = !v.source
  if (v.source) w.facts.replaceChildren(...facts(v, again))
}

function facts(v, again) {
  const s = v.source, r = v.result, p = v.plan
  const rows = [['Video codec', i => i.video + (i.profile ? ` (${i.profile})` : ''), () => p.video], ['Sound codec', i => i.audio ? `${i.audio}, ${channels(i.channels)}` : 'No sound', () => p.audio || 'No sound'],
    ['Picture', i => `${i.width} × ${i.height}`, () => `${p.width} × ${p.height}`], ['Frames', i => i.fps ? `${i.fps} a second` : 'Unknown'],
    ['Color', i => `${i.bits || 8}-bit${i.hdr ? ', ' + i.hdr : ''}`], ['Data rate', i => i.bitrate ? rate(i.bitrate) : 'Unknown'],
    ['File type', i => i.container, () => 'MP4'], ['File size', i => size(i.size)], ['Length', i => clock(i.duration)]]
  return [h('h2', {}, 'Codecs and quality'), h('p', { class: 'quiet' }, p.why, r && p.mode !== 'copy' && v.took ? ` Converting took ${clock(v.took)}.` : ''),
    h('div', { class: 'tablebox' }, h('table', {}, h('thead', {}, h('tr', {}, h('td'), h('th', { scope: 'col' }, 'Uploaded'), h('th', { scope: 'col' }, r ? 'Plays as' : 'Converts to'))),
      h('tbody', {}, rows.map(([name, f, planned]) => { const a = f(s), b = r ? f(r) : planned ? planned() : '–'; return h('tr', {}, h('th', { scope: 'row' }, name), h('td', {}, a), h('td', { class: r && a !== b ? 'changed' : '' }, b)) })))),
    mine(v) && v.hasSource && !v.deleted ? h('div', { class: 'buttons' }, h('a', { class: 'button', href: `/media/${v.id}/source` }, `Download the uploaded file (${size(s.size)})`),
      again ? h('button', { onclick: () => convertAgain(v) }, 'Convert again…') : '',
      v.status === 'ready' ? h('button', { class: 'bad', onclick: () => confirmThen('Delete the uploaded file?', `This frees ${size(s.size)}. The converted video stays, but it can’t be converted again. This can’t be undone.`, 'Delete the uploaded file',
        () => attempt(() => api('DELETE', `/api/videos/${v.id}/source`))) }, 'Delete the uploaded file') : '') : '']
}

// ---- share links
const shareLink = v => `${location.origin}/s/${v.share.token}`

async function share(v) {
  const now = v.share ? v : await attempt(() => api('POST', `/api/videos/${v.id}/share`))
  if (!now) return
  const link = h('input', { type: 'text', readonly: true, value: shareLink(now), 'aria-label': 'Link', onfocus: e => e.target.select() })
  dialog(h('form', { method: 'dialog', onsubmit: async e => {
    e.preventDefault()
    try { await navigator.clipboard.writeText(link.value); toast('Link copied.'); close() } catch { link.focus(); toast('Copy the selected link.') }
  } }, h('h2', {}, `Share “${v.title}”`), h('p', {}, 'Anyone with this link can watch this video, without an account, until you turn the link off. They can’t see other videos.'), link,
    h('div', { class: 'buttons' }, h('button', { type: 'button', class: 'bad', onclick: () => attempt(async () => { await api('DELETE', `/api/videos/${v.id}/share`); close(); toast('The link is off.') }) }, 'Turn the link off'),
      h('button', { type: 'button', onclick: close }, 'Close'), h('button', { class: 'main' }, 'Copy link'))))
}

function convertAgain(v) {
  dialog(h('form', { method: 'dialog', onsubmit: e => { const n = Number(new FormData(e.target).get('max')); attempt(() => api('POST', `/api/videos/${v.id}/convert`, { maxShort: n })) } },
    h('h2', {}, 'Convert again'), h('label', {}, 'Picture size', sizeChoice('max', v.maxShort)), v.result ? h('p', { class: 'quiet' }, 'The video can still be watched meanwhile.') : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Convert'))))
}

function edit(v) {
  const player = watching?.player, at = player?.currentTime || 0
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target)
    attempt(async () => {
      await api('PATCH', `/api/videos/${v.id}`, { title: d.get('title'), description: d.get('description'), private: !!d.get('private') })
      if (d.has('picture')) await api('POST', `/api/videos/${v.id}/picture`, { at })
      close()
    })
  } }, h('h2', {}, 'Edit video'), h('label', {}, 'Title', h('input', { type: 'text', name: 'title', value: v.title, maxlength: '200', required: true })),
    h('label', {}, 'Description', h('textarea', { name: 'description', rows: '5', maxlength: '5000' }, v.description)),
    whoChoice('private', v.private),
    player ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'picture' }), h('span', {}, `Use the picture at ${clock(at)} as its cover`, h('br'), h('span', { class: 'hint' }, 'To choose another, pause the video there first.'))) : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Save'))))
}

// ---- which page is shown
function render() {
  const [, id] = location.hash.match(/^#\/v\/([a-z0-9]+)$/) || []
  if (id && videos.has(id)) return watch(videos.get(id))
  leave()
  if (id) return $('view').replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'That video isn’t here any more'), h('a', { href: '#/' }, 'Back to all videos')))
  library(location.hash === '#/trash')
}

async function load() {
  const all = await api('GET', '/api/all')
  me = all.me; free = all.free || 0; trashDays = all.trashDays
  videos.clear()
  for (const v of all.videos) videos.set(v.id, v)
  const known = new Set([...uploads.values()].map(u => u.id))
  for (const u of all.uploads || []) if (!known.has(u.id)) uploads.set('n' + ++serial, { ...u, state: 'unfinished' })
  $('upload').hidden = $('trashlink').hidden = me.guest
  $('signin').hidden = !me.guest
  showWork(); render()
}

// signedOut: Homeport didn't say who this is, so the sign-in ended.
function signedOut() {
  $('offline').hidden = true
  $('upload').hidden = $('trashlink').hidden = $('work').hidden = true
  leave()
  document.title = 'Reelhouse'
  $('view').replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'You need to be signed in'), h('p', { class: 'quiet' }, 'Reelhouse is for people with a Homeport account here.'),
    h('button', { class: 'main', onclick: signIn }, 'Sign in')))
}

const signIn = () => { location.href = '/.homeport/signin?return=' + encodeURIComponent('/' + location.hash) }

function listen() {
  const es = new EventSource('/api/events')
  es.addEventListener('hello', () => { $('offline').hidden = true; load().catch(e => toast(e.message)) })
  es.addEventListener('video', e => {
    const v = JSON.parse(e.data), was = videos.get(v.id)
    videos.set(v.id, v)
    if (was && was.status !== 'ready' && v.status === 'ready' && v.owner === me.name) toast(`“${v.title}” is ready to watch.`)
    showWork()
    if (!watching || watching.id === v.id) render(); else showNext()
  })
  es.addEventListener('progress', e => {
    const { id, progress } = JSON.parse(e.data), v = videos.get(id)
    if (!v) return
    v.progress = progress
    showJob('v' + id)
    if (watching?.id === id && busy(v) && watching.state.querySelector('.bar')) {
      watching.state.querySelector('.doing').textContent = doing(v)
      setBar(watching.state.querySelector('.bar'), progress.percent)
    }
  })
  es.addEventListener('streams', e => {
    const { id, progress } = JSON.parse(e.data), v = videos.get(id)
    if (!v?.streams) return
    v.streams.progress = progress
    showJob('s' + id)
    const b = watching?.id === id && making(v) && watching.streamsBox.querySelector('.bar')
    if (b) { setBar(b, progress.percent); watching.streamsBox.querySelector('.doing').textContent = doingStreams(v) }
  })
  es.addEventListener('gone', e => { videos.delete(JSON.parse(e.data).id); showWork(); render() })
  es.onerror = async () => {
    const e = await api('GET', '/api/all').catch(e => e)
    if (e?.status === 401) { es.close(); return signedOut() }
    $('offline').hidden = false
    if (es.readyState === EventSource.CLOSED) setTimeout(listen, 4000)
  }
}

$('signin').onclick = signIn
$('upload').onclick = () => $('files').click()
$('files').onchange = e => { choose(e.target.files); e.target.value = '' }
$('search').oninput = () => { if (location.hash.startsWith('#/v/')) location.hash = '#/'; else render() }
const moved = () => { showWork(); render(); scrollTo(0, 0) }
addEventListener('hashchange', moved)
// A click on a video opens it during the click itself, not after it as following the link would: Safari only lets a video
// start by itself then.
addEventListener('click', e => {
  const a = e.target.closest?.('a[href^="#/v/"]')
  if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
  e.preventDefault()
  if (a.hash !== location.hash) history.pushState(null, '', a.hash)
  clicked = true
  try { moved() } finally { clicked = false }
})
addEventListener('beforeunload', e => { if ([...uploads.values()].some(u => u.state === 'sending' || u.state === 'waiting')) e.preventDefault() })
let over = 0
const hasFiles = e => !me.guest && e.dataTransfer?.types.includes('Files')
addEventListener('dragenter', e => { if (hasFiles(e)) { over++; $('drop').hidden = false } })
addEventListener('dragleave', e => { if (hasFiles(e) && --over <= 0) { over = 0; $('drop').hidden = true } })
addEventListener('dragover', e => { if (hasFiles(e)) e.preventDefault() })
addEventListener('drop', e => { if (hasFiles(e)) { e.preventDefault(); over = 0; $('drop').hidden = true; choose(e.dataTransfer.files) } })
listen()

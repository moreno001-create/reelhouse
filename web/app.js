// Reelhouse's page. Everything shown comes from /api/all, then from the live events.
import { h, rate, clock, qualityName, languageName, Player, autoNext, corner, shortcuts } from './player.js'
import { Together } from './together.js'
import * as more from './more.js'
import * as groups from './groups.js'
import { linePage, lineMoved, doublesPage } from './line.js'
import { statisticsPage } from './views.js'
import { tvsPage } from './tvs.js'
import * as air from './live.js'

const $ = id => document.getElementById(id)
export const videos = new Map()   // id -> video
const uploads = new Map()  // key -> upload under way or unfinished in this page
export const albums = new Map()   // id -> album
export const places = new Map()   // video id -> how far this person is: {at, of, done, when}
export let people = [], hid = null, one = false, obs = false, night = null // who can be chosen; what's known of the hidden section; whether new videos get one size only
let canWrite = false, canTranslate = [] // whether the server can write subtitles, and in which other languages
export let me = {}, watching = null, pushKey = ''
let free = 0, trashDays = 14, sort = localStorage.sort || 'new'
let mini = null             // the video that plays on in the corner
export const lives = new Map() // who's live now
const rooms = new Map()      // where people watch something together now
let clicked = false // a click on a video is being handled: it plays by itself

export async function api(method, path, body, keepalive) {
  let r
  try {
    r = await fetch(path, { method, headers: { 'X-Reelhouse': '1', ...(body ? { 'Content-Type': 'application/json' } : {}) }, body: body && JSON.stringify(body), redirect: 'manual', keepalive })
  } catch { throw Object.assign(new Error("The server can't be reached."), { offline: true }) }
  if (r.type === 'opaqueredirect' || r.status === 401) throw Object.assign(new Error('Your sign-in ended. Load the page again to sign in.'), { status: 401 })
  if (r.status === 204) return null
  const j = await r.json().catch(() => ({}))
  if (!r.ok) throw Object.assign(new Error(j.error || `Something went wrong (${r.status}).`), { status: r.status, body: j })
  return j
}

// ---- words for numbers
export const size = n => n >= 1e9 ? (n / 1e9).toFixed(n >= 1e10 ? 0 : 1) + ' GB' : n >= 1e6 ? (n / 1e6).toFixed(n >= 1e7 ? 0 : 1) + ' MB' : Math.max(1, Math.round(n / 1e3)) + ' KB'
function left(s) {
  if (!isFinite(s) || s <= 0) return ''
  if (s < 60) return `${Math.ceil(s)} s left`
  if (s < 3600) return `${Math.round(s / 60)} min left`
  return `${Math.floor(s / 3600)} h ${Math.round(s % 3600 / 60)} min left`
}
export function ago(d) {
  const s = (Date.now() - new Date(d)) / 1000
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return new Date(d).toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}
const lines = i => Math.min(i.width, i.height) + 'p'
const channels = n => ({ 1: 'mono', 2: 'stereo', 6: '5.1', 8: '7.1' })[n] || n + ' channels'
export const hour = n => new Date(2000, 0, 1, n).toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
const atNight = () => night ? `, between ${hour(night.from)} and ${hour(night.to)}` : ''
export const making = v => !v.deleted && v.status === 'ready' && ['queued', 'making'].includes(v.streams?.status)
export const mine = v => !me.guest && (v.owner === me.name || me.admin)
const works = sh => sh && (!sh.ends || new Date(sh.ends) > Date.now())
const who = name => name === me.name ? 'you' : people.find(p => p.name === name)?.shown || name
export const marks = v => me.guest ? '' : [v.only?.length ? 'only for ' + (v.only.map(who).filter(n => n !== 'you' || v.owner !== me.name).join(', ')) : v.private && me.public ? 'only people with an account' : '', works(v.share) ? 'shared with a link' : ''].filter(Boolean).join(' · ')
const likes = v => [v.hearts?.length ? `♥ ${v.hearts.length}` : '', v.comments?.length ? `${v.comments.length} ${v.comments.length === 1 ? 'comment' : 'comments'}` : ''].filter(Boolean).join(' · ')
export const shows = v => v && !v.deleted && v.result
export const mineAlbum = a => !me.guest && (a.owner === me.name || me.admin)
const inAlbum = a => a.videos.map(id => videos.get(id)).filter(v => v && !v.deleted)
export const link = (v, a, t) => `#/v/${v.id}${a ? '/a/' + a.id : ''}${t ? '?t=' + Math.floor(t) : ''}`
export const busy = v => !v.deleted && ['checking', 'queued', 'converting'].includes(v.status)

// codecs says what a video is and what it's turned into: "HEVC (H.265) 2160p → H.264 1080p".
export function codecs(v) {
  const s = v.source, p = v.plan
  if (!s || !p) return ''
  if (p.mode === 'copy') return `${s.video} ${lines(s)}, kept as it is`
  if (p.mode === 'audio') return `${s.video} ${lines(s)} kept, sound ${s.audio} → ${p.audio}`
  const sound = s.audio ? (s.audio === p.audio ? `, ${s.audio} sound kept` : `, sound ${s.audio} → ${p.audio}`) : ''
  return `${s.video} ${lines(s)} → ${p.video} ${lines(p)}${sound}`
}

export function doing(v) {
  if (v.status === 'checking') return 'Checking which codecs it uses…'
  if (v.status === 'queued') return (v.place > 1 ? `Waiting to convert, number ${v.place} in line` : 'Next to convert') + (v.plan?.mode === 'full' ? atNight() : '')
  const p = v.progress || { percent: 0 }
  const verb = v.plan?.mode === 'copy' ? 'Preparing' : 'Converting'
  return [`${verb} ${Math.floor(p.percent)}%`, p.chip ? 'on the video chip' : '', p.speed ? `${p.speed.toFixed(1)}× real time` : '', p.fps ? `${Math.round(p.fps)} frames/s` : '',
    p.size ? `${size(p.size)} written` : '', left(p.left)].filter(Boolean).join(' · ')
}

export function doingStreams(v) {
  const s = v.streams, p = s.progress || { percent: 0 }
  if (s.status === 'queued') return `It can be watched already. Other qualities are made after the ones before it${atNight()}.`
  return [`${Math.floor(p.percent)}%`, p.speed ? `${p.speed.toFixed(1)}× real time` : '', left(p.left), 'it can be watched already'].filter(Boolean).join(' · ')
}
const streamsTitle = v => v.streams.qualities ? `Making qualities for streaming: ${v.streams.qualities.map(qualityName).join(', ')}` : 'Making qualities for streaming'

// ---- messages and dialogs
let toastTimer
export function toast(text, label, action) {
  clearTimeout(toastTimer)
  $('toast').replaceChildren(h('span', {}, text), label ? h('button', { onclick: () => { $('toast').hidden = true; action() } }, label) : '')
  $('toast').hidden = false
  toastTimer = setTimeout(() => { $('toast').hidden = true }, label ? 9000 : 5000)
}
export async function attempt(f) { try { return await f() } catch (e) { toast(e.message); return undefined } }

export function dialog(...content) {
  $('dialog').replaceChildren(...content)
  if (!$('dialog').open) $('dialog').showModal()
}
export const close = () => $('dialog').close()

export function confirmThen(title, text, label, action) {
  dialog(h('form', { method: 'dialog', onsubmit: action }, h('h2', {}, title), h('p', {}, text),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'bad' }, label))))
}

// The choice of who can watch: everyone, people with an account (when the site is open to anyone), or chosen people.
export function whoChoice(v = {}) {
  const others = people.filter(p => p.name !== me.name && p.name !== v.owner)
  const now = v.only?.length ? 'chosen' : v.private && (me.public || v.id) ? 'accounts' : ''
  const list = h('fieldset', { class: 'people', hidden: now !== 'chosen' }, h('legend', {}, 'Who can watch it, next to you and the admins'),
    others.length ? others.map(p => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'only', value: p.name, checked: !!v.only?.includes(p.name) }), p.shown))
      : h('p', { class: 'hint' }, 'Nobody else has opened Reelhouse yet. People can be chosen once they have.'))
  const hint = h('span', { class: 'hint' })
  const tell = x => { hint.textContent = x === '' && me.public ? 'Reelhouse is open to anyone on the internet who finds its address.' : '' }
  tell(now)
  return h('div', { class: 'field' }, h('label', {}, 'Who can watch', h('select', { name: 'who', onchange: e => { list.hidden = e.target.value !== 'chosen'; tell(e.target.value) } },
    h('option', { value: '', selected: now === '' }, me.public ? 'Anyone who opens Reelhouse, without an account too' : 'Everyone who can open Reelhouse'),
    me.public || now === 'accounts' ? h('option', { value: 'accounts', selected: now === 'accounts' }, 'Only people with an account') : '',
    h('option', { value: 'chosen', selected: now === 'chosen' }, 'Only people I choose')), hint), list)
}
export function whoOf(d) {
  const only = d.get('who') === 'chosen' ? d.getAll('only') : []
  if (d.get('who') === 'chosen' && !only.length) throw new Error('Choose at least one person who can watch it.')
  return { private: d.get('who') === 'accounts', only }
}
const albumChoice = () => {
  const list = [...albums.values()].filter(a => mineAlbum(a) || a.open)
  return list.length ? h('label', {}, 'Put in album', h('select', { name: 'album' }, h('option', { value: '' }, 'None'), list.map(a => h('option', { value: a.id }, a.title)))) : ''
}

const sizes = [[0, 'Keep the original size'], [1440, 'At most 1440p'], [1080, 'At most 1080p'], [720, 'At most 720p'], [480, 'At most 480p']]
const sizeChoice = (name, value) => h('select', { name }, sizes.map(([n, t]) => h('option', { value: String(n), selected: n === value }, t)))

const copiesChoice = () => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'copies', checked: !one }), h('span', {}, 'Make smaller copies too', h('br'),
  h('span', { class: 'hint' }, 'The player changes to them when a connection is slow. Without them it’s done sooner and takes less room, but everyone gets the full size.')))

// ---- uploading: in pieces, each checked by the server, two files at a time
const PIECE = 16 * 1024 * 1024, AT_ONCE = 2
let serial = 0

export function choose(files) {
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
  const total = fresh.reduce((n, f) => n + f.size, 0), notes = fresh.map(() => h('p', { class: 'twin', hidden: true }))
  more.twins(fresh).then(list => list.forEach(({ v, copy }, i) => {
    notes[i].textContent = v ? `This one is here already: “${v.title}”${v.deleted ? ', in the trash' : v.status === 'failed' ? ', but it couldn’t be converted' : ''}.` : copy !== fresh[i] ? `The same as ${copy.name}.` : ''
    notes[i].hidden = !notes[i].textContent
  }))
  const secret = hid?.open && location.hash.startsWith('#/hidden')
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    const d = new FormData(e.target)
    let audience
    try { audience = { ...whoOf(d), hidden: d.has('hidden') } } catch (x) { e.preventDefault(); return toast(x.message) }
    localStorage.maxShort = d.get('max'); localStorage.original = d.has('original') ? '1' : '0'
    fresh.forEach((f, i) => uploads.set('n' + ++serial, { file: f, name: f.name, size: f.size, modified: f.lastModified, title: names[i].value, got: 0,
      maxShort: Number(d.get('max')), one: !d.has('copies'), keepSource: d.has('keep'), keepOriginal: d.has('original'), album: d.get('album') || '', skip: d.has('skip'), ...audience, state: 'waiting' }))
    showWork(); pump()
  } }, h('h2', {}, fresh.length > 1 ? `Upload ${fresh.length} videos (${size(total)})` : `Upload a video (${size(total)})`),
    h('label', {}, fresh.length > 1 ? 'Titles' : 'Title', h('div', { class: 'chosen' }, names.map((n, i) => h('div', {}, n, notes[i])))), skipChoice(),
    h('label', {}, 'Picture size', sizeChoice('max', Number(localStorage.maxShort || 0)), h('span', { class: 'hint' }, 'A smaller size takes less room and starts faster away from home.')), copiesChoice(), originalChoice(),
    hid?.open ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'hidden', checked: secret }), 'Put it in the hidden section') : '', whoChoice(), secret ? '' : albumChoice(),
    h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'keep' }), h('span', {}, 'Keep the uploaded file too', h('br'),
      h('span', { class: 'hint' }, 'You can then download it, or convert it again at another size. It takes extra room.'))),
    total > free ? h('p', { class: 'error' }, `Only ${size(free)} is free on the server.`) : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Upload'))))
}

const skipChoice = () => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'skip', checked: true }), h('span', {}, 'Skip videos that are here already', h('br'),
  h('span', { class: 'hint' }, 'Exactly the same file, whatever its name. One in the trash doesn’t count.')))
let skipped = []
// skip leaves an upload out because its video is here already.
function skip(u, twin) {
  skipped.push(u.title)
  toast(skipped.length > 1 ? `${skipped.length} videos were skipped: they’re here already.` : `“${u.title}” was skipped: it’s here already${twin.title !== u.title ? `, as “${twin.title}”` : ''}.`)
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
      if (!u.id) {
        const print = u.skip ? await more.print(u.file) : ''
        if (u.state !== 'sending') break
        const r = await api('POST', '/api/uploads', { name: u.name, size: u.size, modified: u.modified, title: u.title, maxShort: u.maxShort, one: u.one, keepSource: u.keepSource, keepOriginal: u.keepOriginal, private: u.private, only: u.only, hidden: u.hidden, album: u.album, print, skip: u.skip })
        if (r.twin) { skip(u, r.twin); u.done = true; break }
        u.id = r.id
      }
      if (u.state !== 'sending') break
      if (tries) { // after a hiccup, the server says how much it has
        const s = await api('GET', `/api/uploads/${u.id}`)
        if (s.done) { u.done = true; break }
        u.got = s.got; u.marks = []
      }
      const r = await piece(u)
      u.got = r.got; tries = 0; u.error = ''
      if (r.done) { if (r.twin) skip(u, r.twin); u.done = true; break }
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
  if (!uploads.size) skipped = []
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

export const lineOf = hidden => hidden ? '#/hidden/line' : '#/line'
function jobs() {
  const there = hid?.open && location.hash === '#/hidden' // what's hidden is named only there
  const out = [...uploads.entries()].filter(([, u]) => !u.hidden || there).map(([key, u]) => ({ key, u }))
  const order = { converting: 0, queued: 1, checking: 2 }
  const v = [...videos.values()].filter(v => busy(v) && (!v.hidden || there)).sort((a, b) => order[a.status] - order[b.status] || a.place - b.place)
  const s = [...videos.values()].filter(v => making(v) && (!v.hidden || there)).sort((a, b) => a.streams.status.localeCompare(b.streams.status))
  return [...out, ...v.map(v => ({ key: 'v' + v.id, v })), ...s.map(v => ({ key: 's' + v.id, v, streams: true }))]
}

function showWork() {
  const own = /^#\/(v\/|(hidden\/)?line$)/.test(location.hash), every = jobs().filter(j => j.u || !own) // those pages show conversions themselves
  const files = every.filter(j => j.u), rest = every.filter(j => j.v), list = [...files, ...rest.slice(0, 3)]
  $('work').hidden = !list.length
  $('work').replaceChildren(...list.map(({ key, u, v, streams }) => {
    const title = u ? u.title : v.title
    const buttons = u ? [u.state === 'sending' || u.state === 'waiting' ? small('Pause', () => pause(u)) : small(u.state === 'failed' ? 'Try again' : 'Resume', () => resume(u)), small('Cancel', () => cancelUpload(key, u))]
      : streams ? (mine(v) ? [small('Stop', () => stopStreams(v))] : [])
      : mine(v) && v.status !== 'checking' ? [small('Stop', () => attempt(() => api('POST', `/api/videos/${v.id}/stop`)))] : []
    return h('div', { class: 'job', id: 'job-' + key }, h('p', { class: 'name' }, u ? title : h('a', { href: '#/v/' + v.id }, title)), h('p', { class: 'detail' }),
      h('div', { class: 'buttons' }, buttons), bar(title))
  }), rest.length > 1 ? h('p', { class: 'alljobs' }, h('a', { href: lineOf(location.hash === '#/hidden') }, rest.length > 3 ? `All ${rest.length} conversions` : 'Conversions')) : '')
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
export function shot(v, to = link(v)) {
  const failed = v.status === 'failed', p = places.get(v.id), seen = h('span', { class: 'seen', hidden: !p || p.at < 5 })
  if (p) seen.style.width = (p.done ? 100 : Math.min(100, p.at * 100 / p.of)) + '%'
  return h('a', { class: 'shot', href: to, tabindex: '-1', 'aria-hidden': 'true' },
    v.picture ? h('img', { src: `/media/${v.id}/picture.jpg?v=${v.picture}`, alt: '', loading: 'lazy' }) : '',
    busy(v) || failed ? h('span', { class: 'state' }, failed ? 'Not converted' : v.status === 'converting' ? 'Converting' : 'Waiting') : '',
    v.source || v.result ? h('span', { class: 'time' }, clock((v.result || v.source).duration)) : '', seen)
}

// going lists the videos this person began and didn't finish, the last one first.
const going = () => [...places].filter(([id, p]) => !p.done && p.at > 10 && shows(videos.get(id)) && !videos.get(id).hidden).sort((a, b) => b[1].when.localeCompare(a[1].when)).slice(0, 12).map(([id]) => videos.get(id))
const forget = v => attempt(() => api('DELETE', `/api/videos/${v.id}/place`))

function row(title, extra, tiles) {
  return h('section', { class: 'shelf' }, h('div', { class: 'bargroup' }, h('h2', {}, title), extra), h('div', { class: 'row-of' }, tiles))
}
function shelves() {
  const list = going(), all = [...albums.values()].sort((a, b) => b.made.localeCompare(a.made))
  const next = me.guest ? [] : groups.nextEpisodes(), series = [...groups.seriesOf().values()].sort((a, b) => Math.max(...b.map(v => Date.parse(v.added))) - Math.max(...a.map(v => Date.parse(v.added))))
  const past = me.guest ? [] : more.onThisDay(), now = [...rooms.values()].filter(r => shows(videos.get(r.video)) && r.people.length)
  const live = air.liveTiles()
  return [live.length ? row('Live now', '', live) : '', now.length ? row('Watching together now', '', now.map(r => { const v = videos.get(r.video), to = link(v) + '/t/' + r.id; return h('article', { class: 'tile' }, shot(v, to), h('h3', {}, h('a', { href: to }, v.title)), h('p', {}, `${r.people.join(', ')} · `, h('a', { href: to }, 'Join'))) })) : '',
  list.length || next.length ? row('Continue watching', '', [...next.map(v => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: link(v) }, v.title)), h('p', {}, 'The next episode'))), ...list.map(v => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: link(v) }, v.title)),
    h('p', {}, `${left(places.get(v.id).of - places.get(v.id).at)} · `, h('button', { class: 'link', 'aria-label': `Take “${v.title}” off this list`, onclick: () => forget(v) }, 'Take off'))))]) : '',
  series.length ? row('Series', '', series.map(groups.seriesTile)) : '',
  past.length ? row('On this day', '', past.map(({ v, text }) => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: link(v) }, v.title)), h('p', {}, text)))) : '',
  all.length || !me.guest && videos.size ? row('Albums', me.guest ? '' : h('button', { onclick: () => editAlbum() }, 'New album'), all.length ? all.map(albumTile) : h('p', { class: 'quiet' }, 'Put videos together, like a trip or a birthday.')) : '']
}
function albumTile(a) {
  const list = inAlbum(a), cover = list.find(v => v.picture)
  return h('article', { class: 'tile album' }, h('a', { class: 'shot', href: '#/a/' + a.id, tabindex: '-1', 'aria-hidden': 'true' }, cover ? h('img', { src: `/media/${cover.id}/picture.jpg?v=${cover.picture}`, alt: '', loading: 'lazy' }) : '',
    h('span', { class: 'time' }, count(list.length))), h('h3', {}, h('a', { href: '#/a/' + a.id }, a.title)), h('p', {}, [a.ownerName, works(a.share) ? 'shared with a link' : ''].filter(Boolean).join(' · ')))
}
export const count = n => `${n} ${n === 1 ? 'video' : 'videos'}`

// What was said in the videos is searched by the server, a moment after the last key.
let heard = { q: '', list: [] }, hearing
function listenFor(q) {
  clearTimeout(hearing)
  if (q === heard.q) return
  if (q.length < 2) { heard = { q, list: [] }; return }
  hearing = setTimeout(async () => {
    const list = await api('GET', '/api/search?q=' + encodeURIComponent(q)).catch(() => [])
    if ($('search').value.trim() !== q) return
    heard = { q, list }
    if (!watching) render()
  }, 300)
}
function saidShelf() {
  const list = heard.q === $('search').value.trim() ? heard.list.filter(f => shows(videos.get(f.id)) && !videos.get(f.id).hidden) : []
  if (!list.length) return ''
  return h('section', { class: 'said' }, h('h2', {}, 'Said in the videos'), list.map(f => { const v = videos.get(f.id); return h('article', {}, shot(v, link(v, null, f.said[0].at)), h('div', {}, h('h3', {}, h('a', { href: link(v) }, v.title)),
    f.said.map(x => h('p', {}, h('a', { href: link(v, null, x.at) || '' }, clock(x.at)), ' ', x.text)))) }))
}

// tile is a video in a list.
export const tile = v => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: link(v) }, v.title)), h('p', {}, [v.ownerName, ago(v.added), marks(v)].filter(Boolean).join(' · ')))

function library(trash) {
  trash &&= !me.guest
  const words = $('search').value.toLowerCase().split(/\s+/).filter(Boolean)
  const all = [...videos.values()].filter(v => !!v.deleted === trash && (trash || !v.hidden))
  const choosing = more.picking && !me.guest, grouped = trash || words.length || choosing ? new Map() : groups.seriesOf() // episodes are in their series
  const apart = all.filter(v => grouped.has(v.episode?.key)).length
  const list = all.filter(v => !grouped.has(v.episode?.key)).filter(v => { const t = `${v.title} ${v.description} ${v.ownerName} ${v.source?.video || ''}`.toLowerCase(); return words.every(w => t.includes(w)) })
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
  const rows = [...document.querySelectorAll('.row-of')].map(e => e.scrollLeft), found = words.length && !trash ? saidShelf() : ''
  $('view').replaceChildren(...(words.length || trash || choosing ? [] : shelves()).filter(Boolean),
    h('div', { class: 'bargroup' }, h('p', { class: 'quiet' }, trash ? `Deleted for good ${trashDays} days after being put here.` : `${count(list.length)}${apart ? `, and ${apart} in series` : ''}${me.guest ? '' : ` · ${size(free)} free on the server`}`), h('div', { class: 'row' }, me.admin && !trash && !words.length ? h('button', { onclick: fromFolder }, 'Add from a folder') : '', me.guest || !list.length || choosing ? '' : h('button', { onclick: () => more.pick(true) }, 'Choose several'), trash && !choosing && all.some(mine) ? h('button', { class: 'bad', onclick: () => emptyTrash(all.filter(mine)) }, 'Empty the trash') : '', choice)),
    list.length ? h('div', { class: 'grid' }, list.map(v => h('article', { class: 'tile' }, choosing ? more.pickShot(v) : shot(v), h('h3', {}, h('a', { href: '#/v/' + v.id }, v.title)),
      h('p', {}, trash ? `Deleted ${ago(v.deleted)}` : [v.ownerName, ago(v.added), marks(v)].filter(Boolean).join(' · ')),
      likes(v) && !trash ? h('p', {}, likes(v)) : '',
      h('p', {}, v.source ? (v.plan.mode === 'copy' ? `${v.source.video} ${lines(v.source)}` : codecs(v).split(', sound')[0].split(', AAC')[0]) : ''),
      trash && mine(v) && !choosing ? h('div', { class: 'row' }, small('Put back', () => restore(v)), small('Delete for good', () => erase(v))) : '')))
      : found || apart ? '' : h('p', { class: 'quiet' }, 'Nothing matches that search.'), found, choosing ? more.pickBar(list, trash) : '')
  document.querySelectorAll('.row-of').forEach((e, i) => { e.scrollLeft = rows[i] || 0 })
}

// emptyTrash deletes all of it that this person may, also what a search leaves out of sight.
function emptyTrash(list) {
  const total = list.reduce((n, v) => n + (v.result?.size || v.source?.size || 0), 0), others = [...videos.values()].filter(v => v.deleted).length - list.length
  confirmThen('Empty the trash?', `${count(list.length)} ${list.length === 1 ? 'is' : 'are'} removed from the server for good${total ? `, which frees about ${size(total)}` : ''}. This can’t be undone.${others ? ' Videos of others stay.' : ''}${hid?.set && !hid.open ? ' What’s in the trash of the hidden section stays: open that first to empty it too.' : ''}`, 'Delete them for good',
    () => more.each(list, v => api('DELETE', `/api/videos/${v.id}`), () => toast('The trash is empty.')))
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
  const w = watching
  if (!w) return
  watching = null
  leaveRoom(w)
  const { player } = w, { video } = player
  if (!corner.on || !player.v || video.paused || video.ended || player.away || !videos.has(w.id)) return player.close()
  // It plays on in the corner, in the same element.
  mini = w
  player.small = true
  if (document.fullscreenElement) document.exitFullscreen().catch(() => {})
  $('mini').replaceChildren(h('div', { class: 'minibar' }, h('a', { href: link(player.v, albums.get(w.album)) }, player.v.title), h('button', { class: 'plain', 'aria-label': 'Stop and close', onclick: shutMini }, '✕')), player.frame)
  $('mini').hidden = false
}
function shutMini() {
  mini?.player.close()
  mini = null
  $('mini').hidden = true
  $('mini').replaceChildren()
}
function leaveRoom(w) { w.room?.close(); w.room = null }

async function together(v) {
  const r = await attempt(() => api('POST', `/api/videos/${v.id}/together`, { at: watching?.player.video.currentTime || 0 }))
  if (r) open(link(v) + '/t/' + r.id)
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
// The videos that come after this one: the album's, when it was opened from one, else the others from newest to oldest.
function after(w) {
  const a = albums.get(w.album)
  if (a) { const list = inAlbum(a).filter(shows); return { a, list, here: list.findIndex(v => v.id === w.id) } }
  const self = videos.get(w.id), series = self && groups.inSeries(self)
  if (series) { const list = series.filter(v => shows(v) || v.id === w.id); return { series, list, here: list.findIndex(v => v.id === w.id) } }
  const list = [...videos.values()].filter(v => (shows(v) || v.id === w.id && !v.deleted) && !!v.hidden === !!self?.hidden).sort((a, b) => b.added.localeCompare(a.added))
  return { list, here: list.findIndex(v => v.id === w.id) }
}
function following(w) {
  if (w.room) return null // the others would be left behind
  const { a, list, here } = after(w), v = here >= 0 && list[here + 1]
  return v ? { title: v.title, go: () => open(link(v, a)) } : null
}

// showNext fills the list beside the player. Without an album it goes on from the video that's open, so each click moves
// on to one not seen yet.
function showNext() {
  const w = watching, { a, series, list, here } = after(w), shown = a || series ? list : [...list.slice(here + 1), ...list.slice(0, Math.max(0, here))].slice(0, 30)
  const now = JSON.stringify([a?.title, series?.[0].episode, w.id, autoNext.on, shown.map(v => [v.id, v.title, v.picture, marks(v), Math.floor((places.get(v.id)?.at || 0) / 30)])])
  if (now === w.nextShown) return
  w.nextShown = now
  w.next.hidden = !shown.length
  w.next.replaceChildren(a ? h('h2', {}, h('a', { href: '#/a/' + a.id }, a.title)) : series ? h('h2', {}, h('a', { href: `#/series/${encodeURIComponent(series[0].episode.key)}${series[0].hidden ? '/hidden' : ''}` }, series[0].episode.series)) : h('h2', {}, 'More videos'),
    h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: autoNext.on, onchange: e => { autoNext.on = e.target.checked } }), 'Play the next one by itself'),
    h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: corner.on, onchange: e => { corner.on = e.target.checked } }), 'Keep playing in the corner'),
    ...shown.map(v => h('article', { class: v.id === w.id ? 'here' : '' }, shot(v, link(v, a)), h('div', {}, h('h3', {}, h('a', { href: link(v, a), 'aria-current': v.id === w.id ? 'true' : undefined }, v.title)),
      h('p', {}, series ? groups.code(v.episode) : [v.ownerName, ago(v.added)].filter(Boolean).join(' · ')), marks(v) ? h('p', {}, marks(v)) : ''))))
}

// keep tells the server how far this person is; guests' own browsers keep it.
function keep(v, at, last, watched) {
  if (me.guest) { if (last) localStorage.removeItem('at-' + v.id); else localStorage['at-' + v.id] = Math.floor(at); return }
  api('PUT', `/api/videos/${v.id}/place`, { at, watched }, true).catch(() => {})
}
function begunAt(v) {
  const p = me.guest ? { at: Number(localStorage['at-' + v.id]) || 0 } : places.get(v.id)
  return p && !p.done && p.at > 5 && p.at < v.result.duration - 5 ? p.at : 0
}

const wordsOf = v => JSON.stringify([v.subs?.version, (v.subs?.others || []).filter(o => o.status === 'ready').map(o => o.version)])

function watch(v, album, t, room) {
  if (!watching) {
    const box = (tag, c, more) => h(tag, { class: c, ...more })
    const old = mini, screen = old?.screen || box('div', 'screen'), quality = old?.quality || box('div', 'quality', { hidden: true })
    if (old) { mini = null; old.player.small = false; screen.replaceChildren(old.player.frame); $('mini').hidden = true; $('mini').replaceChildren() }
    watching = Object.assign(old || { screen, quality, player: new Player(screen, quality) }, { nextShown: '', talked: undefined, room: null, roomBox: box('section', 'panel', { hidden: true }), chapters: box('section', 'panel'), intro: box('section', 'panel'), read: box('section', 'panel', { hidden: true }), trim: box('section', 'panel', { hidden: true }), head: box('div', 'head'), about: box('p', 'about'), state: box('div', 'panel'), talk: box('section', 'panel'), subs: box('section', 'panel'),
      streamsBox: box('section', 'panel'), facts: box('section', 'panel'), next: box('aside', 'next', { 'aria-label': 'More videos' }) })
    const w = watching
    $('view').replaceChildren(h('div', { class: 'watch' }, h('div', { class: 'part' }, screen, quality, w.trim, w.head, w.about), w.next,
      h('div', { class: 'part more' }, w.state, w.roomBox, w.chapters, w.intro, w.read, w.talk, w.subs, w.streamsBox, w.facts)))
  }
  const w = watching
  if (w.id !== v.id) { w.id = v.id; w.plays = undefined; w.streams = undefined; w.made = undefined; w.trim.hidden = true; w.talked = undefined; w.talk.replaceChildren(); w.asked = t }
  else if (t !== undefined && t !== w.asked) { w.asked = t; w.player.video.currentTime = t; w.player.begin() }
  w.album = album
  if (w.room && w.room.id !== room) leaveRoom(w)
  document.title = v.hidden ? 'Reelhouse' : `${v.title} · Reelhouse` // the browser's history keeps titles
  showNext()

  // The player stays as it is while other things about the video change.
  const plays = v.result && !v.deleted ? `${v.id} ${v.made || ''} ${v.result.size} ${v.took}` : ''
  const streams = v.streams?.status === 'ready' ? v.streams.version : ''
  // The qualities, once made, are used from the next time, unless it isn't playing yet. If they're gone, so is their player.
  if (plays !== w.plays || !plays || (streams !== w.streams && (!w.player.used || w.streams))) {
    const same = plays === w.plays && w.player.v, at = same ? w.player.video.currentTime : 0 // the same video, played another way: go on there
    const on = same && !w.player.video.paused
    if (plays) w.player.show(v, `/media/${v.id}`, { from: at || (room ? 0 : t || begunAt(v)), tv: me.guest ? null : async () => (await api('POST', `/api/videos/${v.id}/tv`)).url, start: clicked || on, ontrouble: me.guest ? null : x => api('POST', '/api/trouble', { video: v.id, ...x }).catch(() => {}), onplace: (at, last, watched) => keep(v, at, last, watched), next: () => following(w), help: keysHelp })
    else {
      w.player.stop()
      w.screen.replaceChildren(h('p', {}, v.deleted ? 'This video is in the trash.' : v.status === 'failed' ? 'This video couldn’t be converted.' : 'It can be watched here as soon as it’s converted.'))
    }
    w.plays = plays
    w.streams = plays && streams
    w.words = wordsOf(v)
  } else if (w.player.v) { // subtitles and timeline pictures come in while it plays
    w.player.v = { ...w.player.v, subs: v.subs, preview: v.preview, chapters: v.chapters, intro: v.intro }
    w.player.marks?.()
    if (w.words !== wordsOf(v)) { w.words = wordsOf(v); w.player.subtitles() }
  }

  if (room && plays && !w.room && !me.guest) w.room = new Together(room, w.player, w.roomBox, () => { const v = videos.get(w.id); leaveRoom(w); if (watching === w && v) { history.replaceState(null, '', link(v)); render() } })

  const hearts = v.hearts || [], loved = hearts.includes(me.name)
  w.head.replaceChildren(h('div', {}, h('h1', {}, v.title), h('p', { class: 'quiet' }, [v.ownerName ? `${v.ownerName} added it ${ago(v.added)}` : `Added ${ago(v.added)}`, marks(v), v.recorded ? `filmed ${new Date(v.recorded).toLocaleDateString(undefined, { dateStyle: 'long' })}` : ''].filter(Boolean).join(' · '))),
    h('div', { class: 'buttons' }, v.deleted ? (mine(v) ? [h('button', { onclick: () => restore(v) }, 'Put back'), h('button', { class: 'bad', onclick: () => erase(v) }, 'Delete for good')] : [])
      : [me.guest ? '' : h('button', { class: 'heart', 'aria-pressed': String(loved), 'aria-label': `Like it (${hearts.length})`, title: hearts.length ? 'Liked by ' + hearts.map(who).join(', ') : 'Like it', onclick: () => attempt(() => api(loved ? 'DELETE' : 'POST', `/api/videos/${v.id}/heart`)) }, loved ? '♥' : '♡', hearts.length ? ` ${hearts.length}` : ''),
        mine(v) && v.result && !v.hidden ? h('button', { onclick: () => share('videos', v) }, works(v.share) ? 'Shared' : 'Share') : '', me.guest || v.hidden ? '' : h('button', { onclick: () => toAlbum(v) }, 'Album'),
        mine(v) && v.status === 'ready' ? h('button', { onclick: () => trimmer(v) }, 'Trim') : '', !me.guest && v.result && v.status === 'ready' ? [h('button', { onclick: () => trimmer(v, true) }, 'Clip'), w.room || v.hidden ? '' : h('button', { onclick: () => together(v) }, 'Watch together')] : '',
        v.result ? h('button', { onclick: () => more.download(v) }, 'Download') : '',
        mine(v) ? h('button', { onclick: () => edit(v) }, 'Edit') : '', mine(v) ? h('button', { class: 'bad', onclick: () => remove(v) }, 'Delete') : '']))
  w.about.textContent = v.description
  w.about.hidden = !v.description

  const again = mine(v) && (v.hasSource || v.original) && !v.deleted && (v.status === 'failed' || v.status === 'ready')
  w.state.hidden = !(busy(v) || (v.error && !v.deleted))
  w.state.replaceChildren(...(busy(v) ? [h('h2', {}, codecs(v) || 'Checking the file'), h('p', { class: 'quiet doing' }, doing(v)), bar('Conversion')] :
    [h('p', { class: 'error' }, v.error), (again || v.clips && !v.hasSource && mine(v)) && v.status === 'failed' ? h('div', { class: 'buttons' }, h('button', { onclick: () => v.hasSource || v.original ? convertAgain(v) : attempt(() => api('POST', `/api/videos/${v.id}/convert`)) }, 'Try again')) : '']))
  if (busy(v)) setBar(w.state.querySelector('.bar'), v.progress?.percent || 0)

  talk(w, v)
  const parts = more.chaptersPanel(v, w.player)
  w.chapters.hidden = !parts
  w.chapters.replaceChildren(...(parts || []))
  const opening = groups.introPanel(v, w.player)
  w.intro.hidden = !opening
  w.intro.replaceChildren(...(opening || []))
  more.readAlong(w.read, v, w.player)
  const words = subsPanel(v)
  w.subs.hidden = !words
  w.subs.replaceChildren(...(words || []))
  const box = streamsPanel(v)
  w.streamsBox.hidden = !box
  w.streamsBox.replaceChildren(...(box || []))

  w.facts.hidden = !v.source
  if (v.source) w.facts.replaceChildren(...facts(v, again))
}

const keysHelp = () => dialog(h('h2', {}, 'Keys'), h('table', {}, h('tbody', {}, shortcuts.map(([k, t]) => h('tr', {}, h('th', { scope: 'row' }, k), h('td', {}, t))))), h('div', { class: 'buttons' }, h('button', { class: 'main', onclick: close }, 'Close')))

// ---- comments. What someone is writing stays while others' comments come in.
function talk(w, v) {
  w.talk.hidden = me.guest || !!v.deleted
  if (w.talk.hidden) return
  if (!w.talk.firstChild) {
    const text = h('textarea', { rows: '2', maxlength: '2000', placeholder: 'Write a comment', 'aria-label': 'Write a comment' })
    w.talk.replaceChildren(h('h2', {}, 'Comments'), h('ul', { class: 'comments' }), h('form', { class: 'write', onsubmit: e => {
      e.preventDefault()
      if (!text.value.trim()) return
      attempt(async () => { await api('POST', `/api/videos/${w.id}/comments`, { text: text.value }); text.value = '' })
    } }, text, h('button', {}, 'Send')))
  }
  const list = v.comments || [], now = JSON.stringify(list)
  if (now === w.talked) return
  w.talked = now
  w.talk.querySelector('h2').textContent = list.length ? `Comments (${list.length})` : 'Comments'
  w.talk.querySelector('ul').replaceChildren(...list.map(c => h('li', {}, h('p', { class: 'quiet' }, h('b', {}, c.shown), ` ${ago(c.when)} `, c.who === me.name || mine(v) ? h('button', { class: 'link', 'aria-label': `Delete the comment of ${c.shown}`,
    onclick: () => attempt(() => api('DELETE', `/api/videos/${v.id}/comments/${c.id}`)) }, 'Delete') : ''), h('p', { class: 'text' }, c.text))))
}

// ---- subtitles
const languages = ['en', 'nl', 'de', 'fr', 'es', 'pt', 'it', 'pl', 'ru', 'uk', 'tr', 'ar', 'fa', 'he', 'hi', 'bn', 'ur', 'zh', 'ja', 'ko', 'vi', 'th', 'id', 'tl', 'sv', 'da', 'no', 'fi', 'cs', 'sk', 'hu', 'ro', 'bg', 'el', 'hr', 'sr', 'ca', 'cy', 'af']
function subsPanel(v) {
  const s = v.subs
  if (v.deleted || v.status !== 'ready' || me.guest) return ''
  const listen = canWrite && v.result?.audio // it has something to listen to
  if (!s && !listen && !mine(v)) return ''
  const file = h('input', { type: 'file', accept: '.srt,.vtt,text/vtt', hidden: true, onchange: e => attempt(async () => {
    const f = e.target.files[0]
    if (!f) return
    if (f.size > 3e6) throw new Error('That file is too large for subtitles.')
    await api('PUT', `/api/videos/${v.id}/subtitles`, { text: await f.text() })
    toast('The subtitles are in.')
  }) })
  const own = [file, h('button', { onclick: () => file.click() }, 'Use my own file')]
  const make = label => listen ? h('button', { onclick: () => askLanguage(v) }, label) : ''
  const head = h('h2', {}, 'Subtitles')
  if (s?.status === 'making') {
    const b = bar('Writing the subtitles')
    setBar(b, s.percent || 0)
    return [head, h('p', { class: 'quiet' }, `The server is listening to the video and writing them. ${Math.floor(s.percent || 0)}%`), b, mine(v) ? h('div', { class: 'buttons' }, h('button', { onclick: () => dropSubs(v) }, 'Stop')) : '']
  }
  if (s?.status === 'ready') return [head, h('p', { class: 'quiet' }, s.own ? 'From someone’s own file.' : `Written by the server${s.lang ? `, in ${languageName(s.lang)}` : ''}. It mishears things now and then.`, ' Turn them on in the player.'),
    h('div', { class: 'buttons' }, h('a', { class: 'button', href: `/media/${v.id}/subtitles.vtt?v=${s.version}`, download: v.title + '.vtt' }, 'Download'), mine(v) ? [make('Write again…'), ...own, h('button', { class: 'bad', onclick: () => confirmThen('Delete the subtitles?', 'They can be written again later.', 'Delete the subtitles', () => dropSubs(v)) }, 'Delete')] : ''), groups.translations(v, canTranslate)]
  const text = s?.status === 'failed' ? s.error : s?.status === 'none' ? 'There are none.' : listen ? s?.error || 'They’re written when the server has nothing else to do.' : 'There are none yet.'
  return [head, h('p', { class: s?.status === 'failed' ? 'error' : 'quiet' }, text), mine(v) ? h('div', { class: 'buttons' }, make('Write them now…'), ...own) : '']
}
const dropSubs = v => attempt(() => api('DELETE', `/api/videos/${v.id}/subtitles`))
function askLanguage(v) {
  dialog(h('form', { method: 'dialog', onsubmit: e => { const lang = new FormData(e.target).get('lang'); attempt(() => api('POST', `/api/videos/${v.id}/subtitles`, { lang })) } }, h('h2', {}, 'Write the subtitles'),
    h('label', {}, 'Language spoken', h('select', { name: 'lang' }, h('option', { value: 'auto' }, 'Find out by itself'), languages.map(c => [languageName(c), c]).sort((a, b) => a[0].localeCompare(b[0])).map(([t, c]) => h('option', { value: c }, t))),
      h('span', { class: 'hint' }, 'Choosing it helps when the video begins with music or has little speech.')),
    h('p', { class: 'quiet' }, 'The sound stays on the server.'), h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Write them'))))
}

// ---- trimming
// With clip, the part goes to the highlights and the video stays as it is.
function trimmer(v, clip) {
  const w = watching, video = w.player.video, d = v.result.duration
  let from = 0, to = d, ending
  const range = (label, value, f) => h('label', {}, label, h('input', { type: 'range', min: '0', max: String(d), step: '0.1', value: String(value), oninput: e => { f(Number(e.target.value)); video.pause() } }))
  const text = h('p', {}), start = range('Start', 0, n => { from = Math.min(n, to - 1); show(from) }), end = range('End', d, n => { to = Math.max(n, from + 1); show(to) })
  const exact = s => clock(s) + '.' + Math.floor(s * 10 % 10)
  const save = clip ? h('button', { class: 'main', onclick: () => { more.addClip(v, from, to); shut() } }, 'Add to highlights') : h('button', { class: 'main', onclick: () => attempt(async () => { await api('POST', `/api/videos/${v.id}/trim`, { from, to }); shut(); toast('It’s being trimmed. The video as it was still plays meanwhile.') }) }, 'Trim')
  const show = at => {
    start.lastChild.value = from; end.lastChild.value = to
    text.textContent = `Keeps ${exact(from)} to ${exact(to)}: ${exact(to - from)} of ${exact(d)}.`
    save.disabled = !clip && from < 0.05 && to > d - 0.05
    if (at !== undefined) video.currentTime = at
  }
  const shut = () => { w.trim.hidden = true; clearInterval(ending) }
  const button = (t, f, c) => h('button', { class: c, onclick: f }, t)
  w.trim.replaceChildren(h('h2', {}, clip ? 'Clip for highlights' : 'Trim'), h('p', { class: 'quiet' }, clip ? 'Choose a part to join with parts of other videos. This video stays as it is.' : 'Choose what to keep. The whole video is kept too, so you can bring it back, until you delete it to free its space.'), start, end, text,
    h('div', { class: 'buttons' }, button('Start at this moment', () => { from = Math.min(video.currentTime, to - 1); show() }), button('End at this moment', () => { to = Math.max(video.currentTime, from + 1); show() }),
      button('Play what’s kept', () => {
        video.currentTime = from
        video.play().catch(() => {})
        clearInterval(ending)
        ending = setInterval(() => { if (video.currentTime >= to) { video.pause(); clearInterval(ending) } }, 60)
      })),
    h('div', { class: 'buttons' }, v.trimmed && !clip ? button('Bring back the whole video', () => attempt(async () => { await api('POST', `/api/videos/${v.id}/trim`, { from: 0, to: 0 }); shut(); toast('The whole video is coming back.') })) : '', button('Cancel', shut), save))
  w.trim.hidden = false
  show()
  w.trim.scrollIntoView({ block: 'nearest', behavior: 'smooth' })
}

// ---- albums
function editAlbum(a) {
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target), body = { title: d.get('title'), description: d.get('description'), open: d.has('open') }
    attempt(async () => { const x = await api(a ? 'PATCH' : 'POST', '/api/albums' + (a ? '/' + a.id : ''), body); albums.set(x.id, x); close(); if (!a) location.hash = '#/a/' + x.id })
  } }, h('h2', {}, a ? 'Edit album' : 'New album'), h('label', {}, 'Name', h('input', { type: 'text', name: 'title', value: a?.title || '', maxlength: '200', required: true })),
    h('label', {}, 'Description', h('textarea', { name: 'description', rows: '3', maxlength: '5000' }, a?.description || '')),
    h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'open', checked: !!a?.open }), 'Everyone with an account can add videos'),
    h('p', { class: 'quiet' }, 'People see an album when they can watch at least one video in it, and only those videos.'),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, a ? 'Save' : 'Make it'))))
}
function toAlbum(v) {
  const list = [...albums.values()].filter(a => mineAlbum(a) || a.open).sort((a, b) => a.title.localeCompare(b.title)), name = h('input', { type: 'text', maxlength: '200', 'aria-label': 'Name of a new album', placeholder: 'New album' })
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const on = new FormData(e.target).getAll('in')
    attempt(async () => {
      for (const a of list) {
        const was = a.videos.includes(v.id), is = on.includes(a.id)
        if (is && !was) await api('POST', `/api/albums/${a.id}/videos`, { videos: [v.id] })
        if (was && !is) await api('DELETE', `/api/albums/${a.id}/videos/${v.id}`)
      }
      if (name.value.trim()) await api('POST', '/api/albums', { title: name.value, videos: [v.id] })
      close(); toast('Saved.')
    })
  } }, h('h2', {}, 'Albums with this video'), h('div', { class: 'chosen' }, list.map(a => { const is = a.videos.includes(v.id); return h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'in', value: a.id, checked: is, disabled: is && !mineAlbum(a) && !mine(v) }), a.title) }), name),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Save'))))
}
function addVideos(a) {
  const list = [...videos.values()].filter(v => !v.deleted && !v.hidden && !a.videos.includes(v.id)).sort((x, y) => y.added.localeCompare(x.added))
  dialog(h('form', { method: 'dialog', onsubmit: e => { const ids = new FormData(e.target).getAll('v'); if (ids.length) attempt(() => api('POST', `/api/albums/${a.id}/videos`, { videos: ids })) } }, h('h2', {}, `Add videos to “${a.title}”`),
    list.length ? h('div', { class: 'chosen' }, list.map(v => h('label', { class: 'check pick' }, h('input', { type: 'checkbox', name: 'v', value: v.id }), v.picture ? h('img', { src: `/media/${v.id}/picture.jpg?v=${v.picture}`, alt: '', loading: 'lazy' }) : h('i'), h('span', {}, v.title)))) : h('p', { class: 'quiet' }, 'All videos are in it already.'),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Add'))))
}
function albumPage(a) {
  const list = inAlbum(a), can = mineAlbum(a), first = list.find(shows)
  document.title = `${a.title} · Reelhouse`
  const move = (i, by) => { const ids = list.map(v => v.id); [ids[i], ids[i + by]] = [ids[i + by], ids[i]]; attempt(() => api('PATCH', '/api/albums/' + a.id, { videos: ids })) }
  $('view').replaceChildren(h('div', { class: 'albumhead' }, h('div', { class: 'head' }, h('div', {}, h('h1', {}, a.title), h('p', { class: 'quiet' }, [count(list.length), a.ownerName ? `made by ${a.ownerName}` : '', a.open ? 'everyone can add videos' : '', works(a.share) ? 'shared with a link' : ''].filter(Boolean).join(' · '))),
    h('div', { class: 'buttons' }, first ? h('a', { class: 'button main', href: link(first, a) }, 'Play all') : '', can || a.open && !me.guest ? h('button', { onclick: () => addVideos(a) }, 'Add videos') : '',
      can ? [h('button', { onclick: () => share('albums', a) }, works(a.share) ? 'Shared' : 'Share'), h('button', { onclick: () => editAlbum(a) }, 'Edit'), h('button', { class: 'bad', onclick: () => confirmThen('Delete this album?', `Only the album “${a.title}” goes. The videos in it stay.`, 'Delete the album', () => attempt(async () => {
        await api('DELETE', '/api/albums/' + a.id); location.hash = '#/' })) }, 'Delete')] : '')), a.description ? h('p', { class: 'about' }, a.description) : ''),
  list.length ? h('div', { class: 'grid' }, list.map((v, i) => h('article', { class: 'tile' }, shot(v, link(v, a)), h('h3', {}, h('a', { href: link(v, a) }, v.title)), h('p', {}, [v.ownerName, ago(v.added), marks(v)].filter(Boolean).join(' · ')),
    can || mine(v) ? h('div', { class: 'row' }, can && list.length > 1 ? [h('button', { class: 'small', disabled: i === 0, 'aria-label': `Move “${v.title}” forward`, onclick: () => move(i, -1) }, '←'), h('button', { class: 'small', disabled: i === list.length - 1, 'aria-label': `Move “${v.title}” back`, onclick: () => move(i, 1) }, '→')] : '',
      small('Take out', () => attempt(() => api('DELETE', `/api/albums/${a.id}/videos/${v.id}`)))) : ''))) : h('div', { class: 'empty' }, h('h2', {}, 'No videos in it yet'), h('p', { class: 'quiet' }, 'Add some here, or press Album on a video.')))
}

// ---- adding files that are on the server already
async function fromFolder() {
  const x = await attempt(() => api('GET', '/api/import'))
  if (!x) return
  const ready = x.files.filter(f => !f.busy), foldered = ready.some(f => f.path.includes('/'))
  const where = h('p', {}, 'Put videos in this folder on the server, then add them here. They’re moved, not copied.')
  if (!ready.length) return dialog(h('h2', {}, 'Add from a folder'), where, h('p', {}, h('code', {}, x.folder)), h('p', { class: 'quiet' }, x.files.length ? `${count(x.files.length)} in it, still being copied. Try again in a moment.` : 'It’s empty now.'),
    h('div', { class: 'buttons' }, h('button', { onclick: close }, 'Close'), h('button', { class: 'main', onclick: fromFolder }, 'Look again')))
  const double = f => f.twin && !f.gone || f.copy
  const same = f => f.twin ? ` · here already: “${f.twin}”${f.gone ? ', in the trash or not converted' : ''}` : f.copy ? ` · the same as ${f.copy}` : ''
  const boxes = ready.map(f => [f, h('input', { type: 'checkbox', name: 'f', value: f.path, checked: !double(f), disabled: !!double(f) })]), skipAll = skipChoice()
  skipAll.firstChild.onchange = e => { for (const [f, box] of boxes) if (double(f)) { box.disabled = e.target.checked; box.checked = !e.target.checked } }
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target)
    attempt(async () => {
      const files = d.getAll('f')
      if (!files.length) throw new Error(ready.every(f => double(f)) && d.has('skip') ? 'They’re all here already.' : 'Choose at least one video.')
      const r = await api('POST', '/api/import', { files, maxShort: Number(d.get('max')), one: !d.has('copies'), keepSource: d.has('keep'), keepOriginal: d.has('original'), albums: d.has('albums'), skip: d.has('skip'), hidden: d.has('hidden'), ...whoOf(d) })
      close(); toast((r.added ? `${count(r.added)} added. They’re converted one after another.` : 'Nothing was added.') + (r.skipped ? ` ${count(r.skipped)} skipped: here already. The files are still in the folder.` : ''))
    })
  } }, h('h2', {}, `Add from a folder (${count(ready.length)})`), where, h('p', {}, h('code', {}, x.folder)), h('div', { class: 'chosen' }, boxes.map(([f, box]) => h('label', { class: 'check' }, box, h('span', {}, f.path, ' ', h('span', { class: 'hint' }, size(f.size), same(f)))))), skipAll,
    foldered ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'albums', checked: true }), 'Make an album of each folder') : '',
    h('label', {}, 'Picture size', sizeChoice('max', Number(localStorage.maxShort || 0))), copiesChoice(), originalChoice(), whoChoice(), hid?.open ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'hidden' }), 'Put them in the hidden section') : '',
    h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'keep' }), 'Keep the original files too'),
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Add them'))))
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
    v.trimmed ? h('p', { class: 'quiet' }, `It’s trimmed: ${clock(v.trimmed.from)} to ${clock(v.trimmed.to)} of the whole video is kept.`) : '',
    v.original ? h('p', { class: 'quiet' }, `The original quality is kept too: ${v.original.video}${v.original.hdr ? ', ' + v.original.hdr : ''}, ${v.original.width} × ${v.original.height}, ${size(v.original.size)}. Devices that play it get that one.`) : '',
    v.original && mine(v) && !v.deleted ? h('div', { class: 'buttons' }, h('a', { class: 'button', href: `/media/${v.id}/original.mp4?download` }, `Download the original quality (${size(v.original.size)})`), again && !v.hasSource ? h('button', { onclick: () => convertAgain(v) }, 'Convert again…') : '',
      v.status === 'ready' ? h('button', { class: 'bad', onclick: () => confirmThen('Delete the original quality?', `This frees ${size(v.original.size)}. The converted video stays and plays everywhere. This can’t be undone.`, 'Delete it', () => attempt(() => api('DELETE', `/api/videos/${v.id}/original`))) }, 'Delete the original quality') : '') : '',
    mine(v) && v.hasSource && !v.deleted ? h('div', { class: 'buttons' }, h('a', { class: 'button', href: `/media/${v.id}/source` }, `Download the ${v.trimmed ? 'whole video' : 'uploaded file'} (${size(s.size)})`),
      again ? h('button', { onclick: () => convertAgain(v) }, 'Convert again…') : '',
      v.status === 'ready' ? h('button', { class: 'bad', onclick: () => confirmThen(v.trimmed ? 'Delete the whole video?' : 'Delete the uploaded file?', `This frees ${size(s.size)}. ${v.trimmed ? 'The trimmed video stays, but the parts that were cut off are gone' : 'The converted video stays, but it can’t be converted again'}. This can’t be undone.`, v.trimmed ? 'Delete the whole video' : 'Delete the uploaded file',
        () => attempt(() => api('DELETE', `/api/videos/${v.id}/source`))) }, v.trimmed ? 'Delete the whole video' : 'Delete the uploaded file') : '') : '']
}

// ---- share links, of a video or an album (kind: videos or albums)
async function share(kind, x) {
  const path = `/api/${kind}/${x.id}/share`, album = kind === 'albums'
  let now = works(x.share) ? x : await attempt(() => api('POST', path, {}))
  if (!now) return
  const field = h('input', { type: 'text', readonly: true, value: `${location.origin}/s/${now.share.token}`, 'aria-label': 'Link', onfocus: e => e.target.select() })
  const inside = album ? inAlbum(x).filter(shows) : [], theirs = inside.filter(v => v.owner !== now.share.by && !(now.share.admin && !v.private && !v.only?.length)).length
  const closed = inside.filter(v => v.owner === now.share.by && (v.private || v.only?.length)).length
  const day = d => { const t = new Date(d); return new Date(t - t.getTimezoneOffset() * 60000).toISOString().slice(0, 10) }
  const state = h('p', { class: 'quiet' }), ends = h('input', { type: 'date', min: day(Date.now()), value: now.share.ends ? day(now.share.ends) : '' }), password = h('input', { type: 'text', autocomplete: 'off', spellcheck: false, maxlength: '200' })
  const off = h('button', { type: 'button', onclick: () => save({ password: '' }) }, 'Take it off')
  const show = () => {
    const sh = now.share
    state.textContent = [sh.plays ? `Played ${sh.plays === 1 ? 'once' : sh.plays + ' times'} through the link` : 'Not played through the link yet', sh.ends ? `works until ${new Date(sh.ends).toLocaleDateString(undefined, { dateStyle: 'medium' })}` : '', sh.locked ? 'asks for a password' : ''].filter(Boolean).join(' · ') + '.'
    password.value = ''
    password.placeholder = sh.locked ? 'It has one. Type to change it' : 'None'
    off.hidden = !sh.locked
  }
  // The end is always sent with it, as it is in the field: without one the link works until it's turned off.
  const save = body => attempt(async () => {
    const until = ends.value ? new Date(ends.value + 'T23:59:59') : null
    now = await api('POST', path, { ends: until, ...body })
    show(); toast('Saved.')
  })
  ends.onchange = () => save({})
  dialog(h('form', { method: 'dialog', onsubmit: async e => {
    e.preventDefault()
    if (password.value) return save({ password: password.value })
    try { await navigator.clipboard.writeText(field.value); toast('Link copied.'); close() } catch { field.focus(); toast('Copy the selected link.') }
  } }, h('h2', {}, `Share “${x.title}”`), h('p', {}, album ? 'Anyone with this link can watch the videos in this album, without an account. Videos you add later come with it.' : 'Anyone with this link can watch this video, without an account. They can’t see other videos.'),
    theirs ? h('p', { class: 'quiet' }, `${count(theirs)} of others ${theirs === 1 ? 'isn’t' : 'aren’t'} in the link: only ${theirs === 1 ? 'its owner' : 'their owners'} can share ${theirs === 1 ? 'it' : 'them'}.`) : '',
    closed ? h('p', { class: 'error' }, `Careful: ${count(closed)} not everyone may watch ${closed === 1 ? 'is' : 'are'} in the link too.`) : '',
    field, state, h('label', {}, 'Works until (empty: until you turn it off)', ends), h('label', {}, 'Password', h('div', { class: 'row' }, password, h('button', { type: 'button', onclick: () => password.value ? save({ password: password.value }) : password.focus() }, 'Set'), off)),
    h('div', { class: 'buttons' }, h('button', { type: 'button', class: 'bad', onclick: () => attempt(async () => { await api('DELETE', path); close(); toast('The link is off.') }) }, 'Turn the link off'),
      h('button', { type: 'button', onclick: close }, 'Close'), h('button', { class: 'main' }, 'Copy link'))))
  show()
}

const other = v => /HEVC|AV1/.test(v.source?.video || '')
const originalChoice = () => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'original', checked: localStorage.original !== '0' }), h('span', {}, 'Keep the original quality of HEVC and AV1', h('br'), h('span', { class: 'hint' }, 'Most 4K phone videos are HEVC. Devices that play it get the original, with HDR; others get the converted one. It takes up to twice the room. Not when a smaller size is chosen.')))
export function convertAgain(v) {
  dialog(h('form', { method: 'dialog', onsubmit: e => { const d = new FormData(e.target); attempt(() => api('POST', `/api/videos/${v.id}/convert`, { maxShort: Number(d.get('max')), ...(other(v) ? { keepOriginal: d.has('original') } : {}) })) } },
    h('h2', {}, 'Convert again'), h('label', {}, 'Picture size', sizeChoice('max', v.maxShort)), other(v) ? originalChoice() : '', v.result ? h('p', { class: 'quiet' }, 'The video can still be watched meanwhile.') : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Convert'))))
}

function edit(v) {
  const player = watching?.player.v && watching.player.video, at = player?.currentTime || 0
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target)
    attempt(async () => {
      const who = whoOf(d), away = d.has('hidden') && !v.hidden
      if (d.has('picture')) await api('POST', `/api/videos/${v.id}/picture`, { at }) // first: it may be out of sight after this
      await api('PATCH', `/api/videos/${v.id}`, { title: d.get('title'), description: d.get('description'), ...who, ...groups.seriesFrom(d, v), ...(hid?.set ? { hidden: d.has('hidden') } : {}) })
      close()
      if (away) { if (!hid.open) location.hash = '#/'; toast('It’s in the hidden section now.') }
    })
  } }, h('h2', {}, 'Edit video'), h('label', {}, 'Title', h('input', { type: 'text', name: 'title', value: v.title, maxlength: '200', required: true })),
    h('label', {}, 'Description', h('textarea', { name: 'description', rows: '5', maxlength: '5000' }, v.description)),
    whoChoice(v), groups.seriesFields(v),
    hid?.set ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'hidden', checked: !!v.hidden }), h('span', {}, 'In the hidden section', h('br'), h('span', { class: 'hint' }, 'It leaves its albums, and its link and news go. It’s seen only by who opens the section.'))) : '',
    player ? h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'picture' }), h('span', {}, `Use the picture at ${clock(at)} as its cover`, h('br'), h('span', { class: 'hint' }, 'To choose another, pause the video there first.'))) : '',
    h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: close }, 'Cancel'), h('button', { class: 'main' }, 'Save'))))
}

// ---- which page is shown
export function render() {
  const [, id, album, room, t] = location.hash.match(/^#\/v\/([a-z0-9]+)(?:\/a\/([a-z0-9]+))?(?:\/t\/([a-z0-9]+))?(?:\?t=(\d+))?$/) || []
  if (id && videos.has(id)) return watch(videos.get(id), album, t === undefined ? undefined : Number(t), room)
  leave()
  if (location.hash !== '#/golive') air.dropPreview()
  const [, on] = location.hash.match(/^#\/live\/([a-z0-9]+)$/) || []
  if (on && !lives.has(on) && videos.has(on) && !air.watchingLive(on)) { history.replaceState(null, '', '#/v/' + on); return render() } // it was recorded
  if (on) { shutMini(); return air.livePage($('view'), on) }
  air.leaveLive()
  if (!me.guest && location.hash === '#/golive') return air.goLivePage($('view'))
  if (!me.guest && location.hash === '#/tvs') return tvsPage($('view'))
  if (!me.guest && location.hash === '#/storage') return more.storagePage($('view'))
  if (!me.guest && location.hash === '#/highlights') return more.highlightsPage($('view'))
  if (location.hash === '#/hidden' && !me.guest) return groups.hiddenPage($('view'))
  const [, apart, page] = location.hash.match(/^#\/(hidden\/)?(line|doubles|statistics)$/) || []
  if (page && !me.guest && apart && !hid?.open) { history.replaceState(null, '', '#/hidden'); return render() }
  if (page === 'statistics' && me.admin) return statisticsPage($('view'), !!apart)
  if (page && page !== 'statistics' && !me.guest) return (page === 'line' ? linePage : doublesPage)($('view'), !!apart)
  const [, key, secret] = location.hash.match(/^#\/series\/([^/]+)(\/hidden)?$/) || []
  if (key) return groups.seriesPage($('view'), decodeURIComponent(key), !!secret)
  if (location.hash === '#/shared') { history.replaceState(null, '', '#/'); if (!me.guest) more.takeShared().then(f => f.length ? choose(f) : toast('That didn’t come through. Try sharing it again.')) }
  const [, a] = location.hash.match(/^#\/a\/([a-z0-9]+)$/) || []
  if (a && albums.has(a)) return albumPage(albums.get(a))
  if (id || a) return $('view').replaceChildren(h('div', { class: 'empty' }, h('h1', {}, `That ${id ? 'video' : 'album'} isn’t here any more`), h('a', { href: '#/' }, 'Back to all videos')))
  library(location.hash === '#/trash')
}

// swap goes between the hidden section and the other videos while that's open.
const inHidden = () => /^#\/(hidden(\/line|\/doubles|\/statistics)?|series\/[^/]+\/hidden)$/.test(location.hash) || !!videos.get(location.hash.match(/^#\/v\/([a-z0-9]+)/)?.[1])?.hidden
function swap() { const e = $('swap'), there = inHidden(); e.hidden = !hid?.open; e.textContent = there ? 'All videos' : 'Hidden'; e.href = there ? '#/' : '#/hidden' }
let wasHidden = false

export async function load() {
  const all = await api('GET', '/api/all')
  me = all.me; free = all.free || 0; trashDays = all.trashDays
  people = all.people || []; canWrite = !!all.subtitles; pushKey = all.pushKey || ''; hid = all.hidden || null; one = !!all.one; night = all.night || null; obs = !!all.obs; canTranslate = all.translate || []
  videos.clear(); albums.clear(); places.clear(); rooms.clear(); lives.clear()
  for (const x of all.lives || []) lives.set(x.id, x)
  for (const r of all.rooms || []) rooms.set(r.id, r)
  more.setNews(all.news, all.quiet)
  for (const v of all.videos) videos.set(v.id, v)
  for (const a of all.albums) albums.set(a.id, a)
  for (const [id, p] of Object.entries(all.places || {})) places.set(id, p)
  if (mini && !videos.has(mini.id)) shutMini() // it was locked
  $('lock').hidden = !hid?.open; swap(); wasHidden = inHidden()
  $('tohidden').hidden = !hid; $('tostatistics').hidden = !me.admin
  const known = new Set([...uploads.values()].map(u => u.id))
  for (const u of all.uploads || []) if (!known.has(u.id)) uploads.set('n' + ++serial, { ...u, state: 'unfinished' })
  $('upload').hidden = $('more').hidden = $('bell').hidden = me.guest
  if (!me.guest && 'serviceWorker' in navigator) navigator.serviceWorker.register('/worker.js').catch(() => {}) // only on https
  $('signin').hidden = !me.guest
  showWork(); render()
}

// signedOut: Homeport didn't say who this is, so the sign-in ended.
function signedOut() {
  $('offline').hidden = true
  $('upload').hidden = $('more').hidden = $('bell').hidden = $('work').hidden = true
  leave(); shutMini()
  document.title = 'Reelhouse'
  $('view').replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'You need to be signed in'), h('p', { class: 'quiet' }, 'Reelhouse is for people with a Homeport account here.'),
    h('button', { class: 'main', onclick: signIn }, 'Sign in')))
}

const signIn = () => { location.href = '/.homeport/signin?return=' + encodeURIComponent('/' + location.hash) }

// refresh shows what changed, but leaves a page with fields someone may be filling in alone.
function refresh() { if (watching) showNext(); else if (!['#/storage', '#/highlights', '#/golive', '#/doubles', '#/hidden/doubles', '#/statistics', '#/hidden/statistics', '#/tvs'].includes(location.hash)) render() }

let es
// A browser may keep a page that's left for a while, and its line with it: over plain http there are only six.
addEventListener('pagehide', () => es?.close())
addEventListener('pageshow', e => { if (e.persisted) listen() })
export function listen() {
  es?.close()
  es = new EventSource('/api/events')
  const now_ = es
  es.addEventListener('hello', () => { $('offline').hidden = true; load().catch(e => toast(e.message)) })
  es.addEventListener('video', e => {
    const v = JSON.parse(e.data), was = videos.get(v.id)
    videos.set(v.id, v)
    if (was && was.status !== 'ready' && v.status === 'ready' && v.owner === me.name && (!v.hidden || location.hash === '#/hidden')) toast(v.hidden ? 'The video is ready to watch.' : `“${v.title}” is ready to watch.`) // it stays a moment on the next page
    showWork()
    if (watching?.id === v.id) render(); else refresh()
  })
  es.addEventListener('progress', e => {
    const { id, progress } = JSON.parse(e.data), v = videos.get(id)
    if (!v) return
    v.progress = progress
    showJob('v' + id); lineMoved(v)
    if (watching?.id === id && busy(v) && watching.state.querySelector('.bar')) {
      watching.state.querySelector('.doing').textContent = doing(v)
      setBar(watching.state.querySelector('.bar'), progress.percent)
    }
  })
  es.addEventListener('streams', e => {
    const { id, progress } = JSON.parse(e.data), v = videos.get(id)
    if (!v?.streams) return
    v.streams.progress = progress
    showJob('s' + id); lineMoved(v, true)
    const b = watching?.id === id && making(v) && watching.streamsBox.querySelector('.bar')
    if (b) { setBar(b, progress.percent); watching.streamsBox.querySelector('.doing').textContent = doingStreams(v) }
  })
  es.addEventListener('gone', e => { const x = JSON.parse(e.data); if (x.live) { if (lives.delete(x.live)) refresh(); return } if (x.room) { rooms.delete(x.room); return refresh() } if (x.album) albums.delete(x.album); else { videos.delete(x.id); if (mini?.id === x.id) shutMini() } showWork(); if (watching && !x.id) showNext(); else render() })
  es.addEventListener('album', e => { const a = JSON.parse(e.data); albums.set(a.id, a); refresh() })
  es.addEventListener('room', e => { const r = JSON.parse(e.data); rooms.set(r.id, r); if (!watching) refresh() })
  es.addEventListener('live', e => { const x = JSON.parse(e.data); lives.set(x.id, x); if (!watching) refresh() })
  es.addEventListener('news', e => more.addNews(JSON.parse(e.data)))
  es.addEventListener('seen', more.newsSeen)
  es.addEventListener('place', e => { const { id, place } = JSON.parse(e.data); if (place) places.set(id, place); else places.delete(id); if (mini?.id !== id) refresh() })
  es.onerror = async () => {
    const e = await api('GET', '/api/all').catch(e => e)
    if (es !== now_) return // another connection took over
    if (e?.status === 401) { es.close(); return signedOut() }
    $('offline').hidden = false
    if (es.readyState === EventSource.CLOSED) setTimeout(listen, 4000)
  }
}

$('signin').onclick = signIn
$('lock').onclick = groups.lock
$('bell').onclick = () => more.showNews()
$('menu').onclick = e => { const a = e.target.closest('a'); if (!a) return; $('menu').hidePopover(); if (a.hash === location.hash) moved() } // the page it's on already is shown afresh
if ('serviceWorker' in navigator) navigator.serviceWorker.addEventListener('message', e => { if (/^#\//.test(e.data?.go)) location.hash = e.data.go }) // a notification was pressed
$('upload').onclick = () => $('files').click()
$('files').onchange = e => { choose(e.target.files); e.target.value = '' }
$('search').oninput = () => { listenFor($('search').value.trim()); if (/^#\/([va]|live)\//.test(location.hash)) location.hash = '#/'; else render() }
const moved = () => { if (inHidden() !== wasHidden) { wasHidden = !wasHidden; $('search').value = ''; listenFor('') } swap(); if (more.picking) more.pick(false); showWork(); render(); scrollTo(0, 0) }
addEventListener('hashchange', moved)
// open shows a video during the click itself, not after it as following the link would: Safari only lets a video start by
// itself then.
function open(hash) {
  if (hash !== location.hash) history.pushState(null, '', hash)
  clicked = true
  try { moved() } finally { clicked = false }
}
addEventListener('click', e => {
  const a = e.target.closest?.('a[href^="#/v/"]')
  if (!a || e.defaultPrevented || e.button || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
  e.preventDefault()
  open(a.hash)
})
addEventListener('pagehide', () => (watching || mini)?.player.told())
addEventListener('beforeunload', e => { if ([...uploads.values()].some(u => u.state === 'sending' || u.state === 'waiting')) e.preventDefault() })
let over = 0
const hasFiles = e => !me.guest && e.dataTransfer?.types.includes('Files')
addEventListener('dragenter', e => { if (hasFiles(e)) { over++; $('drop').hidden = false } })
addEventListener('dragleave', e => { if (hasFiles(e) && --over <= 0) { over = 0; $('drop').hidden = true } })
addEventListener('dragover', e => { if (hasFiles(e)) e.preventDefault() })
addEventListener('drop', e => { if (hasFiles(e)) { e.preventDefault(); over = 0; $('drop').hidden = true; choose(e.dataTransfer.files) } })
listen()

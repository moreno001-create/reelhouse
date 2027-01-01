// The parts of the page next to the library and the player: chosen videos, storage, highlights, chapters, reading along,
// downloads, news and notifications.
import { h, clock, qualityName } from './player.js'
import { allToSeries } from './groups.js'
import { troublePanel } from './line.js'
import { hid, one, making, load, api, attempt, toast, dialog, close, confirmThen, whoChoice, whoOf, size, ago, count, shows, mine, mineAlbum, shot, link, videos, albums, me, pushKey, render, watching } from './app.js'

const plural = (n, one, many) => `${n} ${n === 1 ? one : many}`
const cancel = (label = 'Cancel') => h('button', { type: 'button', onclick: close }, label)

// ---- choosing several videos
export const picked = new Set()
export let picking = false
export function pick(on) { picking = on; picked.clear(); render() }

export function pickShot(v) {
  const a = shot(v), on = picked.has(v.id)
  return h('button', { class: 'shot pickable', 'aria-pressed': String(on), 'aria-label': `Choose “${v.title}”`, onclick: () => { if (on) picked.delete(v.id); else picked.add(v.id); render(); document.querySelector(`[data-pick="${v.id}"]`)?.focus() }, 'data-pick': v.id }, [...a.childNodes], h('span', { class: 'tick', 'aria-hidden': 'true' }, on ? '✓' : ''))
}

// each does something with every video, a few at a time, and says how it went.
export async function each(list, f, done) {
  const todo = [...list], wrong = []
  await Promise.all(Array.from({ length: 4 }, async () => { for (let v; (v = todo.shift());) try { await f(v) } catch (e) { wrong.push(`“${v.title}”: ${e.message}`) } }))
  if (wrong.length) toast(`${plural(wrong.length, 'video', 'videos')} didn’t work. ${wrong[0]}`)
  else if (done) done()
  return !wrong.length
}

export function pickBar(shown, trash) {
  const list = [...picked].map(id => videos.get(id)).filter(v => v && !!v.deleted === trash), own = list.filter(mine), n = list.length
  const others = n - own.length, but = others ? ` ${plural(others, 'video of someone else is', 'videos of others are')} left as ${others === 1 ? 'it is' : 'they are'}.` : ''
  const button = (label, f, on, c) => h('button', { class: c, disabled: !on, onclick: f }, label)
  const trashThem = () => confirmThen(`Delete ${count(own.length)}?`, `They go to the trash, and can be put back from there.${but}`, 'Delete', () => each(own, v => api('POST', `/api/videos/${v.id}/trash`), () => {
    pick(false)
    toast(`${count(own.length)} moved to the trash.`, 'Undo', () => each(own, v => api('POST', `/api/videos/${v.id}/restore`)))
  }))
  return h('div', { class: 'pickbar', role: 'region', 'aria-label': 'Chosen videos' }, h('b', {}, `${n} chosen`),
    h('div', { class: 'buttons' }, button(n && n >= shown.length ? 'None' : 'All', () => { if (n >= shown.length) picked.clear(); else for (const v of shown) picked.add(v.id); render() }, shown.length),
      trash ? [button('Put back', () => each(own, v => api('POST', `/api/videos/${v.id}/restore`), () => pick(false)), own.length),
        button('Delete for good', () => confirmThen(`Delete ${count(own.length)} for good?`, `They’re removed from the server. This can’t be undone.${but}`, 'Delete for good', () => each(own, v => api('DELETE', `/api/videos/${v.id}`), () => { pick(false); toast('Deleted.') })), own.length, 'bad')]
        : [button('Album', () => allToAlbum(list), n), button('Series', () => allToSeries(own, each, () => { pick(false); toast('Saved.') }), own.length), button('Who can watch', () => allWho(own, but), own.length),
          hid?.set ? button('Hide', () => confirmThen(`Put ${count(own.length)} in the hidden section?`, `They leave their albums, and their links and news go. They’re seen only by who opens the section with its password.${but}`, 'Hide', () => each(own, v => api('PATCH', `/api/videos/${v.id}`, { hidden: true }), () => { pick(false); toast('They’re in the hidden section now.') })), own.length) : '', button('Delete', trashThem, own.length, 'bad')],
      h('button', { onclick: () => pick(false) }, 'Done')))
}
function allToAlbum(list) {
  const can = [...albums.values()].filter(a => mineAlbum(a) || a.open).sort((a, b) => a.title.localeCompare(b.title)), ids = list.map(v => v.id)
  const name = h('input', { type: 'text', maxlength: '200' }), field = h('label', { hidden: can.length > 0 }, 'Name of the new album', name)
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const to = new FormData(e.target).get('to')
    attempt(async () => {
      if (to) await api('POST', `/api/albums/${to}/videos`, { videos: ids })
      else await api('POST', '/api/albums', { title: name.value, videos: ids })
      close(); pick(false); toast(`${count(ids.length)} put in “${to ? albums.get(to)?.title : name.value}”.`)
    })
  } }, h('h2', {}, `Put ${count(ids.length)} in an album`), can.length ? h('label', {}, 'Album', h('select', { name: 'to', onchange: e => { field.hidden = !!e.target.value } }, can.map(a => h('option', { value: a.id }, a.title)), h('option', { value: '' }, 'A new album…'))) : '', field,
    h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Put in'))))
}
function allWho(own, but) {
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    let who
    try { who = whoOf(new FormData(e.target)) } catch (x) { e.preventDefault(); return toast(x.message) }
    each(own, v => api('PATCH', `/api/videos/${v.id}`, who), () => { pick(false); toast('Saved.') })
  } }, h('h2', {}, `Who can watch ${count(own.length)}`), whoChoice({ id: 'several', only: [], private: false }), but ? h('p', { class: 'quiet' }, but.trim()) : '', h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Save'))))
}

// ---- on this day, in earlier years
export function onThisDay() {
  const now = new Date(), when = v => new Date(v.recorded || v.added)
  return [...videos.values()].filter(v => shows(v) && !v.hidden).map(v => ({ v, d: when(v) })).filter(({ d }) => d.getMonth() === now.getMonth() && d.getDate() === now.getDate() && d.getFullYear() < now.getFullYear())
    .sort((a, b) => b.d - a.d).map(({ v, d }) => { const n = now.getFullYear() - d.getFullYear(); return { v, text: n === 1 ? 'A year ago' : `${n} years ago` } })
}

// ---- storage
export async function storagePage(view) {
  document.title = 'Storage · Reelhouse'
  if (!view.querySelector('.storage')) view.replaceChildren(h('p', { class: 'quiet' }, 'Adding up…'))
  const x = await attempt(() => api('GET', '/api/space'))
  if (!x || location.hash !== '#/storage') return
  const rows = x.videos.map(s => ({ ...s, v: videos.get(s.id), all: s.plays + s.source + s.streams + s.original + s.rest })).filter(r => r.v).sort((a, b) => b.all - a.all)
  const sum = (list, f) => list.reduce((n, r) => n + f(r), 0), all = sum(rows, r => r.all)
  const spare = rows.filter(r => r.source && r.v.status === 'ready' && r.v.result && !r.v.trimmed && !r.v.deleted), bin = rows.filter(r => r.v.deleted)
  const people = new Map()
  for (const r of rows) { const p = people.get(r.v.owner) || { name: r.v.ownerName, n: 0, all: 0 }; p.n++; p.all += r.all; people.set(r.v.owner, p) }
  const kinds = [['Videos as they play', sum(rows, r => r.plays), 'a'], ['Other qualities, for streaming', sum(rows, r => r.streams), 'b'], ['Original quality, next to the converted one', sum(rows, r => r.original), 'g'], ['Uploaded files that were kept', sum(rows, r => r.source), 'c'],
    ['Pictures, subtitles and the rest', sum(rows, r => r.rest) + (x.models || 0), 'd'], ['Unfinished uploads', x.uploads || 0, 'e'], ['Waiting in the import folder', x.import || 0, 'f']].filter(k => k[1])
  const table = (heads, body) => h('div', { class: 'tablebox' }, h('table', {}, h('thead', {}, h('tr', {}, heads.map(t => h('th', { scope: 'col' }, t)))), h('tbody', {}, body)))
  const whole = sum(kinds, k => k[1]) || 1
  const strip = h('div', { class: 'strip', 'aria-hidden': 'true' }, kinds.map(([, n, c]) => { const e = h('i', { class: c }); e.style.flexGrow = n / whole; return e }))
  const dropAll = () => confirmThen(`Delete ${plural(spare.length, 'uploaded file', 'uploaded files')}?`, `This frees ${size(sum(spare, r => r.source))}. The converted videos stay and still play, but they can’t be converted again from the original. This can’t be undone. Trimmed videos are left out: their uploaded file is the whole video.`, 'Delete the uploaded files',
    () => each(spare.map(r => r.v), v => api('DELETE', `/api/videos/${v.id}/source`), () => { toast('Deleted.'); storagePage(view) }))
  const copied = rows.filter(r => r.streams || making(r.v)), freed = sum(copied, r => r.streams)
  const dropCopies = () => confirmThen(`Delete the smaller copies of ${plural(copied.length, 'video', 'videos')}?`, `This ${freed ? `frees ${size(freed)}, and ` : ''}stops any being made. The videos still play, in one size for every connection. The copies can be made again on each video’s page.`, 'Delete the smaller copies',
    () => each(copied.map(r => r.v), v => api('DELETE', `/api/videos/${v.id}/streams`), () => { toast('Deleted.'); storagePage(view) }))
  const setOne = async e => { const box = e.target, was = !box.checked; box.disabled = true; const ok = await attempt(async () => { await api('PUT', '/api/sizes', { one: !box.checked }); return true }); box.disabled = false; if (ok) { toast('Saved.'); load() } else box.checked = was }
  view.replaceChildren(h('div', { class: 'storage' }, h('h1', {}, 'Storage'),
    h('p', { class: 'quiet' }, `${me.admin ? 'Reelhouse uses' : 'Your videos use'} ${size(whole === 1 ? 0 : whole)}. ${size(x.free)} of the drive’s ${size(x.total)} is free. Uploads stop when less than ${size(x.kept)} is.`), strip,
    h('section', { class: 'panel' }, h('h2', {}, 'By kind'), table(['Kind', 'Size'], kinds.map(([t, n, c]) => h('tr', {}, h('th', { scope: 'row' }, h('i', { class: 'dot ' + c }), t), h('td', {}, size(n))))),
      h('div', { class: 'buttons' }, spare.length ? h('button', { class: 'bad', onclick: dropAll }, `Delete the uploaded files (frees ${size(sum(spare, r => r.source))})…`) : '', bin.length ? h('a', { class: 'button', href: '#/trash' }, `The trash holds ${size(sum(bin, r => r.all))}`) : '')),
    me.admin || copied.length ? h('section', { class: 'panel' }, h('h2', {}, 'Smaller copies'), h('p', { class: 'quiet' }, 'Copies in smaller sizes let the player change when a connection is slow. They take room and time to make.'),
      me.admin ? h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: !one, onchange: setOne }), h('span', {}, 'Make them for new videos', h('br'), h('span', { class: 'hint' }, 'Whoever adds a video can choose otherwise.'))) : '',
      copied.length ? h('div', { class: 'buttons' }, h('button', { class: 'bad', onclick: dropCopies }, `Delete the ones there are${freed ? ` (frees ${size(freed)})` : ''}…`)) : '') : '',
    me.admin && people.size > 1 ? h('section', { class: 'panel' }, h('h2', {}, 'By person'), table(['Person', 'Videos', 'Size'], [...people.values()].sort((a, b) => b.all - a.all).map(p => h('tr', {}, h('th', { scope: 'row' }, p.name), h('td', {}, String(p.n)), h('td', {}, size(p.all)))))) : '',
    rows.length ? h('section', { class: 'panel' }, h('h2', {}, 'By video, the largest first'), table(['Video', 'Plays', 'Original quality', 'Other qualities', 'Uploaded file', 'Together'], rows.map(r => h('tr', {}, h('th', { scope: 'row' }, h('a', { href: link(r.v) }, r.v.title), h('br'), h('span', { class: 'hint' }, [me.admin ? r.v.ownerName : '', r.v.deleted ? 'in the trash' : r.v.trimmed && r.source ? 'trimmed: the uploaded file is the whole video' : ''].filter(Boolean).join(' · '))),
      ...[r.plays, r.original, r.streams, r.source].map(n => h('td', {}, n ? size(n) : '–')), h('td', {}, h('b', {}, size(r.all))))))) : h('p', { class: 'quiet' }, 'No videos yet.'), me.admin ? troublePanel() : ''))
}

// ---- downloads
export function download(v) {
  const qs = v.streams?.status === 'ready' ? v.streams.qualities : [], base = `/media/${v.id}/`
  const get = async (path, wait) => {
    if (wait) toast('Getting the file ready…')
    const r = await fetch(path, { method: 'HEAD' }).catch(() => null)
    if (!r?.ok) return toast('That file couldn’t be made. Try the full quality.')
    location.href = path
    close()
  }
  if (qs.length < 2) return get(base + 'video.mp4?download')
  const line = (name, note, bytes, path, wait) => h('button', { class: 'choice', onclick: () => get(path, wait) }, h('b', {}, name), h('span', { class: 'hint' }, `${note}${size(bytes)}`))
  dialog(h('h2', {}, `Download “${v.title}”`), h('div', { class: 'chosen' }, line(`${qualityName(v.result)}, full quality`, '', v.result.size, base + 'video.mp4?download'),
    qs.slice(1).map((q, i) => line(qualityName(q), i === qs.length - 2 ? 'Easiest to send in a message · ' : '', q.size, `${base}small/${i + 1}.mp4`, true))), h('div', { class: 'buttons' }, cancel('Close')))
}

// ---- the same file twice
const prints = new WeakMap()
export const print = f => { if (!prints.has(f)) prints.set(f, fingerprint(f).catch(() => '')); return prints.get(f) } // a file that can't be read says so when it's sent
async function fingerprint(f) {
  if (!crypto.subtle) return '' // only on https
  const part = 1 << 20, b = await new Blob([`${f.size}\n`, f.slice(0, part), f.slice(Math.max(0, f.size - part))]).arrayBuffer()
  return [...new Uint8Array(await crypto.subtle.digest('SHA-256', b))].map(x => x.toString(16).padStart(2, '0')).join('')
}
export async function twins(files) {
  try {
    const list = []
    for (const f of files) list.push({ name: f.name, size: f.size, print: await print(f) })
    const ids = await api('POST', '/api/known', { files: list })
    return list.map((x, i) => ({ v: videos.get(ids[i]), copy: x.print ? files[list.findIndex(y => y.print === x.print)] : files[i] }))
  } catch { return [] }
}

// ---- chapters
export function chaptersPanel(v, player) {
  if (v.deleted || !v.result || !v.chapters?.length && !mine(v)) return ''
  const list = v.chapters || [], save = l => api('PUT', `/api/videos/${v.id}/chapters`, { chapters: l })
  const ask = (i, at) => { const c = list[i] || { title: '', at }; dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target), next = { title: d.get('title'), at: d.has('here') ? at : c.at }
    attempt(async () => { await save(i === undefined ? [...list, next] : list.map((x, n) => n === i ? next : x)); close() })
  } }, h('h2', {}, i === undefined ? `Chapter at ${clock(at)}` : 'Edit chapter'), h('label', {}, 'Name', h('input', { type: 'text', name: 'title', value: c.title, maxlength: '100', required: true })),
    i === undefined ? '' : h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'here' }), `Let it start at ${clock(at)}, where the video is now`),
    h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Save')))) }
  return [h('h2', {}, 'Chapters'), list.length ? h('ol', { class: 'chapters' }, list.map((c, i) => h('li', {}, h('button', { class: 'link go', onclick: () => { player.video.currentTime = c.at; player.begin() } }, h('span', { class: 'at' }, clock(c.at)), ' ', c.title),
    mine(v) ? h('span', { class: 'row' }, h('button', { class: 'small', 'aria-label': `Edit “${c.title}”`, onclick: () => ask(i, player.video.currentTime) }, 'Edit'), h('button', { class: 'small', 'aria-label': `Remove “${c.title}”`, onclick: () => attempt(() => save(list.filter((_, n) => n !== i))) }, 'Remove')) : '')))
    : h('p', { class: 'quiet' }, 'Name moments in the video, to jump to them.'), mine(v) ? h('div', { class: 'buttons' }, h('button', { onclick: () => { player.video.pause(); ask(undefined, player.video.currentTime) } }, 'Add one at this moment')) : '']
}

// ---- reading along: everything that's said, to search in and jump to
const seconds = t => t.split(':').reduce((n, x) => n * 60 + Number(x), 0)
export async function readAlong(box, v, player) {
  const version = v.subs?.status === 'ready' && !v.deleted && v.result ? `${v.id} ${v.subs.version}` : ''
  if (box.dataset.of === version) return
  box.dataset.of = version
  box.hidden = true
  box.replaceChildren()
  box.stop?.abort()
  if (!version) return
  const text = await fetch(`/media/${v.id}/subtitles.vtt?v=${v.subs.version}`).then(r => r.ok ? r.text() : '').catch(() => '')
  if (box.dataset.of !== version) return
  const plain = new DOMParser(), cues = text.split(/\n\n+/).map(b => b.match(/^([\d:.]+) --> ([\d:.]+)[^\n]*\n([\s\S]+)/)).filter(Boolean)
    .map(m => ({ from: seconds(m[1]), to: seconds(m[2]), text: plain.parseFromString(m[3], 'text/html').body.textContent.replace(/\s+/g, ' ').trim() }))
  if (!cues.length) return
  const lines = cues.map(c => h('li', {}, h('button', { class: 'link go', onclick: () => { player.video.currentTime = c.from; player.begin() } }, h('span', { class: 'at' }, clock(c.from)), ' ', c.text)))
  const list = h('ol', { class: 'chapters read' }, lines), none = h('p', { class: 'quiet', hidden: true }, 'Nobody says that.')
  const find = h('input', { type: 'search', placeholder: 'Find in what’s said', 'aria-label': 'Find in what’s said', oninput: () => {
    const words = find.value.toLowerCase().split(/\s+/).filter(Boolean)
    let n = 0
    cues.forEach((c, i) => { const on = words.every(w => c.text.toLowerCase().includes(w)); lines[i].hidden = !on; n += on })
    none.hidden = n > 0
  } })
  const more = h('details', {}, h('summary', {}, 'What’s said'), find, none, list)
  box.stop = new AbortController()
  let now = -1
  player.video.addEventListener('timeupdate', () => {
    if (!more.open) return
    const t = player.video.currentTime + 0.05, i = cues.findLastIndex(c => c.from <= t)
    if (i === now) return
    lines[now]?.classList.remove('now')
    now = i
    if (i < 0) return
    lines[i].classList.add('now')
    if (!find.value && !list.matches(':hover, :focus-within')) list.scrollTop = lines[i].offsetTop - list.offsetTop - list.clientHeight / 3
  }, { signal: box.stop.signal })
  box.replaceChildren(more)
  box.hidden = false
}

// ---- highlights
const film = { get list() { try { return JSON.parse(localStorage.film || '[]') } catch { return [] } }, set list(l) { localStorage.film = JSON.stringify(l) } }
export function addClip(v, from, to) {
  film.list = [...film.list, { video: v.id, from: Math.round(from * 10) / 10, to: Math.round(to * 10) / 10 }]
  toast(`Added to your highlights (${plural(film.list.length, 'clip', 'clips')}).`, 'Open', () => { location.hash = '#/highlights' })
}
let filmTitle = ''
export function highlightsPage(view) {
  document.title = 'Highlights · Reelhouse'
  const list = film.list.filter(c => shows(videos.get(c.video))), set = l => { film.list = l; highlightsPage(view) }
  const total = list.reduce((n, c) => n + c.to - c.from, 0)
  if (!list.length) return view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'Highlights'), h('p', { class: 'quiet' }, 'Join the best moments of several videos into one. Open a video and press Clip to choose the first part.'), h('p', {}, h('a', { href: '#/' }, 'Go to the videos'))))
  const closed = list.some(c => { const v = videos.get(c.video); return v.only?.length || v.private })
  const time = (c, i, k) => h('label', {}, k === 'from' ? 'From' : 'To', h('input', { type: 'number', min: '0', max: String(videos.get(c.video).result.duration), step: '0.1', value: String(c[k]), 'aria-label': `${k === 'from' ? 'Start' : 'End'} in seconds`, onchange: e => {
    const n = Math.min(videos.get(c.video).result.duration, Math.max(0, Number(e.target.value) || 0)), next = { ...c, [k]: n }
    if (next.to - next.from < 0.5) { e.target.value = c[k]; return toast('A clip needs at least half a second.') }
    set(list.map((x, j) => j === i ? next : x))
  } }), h('span', { class: 'hint' }, clock(c[k])))
  const move = (i, by) => { const l = [...list]; [l[i], l[i + by]] = [l[i + by], l[i]]; set(l) }
  view.replaceChildren(h('div', { class: 'storage' }, h('h1', {}, 'Highlights'), h('p', { class: 'quiet' }, `${plural(list.length, 'clip', 'clips')}, ${clock(total)} together. The videos they come from stay as they are.`),
    h('ol', { class: 'clips' }, list.map((c, i) => { const v = videos.get(c.video); return h('li', { class: 'panel' }, shot(v, link(v, null, c.from)), h('div', {}, h('h2', {}, h('a', { href: link(v, null, c.from) }, v.title)), h('div', { class: 'times' }, time(c, i, 'from'), time(c, i, 'to')),
      h('div', { class: 'buttons' }, h('button', { class: 'small', disabled: !i, 'aria-label': 'Move it up', onclick: () => move(i, -1) }, '↑'), h('button', { class: 'small', disabled: i === list.length - 1, 'aria-label': 'Move it down', onclick: () => move(i, 1) }, '↓'), h('button', { class: 'small', 'aria-label': `Take out the clip of “${v.title}”`, onclick: () => set(list.filter((_, n) => n !== i)) }, 'Take out')))) })),
    h('form', { class: 'panel make', onsubmit: e => {
      e.preventDefault()
      const d = new FormData(e.target)
      attempt(async () => { const v = await api('POST', '/api/highlights', { title: d.get('title'), clips: list, ...whoOf(d) }); film.list = []; filmTitle = ''; videos.set(v.id, v); location.hash = '#/v/' + v.id })
    } }, h('h2', {}, 'Make the video'), h('label', {}, 'Title', h('input', { type: 'text', name: 'title', maxlength: '200', required: true, value: filmTitle, oninput: e => { filmTitle = e.target.value } })), whoChoice(),
      closed ? h('p', { class: 'error' }, 'Careful: a clip is from a video that not everyone may watch. Whoever can watch these highlights sees that part.') : '', h('div', { class: 'buttons' }, h('button', { type: 'button', class: 'bad', onclick: () => confirmThen('Take out all clips?', 'The videos themselves stay.', 'Take them out', () => set([])) }, 'Start over'), h('button', { class: 'main' }, 'Make it')))))
}

// ---- news and notifications
export let news = [], quiet = []
export function setNews(n, q) { news = n || []; quiet = q || []; badge() }
export function addNews(n) { news = [n, ...news].slice(0, 40); badge() }
export function newsSeen() { news = news.map(n => ({ ...n, seen: true })); badge() }
export function badge() {
  const n = news.filter(x => !x.seen).length, b = document.getElementById('bell')
  b.querySelector('b').textContent = n || ''
  b.querySelector('b').hidden = !n
  b.setAttribute('aria-label', n ? `News, ${n} new` : 'News')
}
const canPush = () => 'serviceWorker' in navigator && 'PushManager' in window && 'Notification' in window && !!pushKey
const worker = async () => await navigator.serviceWorker.getRegistration() && navigator.serviceWorker.ready
const device = s => { const j = s.toJSON(); return { endpoint: j.endpoint, p256dh: j.keys.p256dh, auth: j.keys.auth } }

export async function showNews() {
  const list = news
  if (list.some(n => !n.seen)) api('POST', '/api/news/seen').catch(() => {})
  const here = h('p', { class: 'quiet' }, '…'), names = { new: 'New videos', comment: 'Comments on my videos, and after mine', ready: 'My videos are ready, or didn’t convert', together: 'Someone starts watching together', live: 'Someone goes live' }
  dialog(h('h2', {}, 'News'), list.length ? h('ul', { class: 'comments news' }, list.map(n => h('li', { class: n.seen ? '' : 'fresh' }, h('a', { href: n.link, onclick: close }, n.text), h('span', { class: 'quiet' }, ' ' + ago(n.when))))) : h('p', { class: 'quiet' }, 'Nothing new yet.'),
    h('details', {}, h('summary', {}, 'Notifications'), h('div', { class: 'inner' }, here, h('fieldset', { class: 'people' }, h('legend', {}, 'What I want to hear about'),
      Object.entries(names).map(([k, t]) => h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: !quiet.includes(k), onchange: e => attempt(async () => { const q = e.target.checked ? quiet.filter(x => x !== k) : [...quiet, k]; await api('PUT', '/api/news/quiet', { quiet: q }); quiet = q }) }), t))))),
    h('div', { class: 'buttons' }, h('button', { class: 'main', onclick: close }, 'Close')))
  const say = async () => {
    if (!canPush()) return here.replaceChildren(/iPhone|iPad/.test(navigator.userAgent) ? 'On an iPhone or iPad, first add Reelhouse to the home screen (Share, then Add to Home Screen) and open it from there.' : 'This browser can’t show notifications for Reelhouse. It needs an https address.')
    const reg = await worker(), sub = await reg?.pushManager.getSubscription()
    here.replaceChildren(sub ? 'Notifications are on for this device. ' : 'Get them on this device too, also when Reelhouse is closed. They travel through your browser’s maker, encrypted. ',
      h('button', { onclick: () => attempt(sub ? async () => { await api('DELETE', '/api/news/device', device(sub)); await sub.unsubscribe(); say() } : turnOn) }, sub ? 'Turn them off here' : 'Turn them on here'))
  }
  const turnOn = async () => {
    if (await Notification.requestPermission() !== 'granted') throw new Error('Your browser doesn’t allow notifications for this site. You can change that in its settings.')
    const reg = await worker()
    if (!reg) throw new Error('This browser didn’t start Reelhouse’s helper. Load the page again.')
    let sub
    try { sub = await reg.pushManager.subscribe({ userVisibleOnly: true, applicationServerKey: pushKey }) } catch { throw new Error('The browser’s notification service can’t be reached.') }
    try { await api('POST', '/api/news/device', device(sub)) } catch (e) { await sub.unsubscribe(); throw e }
    say()
  }
  say().catch(e => here.replaceChildren(e.message))
}

// ---- videos sent from a phone's share menu
export async function takeShared() {
  if (!('caches' in window)) return []
  const box = await caches.open('shared'), files = []
  for (const k of await box.keys()) {
    const r = await box.match(k)
    files.push(new File([await r.blob()], decodeURIComponent(r.headers.get('X-Name') || 'video.mp4'), { type: r.headers.get('Content-Type') || '', lastModified: Number(r.headers.get('X-Modified')) || Date.now() }))
    await box.delete(k)
  }
  return files
}

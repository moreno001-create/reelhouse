// Live: sending a camera or the screen, and watching someone who does.
import { h, clock, playable } from './player.js'
import { api, attempt, toast, me, obs, lives, whoChoice, whoOf, confirmThen } from './app.js'

const canFilm = () => !!(navigator.mediaDevices?.getUserMedia && window.MediaRecorder), canScreen = () => !!navigator.mediaDevices?.getDisplayMedia
// What this browser can record, the easiest for it first.
const kind = () => ['video/webm;codecs=h264,opus', 'video/webm;codecs=vp8,opus', 'video/webm', 'video/mp4'].find(t => MediaRecorder.isTypeSupported(t)) || ''

let air = null // the stream this page sends: it goes on while other pages are looked at

const badge = document.getElementById('onair')
function tellBadge() { badge.hidden = !air; if (air) badge.textContent = air.ending ? 'Ending…' : `Live ${clock((Date.now() - air.began) / 1000)}` }
setInterval(() => { tellBadge(); air?.tell?.() }, 1000)

// ---- sending
let got = null // what's shown before it starts: { stream, tracks, close }

async function open(what, sound, front) {
  const picture = { width: { ideal: 1920 }, height: { ideal: 1080 }, frameRate: { ideal: 30 } }, voice = { echoCancellation: true, noiseSuppression: true }
  if (what === 'camera') {
    const stream = await navigator.mediaDevices.getUserMedia({ video: { ...picture, facingMode: front ? 'user' : 'environment' }, audio: sound ? voice : false })
    return { stream, close: () => stream.getTracks().forEach(t => t.stop()) }
  }
  const screen = await navigator.mediaDevices.getDisplayMedia({ video: { frameRate: { ideal: 30 } }, audio: true })
  let mic, mix
  try { mic = sound ? await navigator.mediaDevices.getUserMedia({ audio: voice }) : null } catch { toast('The microphone can’t be used, so only the screen is sent.') }
  let audio = [...screen.getAudioTracks(), ...(mic?.getAudioTracks() || [])]
  if (audio.length > 1) { // the computer's sound and the voice in one
    mix = new AudioContext()
    const out = mix.createMediaStreamDestination()
    for (const t of audio) mix.createMediaStreamSource(new MediaStream([t])).connect(out)
    audio = out.stream.getAudioTracks()
  }
  return { stream: new MediaStream([...screen.getVideoTracks(), ...audio]), close: () => { for (const s of [screen, mic]) s?.getTracks().forEach(t => t.stop()); mix?.close() } }
}

const why = e => e.name === 'NotAllowedError' ? 'The browser wasn’t allowed to use it. Allow the camera and microphone for this site, then try again.' : e.name === 'NotFoundError' ? 'No camera or microphone was found.' : e.name === 'NotReadableError' ? 'Another app is using the camera.' : e.message

export function dropPreview() { if (got && !air) { got.close(); got = null } }

export function goLivePage(view) {
  document.title = 'Go live · Reelhouse'
  if (air) return onAirPage(view)
  if (view.querySelector('.golive')) return // someone may be filling it in
  if (!canFilm()) return obs ? obsPage(view) : view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'This browser can’t go live here'), h('p', { class: 'quiet' }, window.isSecureContext ? 'Try a recent Chrome, Edge, Firefox or Safari.' : 'It only works on an https address.')))
  const video = h('video', { muted: true, autoplay: true, playsinline: true, 'aria-label': 'What will be sent' }), error = h('p', { class: 'error', role: 'alert' }), start = h('button', { class: 'main', disabled: true }, 'Go live')
  let front = true, turn = 0
  const what = h('select', { name: 'what', onchange: () => look() }, h('option', { value: '' }, 'Choose…'), h('option', { value: 'camera' }, 'Camera'), canScreen() ? h('option', { value: 'screen' }, 'This screen, or a window') : '', obs ? h('option', { value: 'obs' }, 'OBS, or another streaming program') : '')
  const sound = h('input', { type: 'checkbox', checked: true, onchange: () => what.value && look() }), flip = h('button', { type: 'button', hidden: true, onclick: () => { front = !front; look() } }, 'Other camera')
  async function look() {
    const mine = ++turn
    dropPreview(); error.textContent = ''; start.disabled = true; video.srcObject = null
    flip.hidden = what.value !== 'camera' || !matchMedia('(pointer: coarse)').matches
    if (what.value === 'obs') return obsPage(view)
    if (!what.value) return
    try {
      const x = await open(what.value, sound.checked, front)
      if (mine !== turn || !view.contains(video)) return x.close()
      got = x; video.srcObject = x.stream; start.disabled = false
      x.stream.getVideoTracks()[0].addEventListener('ended', () => { if (got === x && !air) { dropPreview(); video.srcObject = null; start.disabled = true; what.value = '' } })
    } catch (e) { error.textContent = why(e); what.value = '' }
  }
  view.replaceChildren(h('div', { class: 'storage golive' }, h('h1', {}, 'Go live'), h('p', { class: 'quiet' }, 'Others see it about ten seconds later. Keep this page open: closing it ends the stream.'), h('div', { class: 'screen' }, video),
    h('form', { class: 'panel', onsubmit: async e => {
      e.preventDefault()
      const d = new FormData(e.target)
      start.disabled = true; error.textContent = ''
      try { await begin(got, { title: d.get('title'), record: d.has('record'), ...whoOf(d) }); view.replaceChildren(); goLivePage(view) } catch (x) { error.textContent = x.message; start.disabled = !got }
    } }, h('label', {}, 'Show', what), flip, h('label', { class: 'check' }, sound, 'With my microphone'),
      h('label', {}, 'Title', h('input', { type: 'text', name: 'title', maxlength: '200', placeholder: `${me.shown || me.name} live` })), whoChoice(),
      h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'record', checked: true }), h('span', {}, 'Record it', h('br'), h('span', { class: 'hint' }, 'When it ends, the recording becomes a video here, for the same people.'))),
      error, h('div', { class: 'buttons' }, start))))
}

// ---- OBS sends by itself: here is where to, and how it's shown
async function obsPage(view) {
  let o
  try { o = await api('GET', '/api/obs') } catch (e) { return toast(e.message) }
  if (location.hash !== '#/golive') return
  const error = h('p', { class: 'error', role: 'alert' }), keys = h('div', { class: 'field' })
  const copy = (name, text) => h('div', { class: 'copyline' }, h('label', {}, name, h('input', { type: 'text', readonly: true, value: text, onfocus: e => e.target.select() })), h('button', { type: 'button', onclick: async () => { try { await navigator.clipboard.writeText(text); toast('Copied.') } catch { toast('It couldn’t be copied.') } } }, 'Copy'))
  const form = h('form', { class: 'panel', onsubmit: e => { e.preventDefault(); save(false) } })
  async function save(fresh) {
    error.textContent = ''
    try {
      const d = new FormData(form), r = await api('PUT', '/api/obs', { title: d.get('title'), record: d.has('record'), ...whoOf(d), new: fresh })
      o.set = true; toast('Saved.'); if (r.key) show(r.key)
    } catch (x) { error.textContent = x.message }
  }
  const show = key => keys.replaceChildren(key ? copy('Stream key', key) : '', h('p', { class: 'hint' }, key ? 'It’s shown only now. Whoever has it can stream in your name.' : o.set ? 'You have a stream key. It was shown when it was made.' : 'Press Save to get your stream key.'),
    o.set ? h('div', { class: 'buttons' }, h('button', { type: 'button', onclick: () => confirmThen('Make a new key?', 'The one in OBS now stops working.', 'New key', () => save(true)) }, 'New key'),
      h('button', { type: 'button', onclick: () => confirmThen('Take the key away?', 'OBS can’t stream here any more until you make another.', 'Take it away', () => attempt(async () => { await api('DELETE', '/api/obs'); o.set = false; show() })) }, 'Take the key away')) : '')
  form.append(h('label', {}, 'Title', h('input', { type: 'text', name: 'title', maxlength: '200', value: o.title || '', placeholder: `${me.shown || me.name} live` })), whoChoice(o),
    h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'record', checked: o.record }), h('span', {}, 'Record it', h('br'), h('span', { class: 'hint' }, 'When it ends, the recording becomes a video here, for the same people.'))), error, h('div', { class: 'buttons' }, h('button', { class: 'main' }, 'Save')))
  show()
  view.replaceChildren(h('div', { class: 'storage golive' }, h('h1', {}, 'Go live with OBS'), h('p', { class: 'quiet' }, 'Up to 4K. It starts here when you press Start Streaming in OBS, and ends when you stop there. Others see it about ten seconds later.'), form,
    h('section', { class: 'panel' }, h('h2', {}, 'In OBS'), h('ol', { class: 'steps' },
      h('li', {}, 'Settings, Stream: choose the service “Custom…”, and fill in:', copy('Server', o.address), keys),
      h('li', {}, 'Settings, Output: set Output Mode to Advanced. Choose an H.264 encoder and set Keyframe Interval to 2 s. For 4K, a bitrate of 25,000 to 40,000 Kbps; for 1080p, 6,000 to 10,000.'),
      h('li', {}, 'Settings, Video: the Output Resolution is what others get, such as 3840×2160.')),
      h('p', { class: 'hint' }, 'OBS must be on the same home network as the server. H.264 is passed on as it is; above 1080p a 1080p copy is made next to it, for phones and slow connections. HEVC and AV1 are passed on too, for the devices that play them; the others get H.264 in 1080p.')),
    h('div', { class: 'buttons' }, h('button', { onclick: () => { view.replaceChildren(); goLivePage(view) } }, canFilm() ? 'Use the camera or screen instead' : 'Back'))))
}

async function begin(source, o) {
  if (!source) throw new Error('Choose what to show first.')
  const t = source.stream.getVideoTracks()[0], s = t.getSettings(), type = kind()
  const { id } = await api('POST', '/api/live', { ...o, width: Math.round(s.width || 1280), height: Math.round(s.height || 720) })
  const x = air = { id, ...o, source, began: Date.now(), list: [], next: 0, watching: 0, slow: false }
  try {
    x.recorder = new MediaRecorder(source.stream, { ...(type ? { mimeType: type } : {}), videoBitsPerSecond: 5_000_000, audioBitsPerSecond: 128_000 })
    x.recorder.ondataavailable = e => { if (e.data.size) { x.list.push(e.data); send(x) } }
    x.recorder.onstop = () => { x.stopped = true; send(x) }
    x.recorder.onerror = () => finish('The browser stopped recording, so the stream ended.')
    t.addEventListener('ended', () => finish())
    x.recorder.start(1000)
  } catch (e) { air = null; source.close(); got = null; api('DELETE', `/api/live/${id}`).catch(() => {}); throw e }
  awake(x); tellBadge()
}

// awake keeps a phone's screen on: it would stop the camera.
async function awake(x) { try { x.lock = await navigator.wakeLock?.request('screen') } catch { /* it isn't allowed */ } }
document.addEventListener('visibilitychange', () => { if (air && !document.hidden) awake(air) })

// send sends the pieces one after another, each until it's in.
async function send(x) {
  if (x.busy) return
  x.busy = true
  let tries = 0
  while (x.list.length && air === x) {
    let r, b
    try {
      r = await fetch(`/api/live/${x.id}/${x.next}`, { method: 'PUT', headers: { 'X-Reelhouse': '1' }, body: x.list[0], redirect: 'manual' })
      b = await r.json().catch(() => ({}))
    } catch { r = null }
    if (r?.ok) { x.list.shift(); x.next = b.next; x.watching = b.watching; x.trouble = b.trouble; x.slow = false; tries = 0; continue }
    if (r && r.status < 500 && r.status !== 0 && r.status !== 429) { over(x, r.status === 404 ? 'The stream was ended.' : b?.error || 'The stream was ended.'); return }
    x.slow = true
    if (x.stopped && ++tries > 20) { over(x, 'The connection didn’t come back. What was sent until then is kept if it was recorded.'); return }
    await new Promise(done => setTimeout(done, 1000))
  }
  x.busy = false
  if (x.stopped && !x.list.length && air === x) {
    await api('DELETE', `/api/live/${x.id}`).catch(() => {})
    over(x, x.word || (x.record ? 'The stream ended. The recording is being made into a video.' : 'The stream ended.'))
  }
}

function over(x, text) {
  if (air !== x) return
  air = null
  if (x.recorder.state !== 'inactive') x.recorder.stop()
  x.source.close(); got = null
  x.lock?.release().catch(() => {})
  tellBadge(); toast(text)
  if (location.hash === '#/golive') location.hash = '#/'
}

function finish(word) {
  const x = air
  if (!x || x.ending) return
  x.ending = true; x.word = word
  if (x.recorder.state !== 'inactive') x.recorder.stop(); else { x.stopped = true; send(x) }
  tellBadge(); x.tell?.()
}

function onAirPage(view) {
  const x = air
  if (view.querySelector('.airing')) return
  const video = h('video', { muted: true, autoplay: true, playsinline: true, 'aria-label': 'What is being sent' }), state = h('p', { class: 'quiet', role: 'status' }), stop = h('button', { class: 'bad' }, 'End the stream')
  stop.onclick = () => confirmThen('End the stream?', x.record ? 'The recording becomes a video.' : 'It isn’t being recorded.', 'End it', () => finish())
  video.srcObject = x.source.stream
  x.tell = () => {
    stop.disabled = !!x.ending
    state.textContent = [x.ending ? 'Sending the last bit…' : `Live for ${clock((Date.now() - x.began) / 1000)}`, x.watching === 1 ? '1 person watching' : `${x.watching} people watching`, x.record ? 'recording' : 'not recording', x.trouble || '', x.slow || x.list.length > 5 ? `the connection is slow: ${x.list.length} seconds still to send` : ''].filter(Boolean).join(' · ')
  }
  x.tell()
  view.replaceChildren(h('div', { class: 'storage airing' }, h('h1', {}, x.title || 'You’re live'), h('div', { class: 'screen' }, video), state, h('p', { class: 'quiet' }, 'You can look at other pages here meanwhile. Closing or reloading this one ends the stream.'),
    h('div', { class: 'buttons' }, stop, h('button', { onclick: async () => { try { await navigator.clipboard.writeText(`${location.origin}/#/live/${x.id}`); toast('Link copied.') } catch { toast('It couldn’t be copied.') } } }, 'Copy link'))))
}
addEventListener('beforeunload', e => { if (air) e.preventDefault() })

// ---- watching
let seen = null
export const watchingLive = id => seen?.id === id
export function leaveLive() { seen?.hls?.destroy(); seen = null }

export async function livePage(view, id) {
  const x = lives.get(id)
  if (seen?.id === id && view.contains(seen.box)) {
    if (x) seen.tell(x); else { seen.head.textContent = 'This stream has ended. If it was recorded, it’s among the videos soon.'; seen.end.hidden = true }
    return
  }
  leaveLive()
  document.title = `${x?.title || 'Live'} · Reelhouse`
  if (!x) return view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'This stream has ended'), h('p', { class: 'quiet' }, 'If it was recorded, it’s among the videos soon.'), h('a', { href: '#/' }, 'Back to all videos')))
  if (!x.ready) return view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, x.title), h('p', { class: 'quiet' }, 'It’s starting…')))
  const video = h('video', { controls: true, autoplay: true, playsinline: true }), head = h('p', { class: 'quiet' }), size = h('select', { 'aria-label': 'Quality', hidden: true })
  const tell = x => { head.textContent = [x.ownerName, `live since ${new Date(x.began).toLocaleTimeString([], { timeStyle: 'short' })}`, x.height ? `${x.width} × ${x.height}` : '', x.watching !== undefined ? x.watching === 1 ? '1 person watching' : `${x.watching} people watching` : '', x.obs && x.owner === me.name ? 'stop it in OBS' : '', x.trouble].filter(Boolean).join(' · ') }
  tell(x)
  const now = h('button', { onclick: () => { const r = video.seekable; if (r.length) video.currentTime = Math.max(0, w.hls?.liveSyncPosition || r.end(r.length - 1) - 4); video.play().catch(() => {}) } }, 'Go to now')
  const end = h('button', { class: 'bad', hidden: !(me.admin && x.owner !== me.name), onclick: () => confirmThen('End this stream?', `${x.ownerName} is sending it. ${x.record ? 'What was recorded is kept.' : ''}`, 'End it', () => attempt(() => api('DELETE', `/api/live/${id}`))) }, 'End the stream')
  const w = seen = { id, head, end, tell, box: h('div', { class: 'storage' }, h('div', { class: 'screen' }, video), h('h1', {}, h('span', { class: 'livemark' }, 'Live'), ' ', x.title), head, h('div', { class: 'buttons' }, now, size, end)) }
  view.replaceChildren(w.box)
  const src = `/live/${id}/index.m3u8`, begin = () => video.play().catch(() => { video.muted = true; video.play().catch(() => {}) }) // without a click, only silently
  if (!window.MediaSource && !window.ManagedMediaSource) { video.src = src; return begin() }
  const Hls = (await import('./hls/hls.js')).default
  if (seen !== w) return
  if (!Hls.isSupported()) { video.src = src; return begin() }
  const hls = w.hls = new Hls({ enableWorker: false, liveSyncDurationCount: 3, liveMaxLatencyDurationCount: 10, backBufferLength: x.height > 1200 ? 20 : 60, maxBufferSize: 200e6, capLevelToPlayerSize: true })
  let mended = 0
  let waits = 0, first = -1
  hls.on(Hls.Events.MANIFEST_PARSED, async () => {
    // HEVC or AV1 from OBS: hls.js stays with H.264 by itself, and once it's on the other it doesn't go down from it.
    first = hls.levels.findIndex(l => !/^avc/.test(l.videoCodec || 'avc'))
    if (first >= 0 && Math.min(screen.width, screen.height) * devicePixelRatio >= 1000 && !matchMedia('(max-width: 700px)').matches) {
      const l = hls.levels[first], can = await playable(video, { type: `video/mp4; codecs="${l.videoCodec}"`, width: l.width, height: l.height, bitrate: l.bitrate, fps: l.frameRate })
      if (seen !== w) return
      if (can?.efficient) hls.nextLevel = first; else first = -1
    }
    if (hls.levels.length > 1) { size.replaceChildren(h('option', { value: '-1' }, 'Quality: automatic'), ...hls.levels.map((l, i) => h('option', { value: String(i) }, `${Math.min(l.width, l.height)}p`)).reverse()); size.hidden = false }
    begin()
  })
  size.onchange = () => { hls.nextLevel = Number(size.value) }
  hls.on(Hls.Events.ERROR, (_, e) => {
    if (seen !== w) return
    if (first >= 0 && size.value === '-1' && hls.currentLevel === first && e.details === Hls.ErrorDetails.BUFFER_STALLED_ERROR && ++waits > 2) { first = -1; hls.nextLevel = hls.levels.findIndex(l => /^avc/.test(l.videoCodec || 'avc')) }
    if (!e.fatal) return
    if (e.type === Hls.ErrorTypes.MEDIA_ERROR && mended++ < 3) return hls.recoverMediaError()
    if (lives.has(id)) setTimeout(() => { if (seen === w && lives.has(id)) hls.loadSource(src) }, 3000)
  })
  hls.loadSource(src); hls.attachMedia(video)
}

export const liveTiles = () => [...lives.values()].filter(x => x.ready).map(x => { const to = '#/live/' + x.id; return h('article', { class: 'tile' }, h('a', { class: 'shot live', href: to, tabindex: '-1', 'aria-hidden': 'true' }, h('span', { class: 'livemark' }, 'Live')), h('h3', {}, h('a', { href: to }, x.title)), h('p', {}, x.owner === me.name ? 'You' : x.ownerName || '')) })

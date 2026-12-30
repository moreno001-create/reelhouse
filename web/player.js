// What Reelhouse's own page and the page of a share link have in common: making elements, words, and the player.

// h makes an element. Text always goes in as text, never as HTML.
export function h(tag, props, ...kids) {
  const e = document.createElement(tag)
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v)
    else if (k in e && typeof v !== 'string') e[k] = v
    else e.setAttribute(k, v === true ? '' : v)
  }
  e.append(...kids.flat().filter(k => k !== null && k !== undefined && k !== false && k !== ''))
  return e
}

export const rate = n => n >= 1e6 ? (n / 1e6).toFixed(1) + ' Mb/s' : Math.round(n / 1e3) + ' kb/s'
export function clock(s) {
  s = Math.round(s || 0)
  const p = n => String(n).padStart(2, '0'), hrs = Math.floor(s / 3600), min = Math.floor(s / 60) % 60
  return hrs ? `${hrs}:${p(min)}:${p(s % 60)}` : `${min}:${p(s % 60)}`
}
export const qualityName = q => { const n = Math.min(q.width, q.height); return n >= 2160 ? '4K' : n + 'p' }

// The whole video as one file. at is the start of the video's addresses: /media/ID, or /s/ and a link's secret.
const whole = (v, at) => `${at}/video.mp4?v=${encodeURIComponent(v.took)}`

// play makes a player for a video in w: {screen, quality} are where it and the choice of quality go. It goes on at from,
// or where this browser last left the video. With start it plays by itself (when the browser lets it; otherwise it waits
// for the play button, as without).
export function play(w, v, at, from, start) {
  const key = 'at-' + v.id
  w.hls?.destroy(); w.hls = null
  w.quality.replaceChildren(); w.quality.hidden = true
  const player = w.player = h('video', { controls: true, playsinline: true, preload: 'metadata', poster: v.picture ? `${at}/picture.jpg?v=${v.picture}` : undefined })
  player.addEventListener('loadedmetadata', () => { const t = Number(localStorage[key]); if (from) player.currentTime = from; else if (t > 5 && t < player.duration - 10) player.currentTime = t }, { once: true })
  player.addEventListener('timeupdate', () => { if (player.currentTime > 5) localStorage[key] = Math.floor(player.currentTime) })
  player.addEventListener('ended', () => localStorage.removeItem(key))
  w.screen.replaceChildren(player)
  if (v.streams?.status === 'ready') stream(w, v, player, at); else player.src = whole(v, at)
  if (!start) return
  const begin = () => { if (player.paused && !player.played.length) player.play().catch(() => {}) }
  player.addEventListener('loadedmetadata', begin, { once: true })
  if (player.src) begin() // at once: Safari only allows it during the click
}

// goTo changes what the player plays, at the same moment of the video.
function goTo(player, src) {
  const at = player.currentTime, on = !player.paused
  player.src = src
  player.addEventListener('loadedmetadata', () => { if (at) player.currentTime = at; if (on) player.play().catch(() => {}) }, { once: true })
}

// stream plays the video in the quality the connection can carry, with a choice of quality below it. Apple's browsers
// do that themselves; the others need hls.js. If anything's wrong with it, the whole file is played, as before.
async function stream(w, v, player, at) {
  const s = v.streams, base = `${at}/hls/${s.version}/`
  const auto = h('option', { value: '' }, 'Auto')
  const choice = h('select', { id: 'quality' }, auto, s.qualities.map(q => h('option', { value: q.file }, `${qualityName(q)} (${rate(q.bitrate)})`)))
  const shown = () => {
    const n = Math.min(player.videoWidth, player.videoHeight)
    auto.textContent = n && !choice.value ? `Auto (now ${n >= 2160 ? '4K' : n + 'p'})` : 'Auto'
  }
  const giveUp = why => {
    console.warn('Streaming stopped, playing the whole file:', why)
    w.hls?.destroy(); w.hls = null
    w.quality.hidden = true
    goTo(player, whole(v, at))
  }
  player.addEventListener('resize', shown)
  choice.addEventListener('change', shown)
  w.quality.replaceChildren(h('label', { for: 'quality' }, 'Quality'), choice)
  w.quality.hidden = false

  if (navigator.vendor.startsWith('Apple') && player.canPlayType('application/vnd.apple.mpegurl')) {
    choice.addEventListener('change', () => goTo(player, base + (choice.value || 'master.m3u8')))
    player.addEventListener('error', () => { if (player.src.includes('/hls/')) giveUp(player.error?.message) })
    player.src = base + 'master.m3u8'
    return
  }
  let Hls
  try { Hls = (await import('./hls/hls.js')).default } catch (e) { if (w.player === player) giveUp(e); return }
  if (w.player !== player || !player.isConnected) return // another video was opened meanwhile
  if (!Hls.isSupported()) return giveUp('not supported here')
  const start = Number(localStorage['at-' + v.id]) || -1
  const hls = w.hls = new Hls({ enableWorker: false, capLevelToPlayerSize: true, startPosition: start > 5 && start < v.result.duration - 10 ? start : -1, maxBufferLength: 30, backBufferLength: 60 })
  let mended = 0
  hls.on(Hls.Events.ERROR, (_, e) => {
    if (!e.fatal) return
    if (e.type === Hls.ErrorTypes.MEDIA_ERROR && mended++ < 2) return hls.recoverMediaError()
    giveUp(e.details)
  })
  choice.addEventListener('change', () => {
    hls.nextLevel = choice.value ? hls.levels.findIndex(l => l.url[0].endsWith('/' + choice.value)) : -1
  })
  hls.loadSource(base + 'master.m3u8')
  hls.attachMedia(player)
}

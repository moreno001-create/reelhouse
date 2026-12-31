// What Reelhouse's own page and the page of a share link have in common: making elements, words, and the player.

import { Stats } from './stats.js'

// h makes an element. Text always goes in as text, never as HTML.
export function h(tag, props, ...kids) {
  const e = document.createElement(tag)
  for (const [k, v] of Object.entries(props || {})) {
    if (v === undefined || v === null || v === false) continue
    if (k.startsWith('on')) e.addEventListener(k.slice(2), v)
    else if (k in e && typeof v !== 'string') e[k] = v
    else e.setAttribute(k, v === true ? '' : v)
  }
  e.append(...kids.flat(Infinity).filter(k => k !== null && k !== undefined && k !== false && k !== ''))
  return e
}

export const rate = n => n >= 1e6 ? (n / 1e6).toFixed(1) + ' Mb/s' : Math.round(n / 1e3) + ' kb/s'
export function clock(s) {
  s = Math.floor(s || 0)
  const p = n => String(n).padStart(2, '0'), hrs = Math.floor(s / 3600), min = Math.floor(s / 60) % 60
  return hrs ? `${hrs}:${p(min)}:${p(s % 60)}` : `${min}:${p(s % 60)}`
}
export const qualityName = q => { const n = Math.min(q.width, q.height); return n >= 2160 ? '4K' : n + 'p' }

const store = { // a private window may refuse it
  get: k => { try { return localStorage.getItem(k) } catch { return null } },
  set: (k, v) => { try { localStorage.setItem(k, v) } catch { /* then it isn't kept */ } },
}
export const autoNext = { get on() { return store.get('next') !== '0' }, set on(v) { store.set('next', v ? '1' : '0') } }

function icon(fill, line) {
  const svg = document.createElementNS('http://www.w3.org/2000/svg', 'svg')
  svg.setAttribute('viewBox', '0 0 24 24')
  svg.setAttribute('aria-hidden', 'true')
  for (const [d, c] of [[fill, 'fill'], [line, 'line']]) {
    if (!d) continue
    const p = document.createElementNS('http://www.w3.org/2000/svg', 'path')
    p.setAttribute('d', d)
    p.setAttribute('class', c)
    svg.append(p)
  }
  return svg
}
const icons = {
  play: () => icon('M7 4.5v15l12.5-7.5z'), pause: () => icon('M6 5h4v14H6zM14 5h4v14h-4z'), next: () => icon('M5 5l10 7-10 7zM16.5 5h2.5v14h-2.5z'),
  loud: () => icon('M3 9h4l5-4.5v15L7 15H3z', 'M15.5 8.5a5 5 0 0 1 0 7M18 6a8.5 8.5 0 0 1 0 12'), muted: () => icon('M3 9h4l5-4.5v15L7 15H3z', 'M16 9.5l5 5M21 9.5l-5 5'),
  float: () => icon('M12 12h8v6h-8z', 'M3 5h18v14H3z'),
  big: () => icon('', 'M4 9V4h5M15 4h5v5M20 15v5h-5M9 20H4v-5'), small: () => icon('', 'M9 4v5H4M20 9h-5V4M15 20v-5h5M4 15h5v5'),
}

export const shortcuts = [['Space or K', 'Play or pause'], ['← →', '5 seconds back or on'], ['J and L', '10 seconds back or on'], ['↑ ↓', 'Louder or softer (full screen)'], ['M', 'Sound on or off'], ['F', 'Full screen'],
  ['C', 'Subtitles'], ['< >', 'Slower or faster'], ['N', 'Next video'], ['P', 'Floating window'], ['I', 'Stats for nerds'], ['0 to 9', 'To that tenth of the video']]

// Computers get controls of our own, with pictures along the timeline. Phones and tablets keep theirs, which know about
// full screen, picture in picture and AirPlay there.
const ownControls = matchMedia('(hover: hover) and (pointer: fine)').matches

// Player plays videos in screen, one after another in the same element: it stays full screen, and Safari lets the next
// one start by itself. quality is where the choice of quality goes.
export class Player {
  constructor(screen, quality) {
    this.screen = screen
    this.quality = quality
    this.video = h('video', { playsinline: true, controls: !ownControls, preload: 'metadata' })
    this.over = h('div', { class: 'over', hidden: true })
    this.stats = new Stats(this)
    this.menu = h('div', { class: 'menu', hidden: true }, h('button', { type: 'button', onclick: () => { this.menu.hidden = true; this.stats.toggle() } }, 'Stats for nerds'))
    this.skipper = h('button', { type: 'button', class: 'skip', hidden: true, onclick: () => { this.video.currentTime = this.v.intro.to; this.skipper.hidden = true } }, 'Skip intro')
    this.video.addEventListener('timeupdate', () => this.offerSkip())
    this.frame = h('div', { class: 'frame' }, this.video, this.skipper, this.over, this.stats.panel, this.menu)
    this.nerds = h('button', { type: 'button', class: 'nerds', onclick: () => this.stats.toggle() }, 'Stats for nerds')
    this.tv = h('button', { type: 'button', onclick: () => this.toTV(), hidden: !(this.video.webkitShowPlaybackTargetPicker || this.video.remote?.prompt) }, 'Play on a TV')
    this.opts = {}
    this.speed = 1
    if (ownControls) this.controls()
  }

  // show plays v. at is the start of its files' addresses: /media/ID, or /s/SECRET/ID. opts: from (seconds), start (play by
  // itself, when the browser lets it), onplace(seconds, last), next() giving {title, go} or null.
  show(v, at, opts = {}) {
    this.stop()
    this.v = v; this.at = at; this.opts = opts
    this.run = new AbortController()
    const { video, quality } = this, on = (e, f, once) => video.addEventListener(e, f, { signal: this.run.signal, once })
    if (this.frame.parentNode !== this.screen) this.screen.replaceChildren(this.frame)
    if (v.picture) video.poster = `${at}/picture.jpg?v=${v.picture}`; else video.removeAttribute('poster')
    const from = opts.from || 0
    if (from) on('loadedmetadata', () => { if (from < video.duration - 1) video.currentTime = from }, true)
    on('loadedmetadata', () => { video.playbackRate = this.speed })
    if (opts.start) on('loadedmetadata', () => this.begin(), true)
    on('ended', () => { this.told(true); this.offerNext() })
    on('play', () => { this.cancelNext(); this.used = true })
    on('pause', () => this.told())
    let last = 0
    on('timeupdate', () => { if (Math.abs(video.currentTime - last) >= 10) { last = video.currentTime; this.told() } })
    this.subtitles()
    this.paint?.()
    this.stats.fresh()
    quality.replaceChildren(this.tv, this.nerds); quality.hidden = false
    this.marks?.()
    if (v.streams?.status === 'ready') this.stream(v, at, from); else video.src = this.whole()
    if (opts.start && video.src) this.begin() // at once: Safari only allows it during the click
  }

  begin() { if (this.video.paused && !this.video.ended) this.video.play().catch(() => {}) }

  // told says how far the viewer is, once they've really watched some of it.
  told(last) { if (this.used && this.v && this.video.duration) this.opts.onplace?.(last ? this.video.duration : this.video.currentTime, last) }

  // stop ends what plays, and lets go of its files.
  stop() {
    if (this.v) this.told(this.video.ended)
    this.run?.abort()
    this.cancelNext()
    this.hls?.destroy(); this.hls = null
    this.quality.replaceChildren(); this.quality.hidden = true
    this.v = null; this.used = false; this.away = false
    for (const t of this.tracks) t.remove()
    if (this.video.getAttribute('src')) { this.video.removeAttribute('src'); this.video.load() }
  }

  // close is for when the player goes away with its page.
  close() { this.stop(); this.stats.stop(); this.keys?.abort(); if (document.fullscreenElement) document.exitFullscreen().catch(() => {}) }

  // again plays the same video as usual, from where it is: after a TV, for one.
  again() { const { v, at, opts, video } = this; this.show(v, at, { ...opts, from: video.currentTime, start: !video.paused }) }

  // toTV plays it on a TV near this device. The TV fetches the video itself, and can't sign in: opts.tv() gives an address
  // that works for it. The browser finds the TVs, but only during a click, so there are two.
  async toTV() {
    const { video, v, opts, run } = this, over = (...x) => { this.over.replaceChildren(...x); this.over.hidden = false }
    if (this.away) return this.pickTV().catch(() => {})
    const cancel = h('button', { onclick: () => { this.over.hidden = true; if (this.away) this.again() } }, 'Cancel')
    over(h('p', { class: 'title' }, 'Getting it ready for a TV…'), cancel)
    let url
    try { url = opts.tv ? await opts.tv() : this.whole() } catch (e) { return over(h('p', {}, e.message), cancel) }
    if (this.v !== v || run.signal.aborted || this.over.hidden) return
    const choose = h('button', { class: 'main', onclick: async () => {
      try { await this.pickTV(); this.over.hidden = true } catch (e) {
        over(h('p', {}, e.name === 'NotAllowedError' ? 'No TV was chosen.' : 'No TV was found. It has to be on the same network, and able to open this address.'), cancel)
      }
    } }, 'Choose a TV')
    this.hls?.destroy(); this.hls = null
    this.away = true
    this.goTo(new URL(url, location.href).href)
    this.quality.replaceChildren(h('button', { type: 'button', onclick: () => this.again() }, 'Back to this device'), this.tv, this.nerds)
    video.remote?.addEventListener?.('disconnect', () => { if (this.away) this.again() }, { signal: run.signal, once: true })
    let was = false
    video.addEventListener('webkitcurrentplaybacktargetiswirelesschanged', () => { if (was && !video.webkitCurrentPlaybackTargetIsWireless) this.again(); was = video.webkitCurrentPlaybackTargetIsWireless }, { signal: run.signal })
    over(h('p', { class: 'title' }, 'Ready for a TV'), h('div', { class: 'row' }, cancel, choose))
  }
  async pickTV() { if (this.video.webkitShowPlaybackTargetPicker) this.video.webkitShowPlaybackTargetPicker(); else await this.video.remote.prompt() }

  offerSkip() { const i = this.v?.intro, t = this.video.currentTime; this.skipper.hidden = !(i?.to > 0 && t >= i.from && t < i.to - 1.5) }

  chapterAt(t) { return this.v?.chapters?.findLast(c => c.at <= t + 0.05) }

  whole() { return `${this.at}/video.mp4?v=${encodeURIComponent(this.v.made || this.v.took)}` }

  // goTo changes what the element plays, at the same moment of the video.
  goTo(src) {
    const { video } = this, at = video.currentTime, on = !video.paused
    video.src = src
    video.addEventListener('loadedmetadata', () => { if (at) video.currentTime = at; if (on) video.play().catch(() => {}) }, { once: true, signal: this.run.signal })
  }

  // stream plays the video in the quality the connection can carry, with a choice of quality below it. Apple's browsers
  // do that themselves; the others need hls.js. If anything's wrong with it, the whole file is played, as before.
  async stream(v, at, from) {
    const { video, quality } = this, { signal } = this.run, s = v.streams, base = `${at}/hls/${s.version}/`
    const auto = h('option', { value: '' }, 'Auto')
    const choice = h('select', { id: 'quality' }, auto, s.qualities.map(q => h('option', { value: q.file }, `${qualityName(q)} (${rate(q.bitrate)})`)))
    const shown = () => {
      const n = Math.min(video.videoWidth, video.videoHeight)
      auto.textContent = n && !choice.value ? `Auto (now ${n >= 2160 ? '4K' : n + 'p'})` : 'Auto'
    }
    const giveUp = why => {
      if (signal.aborted) return
      console.warn('Streaming stopped, playing the whole file:', why)
      this.hls?.destroy(); this.hls = null
      quality.replaceChildren(this.tv, this.nerds)
      this.goTo(this.whole())
    }
    video.addEventListener('resize', shown, { signal })
    choice.addEventListener('change', shown)
    quality.replaceChildren(h('label', { for: 'quality' }, 'Quality'), choice, this.tv, this.nerds)

    if (navigator.vendor.startsWith('Apple') && video.canPlayType('application/vnd.apple.mpegurl')) {
      choice.addEventListener('change', () => this.goTo(base + (choice.value || 'master.m3u8')))
      video.addEventListener('error', () => { if (video.src.includes('/hls/')) giveUp(video.error?.message) }, { signal })
      video.src = base + 'master.m3u8'
      return
    }
    let Hls
    try { Hls = (await import('./hls/hls.js')).default } catch (e) { return giveUp(e) }
    if (signal.aborted) return // another video was opened meanwhile
    if (!Hls.isSupported()) return giveUp('not supported here')
    const hls = this.hls = new Hls({ enableWorker: false, capLevelToPlayerSize: true, startPosition: from || -1, maxBufferLength: 30, backBufferLength: 60 })
    let mended = 0
    hls.on(Hls.Events.ERROR, (_, e) => {
      if (!e.fatal) return
      if (e.type === Hls.ErrorTypes.MEDIA_ERROR && mended++ < 2) return hls.recoverMediaError()
      giveUp(e.details)
    })
    hls.on(Hls.Events.FRAG_LOADED, (_, e) => this.stats.arrived(e.frag.stats.total || e.frag.stats.loaded || 0))
    choice.addEventListener('change', () => { hls.nextLevel = choice.value ? hls.levels.findIndex(l => l.url[0].endsWith('/' + choice.value)) : -1 })
    hls.loadSource(base + 'master.m3u8')
    hls.attachMedia(video)
  }

  // ---- subtitles

  get tracks() { return [...this.video.querySelectorAll('track')] }
  // track is the language that's chosen: the one from last time, else the one that's spoken.
  get track() { const all = this.tracks; return all.find(t => t.srclang === store.get('subtitles-in')) || all[0] }

  subtitles() {
    const { v, video } = this
    for (const t of this.tracks) t.remove()
    if (v.subs?.status === 'ready') {
      const add = (src, lang, version) => {
        const t = h('track', { kind: 'subtitles', src: `${this.at}/${src}?v=${version}`, label: lang ? languageName(lang) : 'Subtitles', srclang: lang || 'und' })
        if (ownControls) t.addEventListener('load', () => this.lift())
        video.append(t)
        t.track.mode = 'disabled'
      }
      add('subtitles.vtt', v.subs.lang, v.subs.version)
      for (const o of v.subs.others || []) if (o.status === 'ready') add('words/' + o.lang, o.lang, o.version)
      if (store.get('subtitles') === '1') this.track.track.mode = 'showing'
    }
    this.languages?.()
    this.paint?.()
  }

  // lift keeps the words above the controls, which take the same room in a small player as in a large one.
  lift() {
    const line = -Math.max(2, Math.ceil(80 / (this.video.clientHeight * 0.064 || 27)))
    for (const t of this.tracks) for (const c of t.track.cues || []) c.line = line
  }

  toggleSubtitles() {
    const t = this.track
    if (!t) return
    const on = t.track.mode !== 'showing'
    t.track.mode = on ? 'showing' : 'disabled'
    store.set('subtitles', on ? '1' : '0')
    this.paint?.()
  }

  // ---- the next video

  offerNext() {
    const n = autoNext.on && !this.small && this.opts.next?.()
    if (!n) return
    let left = 8
    const count = h('span', {}, `${left}`)
    const go = () => { this.cancelNext(); n.go() }
    this.over.replaceChildren(h('p', { class: 'small' }, 'Next in ', count), h('p', { class: 'title' }, n.title),
      h('div', { class: 'row' }, h('button', { onclick: () => this.cancelNext() }, 'Cancel'), h('button', { class: 'main', onclick: go }, 'Play now')))
    this.over.hidden = false
    this.timer = setInterval(() => { count.textContent = `${--left}`; if (left <= 0) go() }, 1000)
  }
  cancelNext() { clearInterval(this.timer); this.over.hidden = true }

  // ---- controls of our own

  controls() {
    const { video, frame } = this, keys = this.keys = new AbortController()
    const button = (label, f, ...inside) => h('button', { type: 'button', title: label, 'aria-label': label, onclick: f }, ...inside)
    const toggle = () => { if (video.paused) video.play().catch(() => {}); else video.pause() }
    const jump = s => { if (video.duration) video.currentTime = Math.min(video.duration, Math.max(0, video.currentTime + s)) }
    const full = () => { if (document.fullscreenElement) document.exitFullscreen(); else frame.requestFullscreen?.().catch(() => {}) }
    const louder = n => { video.volume = Math.min(1, Math.max(0, video.volume + n)); video.muted = !video.volume }
    const next = () => this.opts.next?.()?.go()
    const speeds = [0.5, 0.75, 1, 1.25, 1.5, 1.75, 2]
    const speed = h('select', { title: 'Speed (< and >)', 'aria-label': 'Speed', onchange: () => setSpeed(Number(speed.value)) }, speeds.map(n => h('option', { value: String(n), selected: n === 1 }, n + '×')))
    const setSpeed = n => { this.speed = video.playbackRate = n; speed.value = String(n) }
    const faster = d => setSpeed(speeds[Math.min(speeds.length - 1, Math.max(0, speeds.indexOf(this.speed) + d))])

    const seek = h('input', { type: 'range', class: 'seek', min: '0', max: '1000', step: 'any', value: '0', 'aria-label': 'Place in the video' })
    const shot = h('div', { class: 'peek', hidden: true }, h('i'), h('span'))
    const play = button('Play (K)', toggle, icons.play()), sound = button('Sound (M)', () => { video.muted = !video.muted }, icons.loud())
    const volume = h('input', { type: 'range', class: 'volume', min: '0', max: '1', step: '0.05', value: '1', 'aria-label': 'Volume', oninput: () => { video.volume = Number(volume.value); video.muted = !video.volume } })
    const time = h('span', { class: 'when' }), skip = button('Next video (N)', next, icons.next()), cc = button('Subtitles (C)', () => this.toggleSubtitles(), 'CC'), big = button('Full screen (F)', full, icons.big())
    const float = () => { if (document.pictureInPictureElement) document.exitPictureInPicture().catch(() => {}); else if (video.readyState) video.requestPictureInPicture?.().catch(() => {}) }
    const pop = button('Floating window, over other programs (P)', float, icons.float()), ticks = h('div', { class: 'ticks', 'aria-hidden': 'true' })
    pop.hidden = !document.pictureInPictureEnabled
    const tongue = h('select', { title: 'Language of the subtitles', 'aria-label': 'Language of the subtitles', onchange: () => {
      store.set('subtitles-in', tongue.value); store.set('subtitles', '1')
      for (const t of this.tracks) t.track.mode = t === this.track ? 'showing' : 'disabled'
      paint()
    } })
    this.languages = () => {
      const all = this.tracks
      tongue.hidden = all.length < 2
      tongue.replaceChildren(...all.map(t => h('option', { value: t.srclang, selected: t === this.track }, t.label)))
    }
    tongue.hidden = true
    this.marks = () => { // where the chapters begin
      const d = this.v?.result?.duration
      ticks.replaceChildren(...(d ? this.v.chapters || [] : []).filter(c => c.at > 0).map(c => { const i = h('i'); i.style.left = c.at * 100 / d + '%'; return i }))
    }
    cc.classList.add('cc')
    const bar = h('div', { class: 'controls' }, h('div', { class: 'line' }, shot, seek, ticks), h('div', { class: 'knobs' }, play, skip, sound, volume, time, h('span', { class: 'gap' }), cc, tongue, speed, pop, big))
    frame.append(bar)
    frame.classList.add('own')

    new ResizeObserver(() => this.lift()).observe(video)
    let dragging = false
    const paint = this.paint = () => {
      const d = video.duration || this.v?.result?.duration || 0, t = dragging ? Number(seek.value) * d / 1000 : video.currentTime
      let loaded = 0
      for (let i = 0; i < video.buffered.length; i++) if (video.buffered.start(i) <= t + 0.5) loaded = Math.max(loaded, video.buffered.end(i))
      if (!dragging) seek.value = d ? t * 1000 / d : 0
      seek.style.setProperty('--played', (d ? t * 100 / d : 0) + '%')
      seek.style.setProperty('--loaded', (d ? loaded * 100 / d : 0) + '%')
      seek.setAttribute('aria-valuetext', `${clock(t)} of ${clock(d)}`)
      time.textContent = `${clock(t)} / ${clock(d)}`
      const stopped = video.paused && !video.seeking
      if (play.dataset.now !== String(stopped)) { play.dataset.now = stopped; play.replaceChildren(stopped ? icons.play() : icons.pause()); play.title = stopped ? 'Play (K)' : 'Pause (K)'; play.setAttribute('aria-label', stopped ? 'Play' : 'Pause') }
      const silent = video.muted || !video.volume
      if (sound.dataset.now !== String(silent)) { sound.dataset.now = silent; sound.replaceChildren(silent ? icons.muted() : icons.loud()); sound.setAttribute('aria-pressed', silent) }
      volume.value = silent ? 0 : video.volume
      sound.hidden = volume.hidden = !!this.v && !this.v.result?.audio
      const { track } = this
      cc.hidden = !track
      cc.setAttribute('aria-pressed', track?.track.mode === 'showing')
      skip.hidden = !this.opts.next?.()
      frame.classList.toggle('stopped', video.paused)
    }
    for (const e of ['timeupdate', 'progress', 'play', 'pause', 'volumechange', 'loadedmetadata', 'durationchange', 'seeked', 'emptied', 'ended']) video.addEventListener(e, paint)
    video.addEventListener('waiting', () => frame.classList.add('waiting'))
    for (const e of ['playing', 'canplay', 'emptied', 'pause']) video.addEventListener(e, () => frame.classList.remove('waiting'))
    video.addEventListener('click', toggle)
    video.addEventListener('dblclick', full)

    // A right click offers the stats, a second one the browser's own menu.
    const { menu } = this
    video.addEventListener('contextmenu', e => {
      if (!menu.hidden) { menu.hidden = true; return }
      e.preventDefault()
      menu.hidden = false
      const box = frame.getBoundingClientRect()
      menu.style.left = Math.min(e.clientX - box.left, box.width - menu.offsetWidth) + 'px'
      menu.style.top = Math.min(e.clientY - box.top, box.height - menu.offsetHeight) + 'px'
    })
    document.addEventListener('pointerdown', e => { if (e.button === 0 && !menu.contains(e.target)) menu.hidden = true }, { signal: keys.signal })
    document.addEventListener('fullscreenchange', () => big.replaceChildren(document.fullscreenElement === frame ? icons.small() : icons.big()), { signal: keys.signal })

    // The timeline: moving along it shows that moment, dragging goes there.
    const go = () => { if (video.duration) video.currentTime = Number(seek.value) * video.duration / 1000 }
    seek.addEventListener('input', () => { dragging = true; go(); paint() })
    seek.addEventListener('change', () => { dragging = false; go(); paint() })
    const line = seek.parentNode
    line.addEventListener('pointermove', e => {
      const box = seek.getBoundingClientRect(), part = Math.min(1, Math.max(0, (e.clientX - box.left) / box.width)), d = video.duration || 0
      if (!d || !this.v) return
      const p = this.v.preview, [pic, label] = shot.children
      label.textContent = [clock(part * d), this.chapterAt(part * d)?.title].filter(Boolean).join(' · ')
      pic.hidden = !p?.count
      if (p?.count) {
        const n = Math.min(p.count - 1, Math.round(part * d / p.every)), scale = 1.6
        const url = `url("${this.at}/preview.jpg?v=${encodeURIComponent(p.of)}")`
        if (pic.dataset.of !== url) { pic.dataset.of = url; pic.style.backgroundImage = url }
        pic.style.width = p.width * scale + 'px'; pic.style.height = p.height * scale + 'px'
        pic.style.backgroundSize = `${p.width * 10 * scale}px auto`
        pic.style.backgroundPosition = `${-(n % 10) * p.width * scale}px ${-Math.floor(n / 10) * p.height * scale}px`
      }
      shot.hidden = false
      const half = shot.offsetWidth / 2
      shot.style.left = Math.min(box.width - half, Math.max(half, part * box.width)) + 'px'
    })
    line.addEventListener('pointerleave', () => { shot.hidden = true })

    // They hide while it plays and nothing moves.
    let hide
    const wake = () => {
      frame.classList.remove('idle')
      clearTimeout(hide)
      hide = setTimeout(() => { if (!bar.matches(':hover') && !bar.querySelector(':focus-visible')) frame.classList.add('idle') }, 2500)
    }
    for (const e of ['pointermove', 'pointerdown', 'focusin']) frame.addEventListener(e, wake)
    frame.addEventListener('pointerleave', () => frame.classList.add('idle'))
    video.addEventListener('play', wake)

    document.addEventListener('keydown', e => {
      const t = e.target, inside = frame.contains(t)
      if (!this.v || this.small && !inside || e.metaKey || e.ctrlKey || e.altKey || document.querySelector('dialog[open]') || t.isContentEditable) return
      if (!inside && t.matches('input, textarea, select, button, a, summary') && (t.matches('input, textarea, select') || [' ', 'Enter'].includes(e.key))) return
      if (inside && t.matches('select, button') && [' ', 'Enter', 'ArrowUp', 'ArrowDown'].includes(e.key)) return
      const f = { ' ': toggle, k: toggle, ArrowLeft: () => jump(-5), ArrowRight: () => jump(5), j: () => jump(-10), l: () => jump(10), m: () => { video.muted = !video.muted }, f: full,
        c: () => this.toggleSubtitles(), '<': () => faster(-1), '>': () => faster(1), n: next, p: float, i: () => this.stats.toggle(), '?': () => this.opts.help?.() }[e.key.length === 1 ? e.key.toLowerCase() : e.key]
        || (/^\d$/.test(e.key) && video.duration ? () => { video.currentTime = video.duration * Number(e.key) / 10 } : null)
        || (document.fullscreenElement === frame && { ArrowUp: () => louder(0.1), ArrowDown: () => louder(-0.1) }[e.key])
      if (!f) return
      e.preventDefault()
      wake(); f(); paint()
    }, { signal: keys.signal })
  }
}

export function languageName(code) {
  try { const n = new Intl.DisplayNames(undefined, { type: 'language' }).of(code); return n[0].toUpperCase() + n.slice(1) } catch { return code }
}

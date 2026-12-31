// Watching together: the player follows the room, and what someone does with it goes to the room.
import { h } from './player.js'
import { api, attempt, toast, me } from './app.js'

const page = Math.random().toString(36).slice(2)

export class Together {
  constructor(id, player, box, left) {
    Object.assign(this, { id, player, box, left, n: 0, on: new AbortController() })
    this.who = h('p', { class: 'quiet' })
    this.list = h('ul', { class: 'comments chat', 'aria-live': 'polite' })
    this.note = h('p', { class: 'error', hidden: true }, 'Your browser wants a click first: press play to join in.')
    const text = h('input', { type: 'text', maxlength: '500', placeholder: 'Say something', 'aria-label': 'Say something', autocomplete: 'off' })
    box.replaceChildren(h('h2', {}, 'Watching together'), this.who, h('p', { class: 'quiet' }, 'Play, pause, skipping and speed are the same for everyone here.'), this.note, this.list,
      h('form', { class: 'write', onsubmit: e => { e.preventDefault(); const t = text.value.trim(); if (t) attempt(async () => { await api('POST', `/api/rooms/${id}/say`, { text: t }); text.value = '' }) } }, text, h('button', {}, 'Send')),
      h('div', { class: 'buttons' }, h('button', { onclick: async () => { try { await navigator.clipboard.writeText(location.href); toast('Link copied. It’s for people with an account who may watch this video.') } catch { toast('Copy the address of this page.') } } }, 'Copy link'),
        h('button', { onclick: () => left() }, 'Leave')))
    box.hidden = false

    const es = this.es = new EventSource(`/api/rooms/${id}/events`)
    es.addEventListener('hello', e => { const x = JSON.parse(e.data); this.list.replaceChildren(); for (const t of x.talk || []) this.said(t); this.take(x.state) })
    es.addEventListener('state', e => { const s = JSON.parse(e.data); if (s.page === page && s.n < this.n) return; this.take(s) }) // an older one of ours: we've moved on
    es.addEventListener('people', e => { this.who.textContent = JSON.parse(e.data).join(', ') })
    es.addEventListener('say', e => this.said(JSON.parse(e.data)))
    es.onerror = () => { if (es.readyState === EventSource.CLOSED) { toast('Watching together has ended.'); left() } }

    const { video } = player, listen = (e, f) => video.addEventListener(e, f, { signal: this.on.signal })
    listen('loadedmetadata', () => this.follow())
    listen('play', () => { if (this.blocked) { this.blocked = false; this.note.hidden = true; return this.follow() } this.tell(!this.want?.playing) })
    listen('pause', () => { if (!video.ended) this.tell(this.want?.playing) })
    listen('seeking', () => { if (this.moving) { this.moving = false; return } this.tell(Math.abs(video.currentTime - this.now()) > 0.7) })
    listen('ratechange', () => this.tell(video.playbackRate !== this.want?.speed))
    // A slow connection falls behind: it catches up, but not over and over.
    let caught = 0
    this.timer = setInterval(() => {
      if (!this.want?.playing || video.paused || video.seeking || video.readyState < 3 || Math.abs(video.currentTime - this.now()) < 1.5 || Date.now() - caught < 10000) return
      caught = Date.now()
      this.follow()
    }, 2000)
  }

  // now is where the room is.
  now() { const w = this.want; return w ? Math.min(this.player.video.duration || Infinity, w.at + (w.playing ? (performance.now() - this.since) / 1000 * w.speed : 0)) : 0 }

  take(state) { this.want = state; this.since = performance.now(); this.follow() }

  follow() {
    const { video } = this.player, w = this.want
    if (!w || !video.duration) return
    this.player.speed = w.speed
    if (video.playbackRate !== w.speed) video.playbackRate = w.speed
    const at = this.now()
    if (Math.abs(video.currentTime - at) > (w.playing ? 0.7 : 0.2)) { this.moving = true; video.currentTime = at }
    if (w.playing && video.paused && at < video.duration - 0.2) video.play().catch(() => { this.blocked = true; this.note.hidden = false })
    else if (!w.playing && !video.paused) video.pause()
  }

  // tell sends what this person did, when it isn't what the room does already.
  tell(changed) {
    const { video } = this.player
    if (!changed || !this.want || !video.duration) return
    this.want = { playing: !video.paused, at: video.currentTime, speed: video.playbackRate }
    this.since = performance.now()
    api('POST', `/api/rooms/${this.id}/state`, { ...this.want, page, n: ++this.n }).catch(e => toast(e.message))
  }

  said(t) {
    this.list.append(h('li', {}, h('b', {}, t.who === me.name ? 'You' : t.shown), ' ', h('span', { class: 'text' }, t.text)))
    this.list.scrollTop = this.list.scrollHeight
  }

  close() { this.on.abort(); this.es.close(); clearInterval(this.timer); this.box.hidden = true; this.box.replaceChildren() }
}

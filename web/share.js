// The page of a share link: one video or an album, for someone without an account.
import { h, clock, Player, autoNext } from './player.js'

const view = document.getElementById('view'), base = location.pathname.replace(/\/$/, '')
const post = (path, body) => fetch(base + path, { method: 'POST', headers: { 'X-Reelhouse': '1', 'Content-Type': 'application/json' }, body: JSON.stringify(body || {}) })
const local = { get: k => { try { return localStorage.getItem(k) } catch { return null } }, set: (k, v) => { try { if (v === null) localStorage.removeItem(k); else localStorage.setItem(k, v) } catch { /* a private window */ } } }

function sorry(title, text) {
  view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, title), h('p', { class: 'quiet' }, text)))
}

function askPassword() {
  const field = h('input', { type: 'password', autocomplete: 'off', required: true, 'aria-label': 'Password' }), error = h('p', { class: 'error', role: 'alert' })
  view.replaceChildren(h('form', { class: 'empty ask', onsubmit: async e => {
    e.preventDefault()
    error.textContent = ''
    try {
      const r = await post('/open', { password: field.value })
      if (r.ok) return open()
      error.textContent = (await r.json()).error
    } catch { error.textContent = 'The server can’t be reached. Try again.' }
    field.select()
  } }, h('h1', {}, 'This link needs a password'), h('p', { class: 'quiet' }, 'The person who sent you the link can tell you what it is.'), field, error, h('button', { class: 'main' }, 'Open')))
  field.focus()
}

function show({ title, description, album, videos }) {
  document.title = title
  if (!videos.length) return sorry(title, 'There are no videos in this album yet.')
  const screen = h('div', { class: 'screen' }), quality = h('div', { class: 'quality', hidden: true }), about = h('div', {}), next = h('aside', { class: 'next', 'aria-label': title, hidden: !album })
  const player = new Player(screen, quality)
  const played = new Set()
  view.replaceChildren(h('div', { class: 'watch' }, h('div', { class: 'part' }, screen, quality, about), next))
  const open = (i, start) => {
    const v = videos[i], key = 'at-' + v.id
    const chapters = v.chapters?.length ? h('ol', { class: 'chapters' }, v.chapters.map(c => h('li', {}, h('button', { class: 'link go', onclick: () => { player.video.currentTime = c.at; player.begin() } }, h('span', { class: 'at' }, clock(c.at)), ' ', c.title)))) : ''
    about.replaceChildren(h('h1', {}, v.title), v.result ? h('p', { class: 'quiet' }, clock(v.result.duration)) : '', v.description ? h('p', { class: 'about' }, v.description) : '', chapters)
    next.replaceChildren(h('h2', {}, title), description ? h('p', {}, description) : '', h('label', { class: 'check' }, h('input', { type: 'checkbox', checked: autoNext.on, onchange: e => { autoNext.on = e.target.checked } }), 'Play the next one by itself'),
      ...videos.map((x, n) => h('article', { class: n === i ? 'here' : '' }, h('button', { class: 'shot', tabindex: '-1', 'aria-hidden': 'true', onclick: () => open(n, true) }, x.picture ? h('img', { src: `${base}/${x.id}/picture.jpg?v=${x.picture}`, alt: '', loading: 'lazy' }) : '',
        h('span', { class: 'time' }, clock(x.result.duration))), h('div', {}, h('h3', {}, h('button', { class: 'link', 'aria-current': n === i ? 'true' : undefined, onclick: () => open(n, true) }, x.title))))))
    if (!v.result) return player.stop(), screen.replaceChildren(h('p', {}, 'This video isn’t ready yet. Try again later.'))
    const from = Number(local.get(key)) || 0
    player.show(v, `${base}/${v.id}`, { start, from: from > 5 && from < v.result.duration - 10 ? from : 0, onplace: (at, last) => local.set(key, last ? null : Math.floor(at)),
      next: () => album && i + 1 < videos.length ? { title: videos[i + 1].title, go: () => open(i + 1, true) } : null })
    player.video.addEventListener('playing', () => { if (!played.has(v.id)) { post('/played', { video: v.id, again: played.size > 0 }).catch(() => {}); played.add(v.id) } }, { once: true })
  }
  open(0, false)
  addEventListener('pagehide', () => player.told())
}

async function open() {
  try {
    const r = await fetch(base + '/info')
    if (r.status === 401) askPassword()
    else if (r.status === 404) sorry('This link doesn’t work any more', 'It ended or was turned off, or the video was deleted. Ask the person who sent it for a new one.')
    else if (!r.ok) throw new Error(r.status)
    else show(await r.json())
  } catch (e) {
    console.warn(e)
    sorry('The video can’t be loaded', 'Check your connection, then load the page again.')
  }
}
open()

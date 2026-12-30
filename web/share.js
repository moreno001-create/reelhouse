// The page of a share link: one video, for someone without an account.
import { h, clock, play } from './player.js'

const view = document.getElementById('view'), at = location.pathname.replace(/\/$/, '')

function sorry(title, text) {
  view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, title), h('p', { class: 'quiet' }, text)))
}

try {
  const r = await fetch(at + '/info')
  if (r.status === 404) sorry('This link doesn’t work any more', 'It was turned off, or the video was deleted. Ask the person who sent it for a new one.')
  else if (!r.ok) throw new Error(r.status)
  else {
    const v = await r.json()
    document.title = v.title
    const w = { screen: h('div', { class: 'screen' }), quality: h('div', { class: 'quality', hidden: true }) }
    view.replaceChildren(h('div', { class: 'watch' }, w.screen, w.quality, h('div', {}, h('h1', {}, v.title), v.result ? h('p', { class: 'quiet' }, clock(v.result.duration)) : ''),
      v.description ? h('p', { class: 'about' }, v.description) : ''))
    if (v.result) play(w, v, at)
    else w.screen.replaceChildren(h('p', {}, 'This video isn’t ready yet. Try again later.'))
  }
} catch {
  sorry('The video can’t be loaded', 'Check your connection, then load the page again.')
}

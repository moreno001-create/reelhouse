// The TVs with the Reelhouse app: letting one in with the code it shows, and sending it away.
import { h } from './player.js'
import { api, attempt, toast, confirmThen, ago, me } from './app.js'

export async function tvsPage(view) {
  document.title = 'Connect a TV · Reelhouse'
  const list = await attempt(() => api('GET', '/api/tvs'))
  if (!list || location.hash !== '#/tvs') return
  const code = h('input', { type: 'text', name: 'code', required: true, autocomplete: 'off', autocapitalize: 'characters', spellcheck: 'false', maxlength: '9', placeholder: 'ABC DEF', 'aria-label': 'The code on the TV' })
  const go = e => {
    e.preventDefault()
    attempt(async () => { const t = await api('POST', '/api/tvs', { code: code.value }); toast(`“${t.name}” is connected.`); tvsPage(view) })
  }
  const away = t => confirmThen(`Disconnect “${t.name}”?`, 'It can’t show any videos until it’s connected again with a new code.', 'Disconnect', () => attempt(async () => { await api('DELETE', '/api/tvs/' + t.id); toast('Disconnected.'); tvsPage(view) }))
  view.replaceChildren(h('div', { class: 'storage tvs' }, h('h1', {}, 'Connect a TV'),
    h('section', { class: 'panel' }, h('p', {}, 'Open the Reelhouse app on your Android TV or Google TV. Type in the code it shows:'), h('form', { class: 'code', onsubmit: go }, code, h('button', { class: 'main' }, 'Connect')),
      h('p', { class: 'hint' }, 'Only for a TV you can see in front of you. Anyone in the room can use it, so it shows the videos that everyone may watch: none from the hidden section, and none for accounts or chosen people only.')),
    list.length ? h('section', { class: 'panel' }, h('h2', {}, 'Connected'), list.map(t => h('div', { class: 'bargroup' }, h('div', {}, h('b', {}, t.name), h('br'), h('span', { class: 'hint' }, [me.admin && t.by !== me.name ? `by ${t.byShown || t.by}` : '', `connected ${ago(t.made)}`, `last used ${ago(t.seen)}`].filter(Boolean).join(' · '))), h('button', { class: 'small', onclick: () => away(t) }, 'Disconnect')))) : ''))
  if (matchMedia('(hover: hover)').matches) code.focus()
}

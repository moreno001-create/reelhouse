// Series with their seasons, the hidden section, and what's for kids.
import { h, clock, languageName } from './player.js'
import { api, attempt, toast, dialog, close, confirmThen, shot, link, count, shows, mine, ago, marks, videos, places, people, me, hid, kids, render, load, listen, tile, choose } from './app.js'

const cancel = (label = 'Cancel') => h('button', { type: 'button', onclick: close }, label)

// ---- series
const order = (a, b) => a.episode.season - b.episode.season || a.episode.number - b.episode.number || a.title.localeCompare(b.title, undefined, { numeric: true })
// seriesOf gives the series with more than one episode, by key. The hidden ones are apart.
export function seriesOf(hidden = false) {
  const all = new Map()
  for (const v of videos.values()) if (v.episode && !v.deleted && !!v.hidden === hidden) all.set(v.episode.key, [...all.get(v.episode.key) || [], v])
  for (const [k, list] of all) if (list.length < 2) all.delete(k); else list.sort(order)
  return all
}
export const inSeries = v => v.episode && !v.deleted ? seriesOf(!!v.hidden).get(v.episode.key) : null
const seriesLink = v => `#/series/${encodeURIComponent(v.episode.key)}${v.hidden ? '/hidden' : ''}`
export const code = e => e.season ? `S${e.season} E${e.number}` : `Episode ${e.number}`
const seasonsIn = list => [...new Set(list.map(v => v.episode.season))]

export function seriesTile(list) {
  const cover = list.find(v => v.picture), n = seasonsIn(list).length, first = list[0]
  return h('article', { class: 'tile album' }, h('a', { class: 'shot', href: seriesLink(first), tabindex: '-1', 'aria-hidden': 'true' }, cover ? h('img', { src: `/media/${cover.id}/picture.jpg?v=${cover.picture}`, alt: '', loading: 'lazy' }) : '',
    h('span', { class: 'time' }, `${list.length} episodes`)), h('h3', {}, h('a', { href: seriesLink(first) }, first.episode.series)), h('p', {}, n > 1 ? `${n} seasons` : first.episode.season ? `Season ${first.episode.season}` : ''))
}

// goOn is the episode someone is at: the one they began, or the one after the last they finished.
export function goOn(list) {
  const seen = list.filter(v => places.has(v.id) && shows(v)).sort((a, b) => places.get(b.id).when.localeCompare(places.get(a.id).when))[0]
  if (!seen) return null
  if (!places.get(seen.id).done) return seen
  const next = list.filter(shows)[list.filter(shows).indexOf(seen) + 1]
  return next && !places.get(next.id)?.done ? next : null
}
// nextEpisodes are the ones not begun yet, after an episode that was finished.
export const nextEpisodes = () => [...seriesOf().values()].map(goOn).filter(v => v && !places.has(v.id))

export function seriesPage(view, key, hidden) {
  const list = seriesOf(hidden).get(key)
  if (!list) return view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'That series isn’t here any more'), h('a', { href: '#/' }, 'Back to all videos')))
  const name = list[0].episode.series, at = goOn(list), first = list.find(shows), start = at || first
  document.title = hidden ? 'Reelhouse' : `${name} · Reelhouse`
  view.replaceChildren(h('div', { class: 'albumhead' }, h('div', { class: 'head' }, h('div', {}, h('h1', {}, name), h('p', { class: 'quiet' }, `${list.length} episodes, played one after another`)),
    h('div', { class: 'buttons' }, start ? h('a', { class: 'button main', href: link(start) }, at ? `Go on with ${code(at.episode)}` : 'Play from the start') : ''))),
  ...seasonsIn(list).map(s => h('section', { class: 'season' }, h('h2', {}, s ? `Season ${s}` : 'Episodes'), h('div', { class: 'grid' }, list.filter(v => v.episode.season === s).map(v => h('article', { class: 'tile' }, shot(v), h('h3', {}, h('a', { href: link(v) }, `${v.episode.number}. ${v.episode.name || `Episode ${v.episode.number}`}`)),
    h('p', {}, [places.get(v.id)?.done ? 'Watched' : '', v.ownerName, marks(v)].filter(Boolean).join(' · '))))))))
}

export function seriesFields(v) {
  const e = v.episode
  return h('details', { open: !!e }, h('summary', {}, 'Series'), h('div', { class: 'inner' },
    h('label', {}, 'Name of the series', h('input', { type: 'text', name: 'series', value: e?.series || '', maxlength: '200', list: 'series' }), h('span', { class: 'hint' }, 'Leave it empty when it isn’t in one. Names like “The Show S01E04” are recognized by themselves.')),
    h('datalist', { id: 'series' }, [...seriesOf().values()].map(l => h('option', { value: l[0].episode.series }))),
    h('div', { class: 'row' }, h('label', {}, 'Season', h('input', { type: 'number', name: 'season', min: '0', max: '999', value: String(e?.season ?? 1) })), h('label', {}, 'Episode', h('input', { type: 'number', name: 'number', min: '0', max: '9999', value: String(e?.number ?? 1) })))))
}
export function seriesFrom(d, v) {
  const show = { series: d.get('series').trim(), season: Number(d.get('season')), number: Number(d.get('number')) }, e = v.episode
  if (show.series === (e?.series || '') && (!show.series || show.season === e.season && show.number === e.number)) return {}
  return { show }
}
// allToSeries numbers several videos in the order of their titles.
export function allToSeries(own, each, done) {
  const list = [...own].sort((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true })), e = own.find(v => v.episode)?.episode
  dialog(h('form', { method: 'dialog', onsubmit: x => {
    const d = new FormData(x.target), series = d.get('series').trim(), season = Number(d.get('season')), from = Number(d.get('from'))
    each(list, v => api('PATCH', `/api/videos/${v.id}`, { show: series ? { series, season, number: from + list.indexOf(v) } : { series: '' } }), done)
  } }, h('h2', {}, `Make ${count(list.length)} episodes of a series`), h('label', {}, 'Name of the series', h('input', { type: 'text', name: 'series', maxlength: '200', value: e?.series || '' }), h('span', { class: 'hint' }, 'Empty takes them out of their series.')),
    h('div', { class: 'row' }, h('label', {}, 'Season', h('input', { type: 'number', name: 'season', min: '0', max: '999', value: String(e?.season ?? 1) })), h('label', {}, 'First episode', h('input', { type: 'number', name: 'from', min: '0', max: '9000', value: '1' }))),
    h('p', { class: 'quiet' }, 'They’re numbered in this order:'), h('ol', { class: 'chosen' }, list.map(v => h('li', {}, v.title))), h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Save'))))
}

// ---- the opening of an episode
export function introPanel(v, player) {
  if (v.deleted || !v.result || !mine(v) || !v.intro && !inSeries(v)) return ''
  const i = v.intro, put = body => attempt(() => api('PUT', `/api/videos/${v.id}/intro`, body)), now = () => Math.round(player.video.currentTime * 10) / 10, has = i && i.to > 0
  return [h('h2', {}, 'Opening'), h('p', { class: 'quiet' }, has ? `From ${clock(i.from)} to ${clock(i.to)}. A button to skip it shows while it plays.${i.own ? '' : ' Found by the sound it shares with other episodes.'}` : i ? 'It has none.' : 'None found. It’s looked for by the sound that episodes of a season share.'),
    h('div', { class: 'buttons' }, has ? h('button', { onclick: () => now() < i.to - 1 ? put({ from: now(), to: i.to }) : toast('It has to begin before it ends. Set the end first.') }, 'It begins at this moment') : '',
      h('button', { onclick: () => now() > (has ? i.from : 0) + 1 ? put({ from: has ? i.from : 0, to: now() }) : toast('Go to where it ends first.') }, 'It ends at this moment'), has ? h('button', { onclick: () => put({ from: 0, to: 0 }) }, 'It has none') : '', i?.own ? h('button', { onclick: () => put({}) }, 'Look for it again') : '')]
}

// ---- the hidden section
const passwordField = (label, name, hint) => h('label', {}, label, h('input', { type: 'password', name, autocomplete: 'off', required: true, minlength: '4', maxlength: '200' }), hint ? h('span', { class: 'hint' }, hint) : '')
const mayOpen = chosen => { const list = people.filter(p => p.name !== me.name && !kids.includes(p.name)); return list.length ? h('fieldset', { class: 'people' }, h('legend', {}, 'Who else may open it with the password'), list.map(p => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'may', value: p.name, checked: chosen.includes(p.name) }), p.shown))) : '' }
const twice = d => { if (d.get('password') !== d.get('again')) throw new Error('The two passwords aren’t the same.') }

export async function lock() {
  await attempt(() => api('POST', '/api/hidden/lock'))
  if (/^#\/(hidden|series\/[^/]+\/hidden)$/.test(location.hash) || videos.get(location.hash.match(/^#\/v\/([a-z0-9]+)/)?.[1])?.hidden) location.hash = '#/'
  listen()
}

export function hiddenPage(view) {
  document.title = 'Reelhouse' // the browser's history keeps titles
  if (view.querySelector('form.ask') && !hid?.open) return // someone may be typing
  if (!hid) return view.replaceChildren(h('div', { class: 'empty' }, h('h1', {}, 'There’s nothing here'), h('a', { href: '#/' }, 'Back to all videos')))
  const error = h('p', { class: 'error', role: 'alert' })
  const form = (title, f, ...inside) => { view.replaceChildren(h('form', { class: 'panel ask hiddenform', onsubmit: async e => {
    e.preventDefault()
    error.textContent = ''
    const button = e.target.querySelector('button.main')
    button.disabled = true
    try { await f(new FormData(e.target)); view.replaceChildren(); listen() } catch (x) { error.textContent = x.message; button.disabled = false; e.target.querySelector('input').select() }
  } }, h('h1', {}, title), ...inside)); view.querySelector('input').focus() }
  if (!hid.set) return form('A hidden section', d => { twice(d); return api('PUT', '/api/hidden', { password: d.get('password'), people: d.getAll('may') }) },
    h('p', { class: 'quiet' }, 'Videos in it are nowhere on this site until someone opens it with its own password: not in lists, search, albums, news or links, not for admins either.'), passwordField('Its password', 'password', 'Not the one you sign in with. It can’t be looked up later.'), passwordField('The same again', 'again'), mayOpen([]),
    h('p', { class: 'quiet' }, 'The files on the server’s drive aren’t encrypted: someone who can open its folders can find them.'), error, h('button', { class: 'main' }, 'Make it'))
  if (!hid.open) return form('Hidden', d => api('POST', '/api/hidden/open', { password: d.get('password') }), passwordField('Password', 'password'), error, h('button', { class: 'main' }, 'Open'))
  const words = document.getElementById('search').value.toLowerCase().split(/\s+/).filter(Boolean)
  const all = [...videos.values()].filter(v => v.hidden && !v.deleted), series = words.length ? new Map() : seriesOf(true)
  const list = all.filter(v => !series.has(v.episode?.key) && words.every(w => `${v.title} ${v.description}`.toLowerCase().includes(w))).sort((a, b) => b.added.localeCompare(a.added))
  view.replaceChildren(h('div', { class: 'bargroup' }, h('div', {}, h('h1', {}, 'Hidden'), h('p', { class: 'quiet' }, `${count(all.length)}. It locks when it isn’t used for 30 minutes.`)), h('div', { class: 'row' }, h('button', { onclick: () => document.getElementById('files').click() }, 'Upload here'), h('button', { onclick: change }, 'Password and people'))),
    list.length || series.size ? h('div', { class: 'grid' }, [...series.values()].map(seriesTile), list.map(tile)) : h('div', { class: 'empty' }, h('h2', {}, words.length ? 'Nothing matches that search' : 'Nothing in it yet'), h('p', { class: 'quiet' }, 'Upload videos here, or press Edit on a video of yours and put it in the hidden section.')))
}
function change() {
  dialog(h('form', { method: 'dialog', onsubmit: e => {
    e.preventDefault()
    const d = new FormData(e.target)
    attempt(async () => {
      if (d.get('password') || d.get('old')) twice(d)
      await api('PUT', '/api/hidden', { people: d.getAll('may'), ...(d.get('password') ? { password: d.get('password'), old: d.get('old') } : {}) })
      close(); toast(d.get('password') ? 'Saved. It’s locked everywhere else.' : 'Saved.'); load()
    })
  } }, h('h2', {}, 'Hidden section'), mayOpen(hid.people || []), h('details', {}, h('summary', {}, 'Change the password'), h('div', { class: 'inner' }, [['The password now', 'old'], ['New password', 'password'], ['The same again', 'again']].map(([t, n]) => { const f = passwordField(t, n); f.querySelector('input').required = false; return f }))),
    h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Save'))))
}

// ---- kids
export function kidsPage(view) {
  document.title = 'Kids · Reelhouse'
  const others = people.filter(p => p.name !== me.name), words = document.getElementById('search').value.toLowerCase().split(/\s+/).filter(Boolean)
  const list = [...videos.values()].filter(v => shows(v) && !v.hidden && words.every(w => v.title.toLowerCase().includes(w))).sort((a, b) => a.title.localeCompare(b.title, undefined, { numeric: true }))
  const total = h('h2'), tell = () => { total.textContent = `What they may watch (${list.filter(v => videos.get(v.id)?.kids).length} of ${list.length})` }
  tell()
  view.replaceChildren(h('div', { class: 'storage' }, h('h1', {}, 'Kids'), h('p', { class: 'quiet' }, 'A child sees only the videos you allow here, and the ones they upload themselves.'),
    h('form', { class: 'panel', onsubmit: e => { e.preventDefault(); const k = new FormData(e.target).getAll('kid'); attempt(async () => { await api('PUT', '/api/kids', { kids: k }); toast('Saved.'); load() }) } }, h('h2', {}, 'Who’s a child'),
      others.length ? [h('div', { class: 'names' }, others.map(p => h('label', { class: 'check' }, h('input', { type: 'checkbox', name: 'kid', value: p.name, checked: kids.includes(p.name) }), p.shown))), h('p', { class: 'hint' }, 'It does nothing for admins: they see everything.'), h('div', { class: 'buttons' }, h('button', { class: 'main' }, 'Save'))]
        : h('p', { class: 'quiet' }, 'Nobody else has opened Reelhouse yet. A child can be chosen once they have.')),
    h('section', { class: 'panel' }, total, list.length ? h('div', { class: 'allowed' }, list.map(v => h('label', { class: 'check pick' }, h('input', { type: 'checkbox', checked: !!v.kids, onchange: async e => { const box = e.target, x = await attempt(() => api('PATCH', `/api/videos/${v.id}`, { kids: box.checked })); if (x) videos.set(x.id, x); else box.checked = !box.checked; tell() } }),
      v.picture ? h('img', { src: `/media/${v.id}/picture.jpg?v=${v.picture}`, alt: '', loading: 'lazy' }) : h('i'), h('span', {}, v.title)))) : h('p', { class: 'quiet' }, 'No videos.'))))
}

// ---- subtitles in other languages
export function translations(v, can) {
  const s = v.subs, others = s.others || [], open = can.filter(c => c !== s.lang && !others.some(o => o.lang === c) && !(c === 'en' && s.own && can.length === 1))
  if (!others.length && (!open.length || !mine(v))) return ''
  const call = (method, lang) => attempt(() => api(method, `/api/videos/${v.id}/subtitles/${lang}`))
  const how = o => ({ ready: 'Ready', queued: 'Waiting for its turn', making: `Being made, ${Math.floor(o.percent || 0)}%`, failed: o.error })[o.status]
  return h('div', { class: 'langs' }, others.length ? h('ul', { class: 'chapters' }, others.map(o => h('li', {}, h('span', {}, h('b', {}, languageName(o.lang)), ' ', h('span', { class: o.status === 'failed' ? 'error' : 'quiet' }, how(o))), mine(v) ? h('span', { class: 'row' }, o.status === 'failed' ? h('button', { class: 'small', onclick: () => call('POST', o.lang) }, 'Try again') : '',
    h('button', { class: 'small', 'aria-label': `Remove the ${languageName(o.lang)} subtitles`, onclick: () => call('DELETE', o.lang) }, o.status === 'making' ? 'Stop' : 'Remove')) : ''))) : '',
  open.length && mine(v) ? h('div', { class: 'buttons' }, h('button', { onclick: () => dialog(h('form', { method: 'dialog', onsubmit: e => call('POST', new FormData(e.target).get('lang')) }, h('h2', {}, 'Subtitles in another language'), h('label', {}, 'Language', h('select', { name: 'lang' }, open.map(c => [languageName(c), c]).sort((a, b) => a[0].localeCompare(b[0])).map(([t, c]) => h('option', { value: c }, t)))),
    h('p', { class: 'quiet' }, can.length > 1 ? 'Your own server’s AI translates them. Nothing is sent to the internet.' : 'Only English for now: other languages need a local AI on the server.'), h('div', { class: 'buttons' }, cancel(), h('button', { class: 'main' }, 'Make them')))) }, 'In another language…')) : '')
}

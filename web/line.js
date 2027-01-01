// What's being converted and waits for it, videos that are here twice, and what didn't play for people.
import { h, clock, rate, qualityName } from './player.js'
import { api, attempt, toast, confirmThen, count, size, ago, mine, me, videos, link, load, night, hour, busy, making, codecs, doing, doingStreams, convertAgain } from './app.js'
import { each } from './more.js'

const small = (label, onclick, title) => h('button', { class: 'small', onclick, title }, label)
const MOST = 100 // rows of one list

// ---- the line
const bar = (label, percent) => { const b = h('div', { class: 'bar', role: 'progressbar', 'aria-valuemin': '0', 'aria-valuemax': '100', 'aria-valuenow': Math.floor(percent), 'aria-label': label }, h('div')); b.firstChild.style.width = percent + '%'; return b }
const all = (what, hidden, done) => attempt(async () => { const { n } = await api('POST', '/api/line', { do: what, hidden }); toast(done(n)) })

function job(v, detail, buttons, percent) {
  return h('div', { class: 'job', 'data-job': v.id }, h('p', { class: 'name' }, h('a', { href: link(v) }, v.title)), h('p', { class: 'detail' }, h('span', { class: 'codecs' }, codecs(v)), v.source ? h('br') : '', h('span', { class: 'now' }, detail)),
    h('div', { class: 'buttons' }, mine(v) ? buttons : ''), percent === undefined ? '' : bar(v.title, percent))
}
const section = (title, button, rows) => h('section', { class: 'panel' }, h('div', { class: 'bargroup' }, h('h2', {}, title), button), h('div', {}, rows.slice(0, MOST)), rows.length > MOST ? h('p', { class: 'quiet' }, `And ${rows.length - MOST} more.`) : '')

export function linePage(view, hidden) {
  document.title = hidden ? 'Reelhouse' : 'Conversions · Reelhouse'
  const here = [...videos.values()].filter(v => !!v.hidden === hidden && !v.deleted), own = l => l.filter(mine).length
  const now = here.filter(v => v.status === 'converting' || v.status === 'checking'), next = here.filter(v => v.status === 'queued').sort((a, b) => a.place - b.place)
  const wrong = here.filter(v => v.status === 'failed').sort((a, b) => b.added.localeCompare(a.added)), stopped = wrong.filter(v => v.error === 'Converting was stopped.' && mine(v) && (v.hasSource || v.clips))
  const copies = here.filter(making).sort((a, b) => a.streams.status.localeCompare(b.streams.status))
  const stop = v => small('Stop', () => attempt(() => api('POST', `/api/videos/${v.id}/stop`)))
  const again = v => v.hasSource || v.original ? small('Try again', () => convertAgain(v)) : v.clips ? small('Try again', () => attempt(() => api('POST', `/api/videos/${v.id}/convert`))) : ''
  const lists = [
    now.length + next.length ? section(`Converting${next.length ? `, ${next.length} waiting` : ''}`, own([...now, ...next]) > 1 ? h('button', { onclick: () => confirmThen('Stop all conversions?', 'The uploaded files are kept, so you can start them again here.', 'Stop all', () => all('stop', hidden, n => `${count(n)} stopped.`)) }, 'Stop all') : '',
      [...now.map(v => job(v, doing(v), v.status === 'converting' ? stop(v) : '', v.progress?.percent || 0)), ...next.map((v, i) => job(v, doing(v), [i || night ? small(night ? 'Do it now' : 'Do it next', () => attempt(() => api('POST', `/api/videos/${v.id}/first`)), 'Before the others') : '', stop(v)]))]) : '',
    copies.length ? section(`Smaller copies for ${count(copies.length)}`, own(copies) > 1 ? h('button', { onclick: () => confirmThen('Stop making these copies?', 'The videos play already, and go on doing that, in one size. Each video’s page can make its copies later.', 'Stop all', () => all('stop-copies', hidden, n => `Stopped for ${count(n)}.`)) }, 'Stop all') : '',
      copies.map(v => job(v, doingStreams(v), small('Stop', () => attempt(() => api('DELETE', `/api/videos/${v.id}/streams`))), v.streams.status === 'making' ? v.streams.progress?.percent || 0 : undefined))) : '',
    wrong.length ? section('Not converted', stopped.length > 1 ? h('button', { class: 'main', onclick: () => all('again', hidden, n => `${count(n)} in line again.`) }, `Try all ${stopped.length} stopped ones again`) : '', wrong.map(v => job(v, v.error, again(v)))) : '',
  ].filter(Boolean)
  if (!lists.length) lists.push(h('p', { class: 'quiet' }, 'Nothing is being converted or waiting.'))
  let page = view.querySelector(`.linepage[data-hidden="${hidden}"]`)
  if (!page) { // the choice below stays as it is when the lists change
    page = h('div', { class: 'storage linepage', 'data-hidden': String(hidden) }, h('h1', {}, hidden ? 'Conversions of hidden videos' : 'Conversions'), h('div', { class: 'storage lists' }), me.admin ? nightPanel() : '')
    view.replaceChildren(page)
  }
  page.querySelector('.lists').replaceChildren(...lists)
}

// lineMoved shows how far one is, without drawing the page again.
export function lineMoved(v, streams) {
  const e = document.querySelector(`.linepage [data-job="${v.id}"]`), b = e?.querySelector('.bar')
  if (!b) return
  const p = (streams ? v.streams.progress : v.progress)?.percent || 0
  e.querySelector('.now').textContent = streams ? doingStreams(v) : doing(v)
  b.firstChild.style.width = p + '%'; b.setAttribute('aria-valuenow', Math.floor(p))
}

function nightPanel() {
  const hours = (name, value) => h('select', { name, 'aria-label': name === 'from' ? 'From' : 'Until' }, Array.from({ length: 24 }, (_, i) => h('option', { value: String(i), selected: i === value }, hour(i))))
  const from = hours('from', night?.from ?? 22), to = hours('to', night?.to ?? 7), on = h('input', { type: 'checkbox', checked: !!night }), times = h('p', { class: 'row times', hidden: !night }, 'From', from, 'until', to)
  const save = async () => {
    times.hidden = !on.checked
    if (await attempt(async () => { await api('PUT', '/api/night', { night: on.checked ? { from: Number(from.value), to: Number(to.value) } : null }); return true })) { toast('Saved.'); load() }
  }
  on.onchange = from.onchange = to.onchange = save
  return h('section', { class: 'panel' }, h('h2', {}, 'When'), h('label', { class: 'check' }, on, h('span', {}, 'Only work at night', h('br'), h('span', { class: 'hint' }, 'Converting, smaller copies and subtitles then leave the server alone by day. New videos that need converting can be watched the next morning; “Do it now” makes an exception. One that’s under way is finished.'))), times)
}

// ---- here twice
const different = { // what someone said isn't the same, in this browser
  get all() { try { return JSON.parse(localStorage.different || '[]') } catch { return [] } },
  key: g => [...g.videos].sort().join(),
  add(g) { localStorage.different = JSON.stringify([...this.all, this.key(g)].slice(-500)) },
}
const pixels = v => v.result ? v.result.width * v.result.height : 0
// best comes first: the largest picture, then the most data, then the one that was here first.
const best = (a, b) => pixels(b) - pixels(a) || (b.result?.size || 0) - (a.result?.size || 0) || a.added.localeCompare(b.added)

export async function doublesPage(view, hidden) {
  document.title = hidden ? 'Reelhouse' : 'Duplicates · Reelhouse'
  const at = location.hash
  if (!view.querySelector('.doubles')) view.replaceChildren(h('p', { class: 'quiet' }, 'Comparing the videos…'))
  const x = await attempt(() => api('GET', '/api/doubles' + (hidden ? '?hidden=1' : '')))
  if (!x || location.hash !== at) return
  const redo = () => doublesPage(view, hidden), gone = new Set(different.all)
  const groups = x.groups.filter(g => !gone.has(different.key(g))).map(g => ({ ...g, list: g.videos.map(id => videos.get(id)).filter(Boolean).sort(best) })).filter(g => g.list.length > 1)
  const extra = g => g.list.slice(1).filter(mine), bytes = l => l.reduce((n, v) => n + (v.result?.size || v.source?.size || 0), 0)
  const drop = (list, title) => confirmThen(title, `${count(list.length)} ${list.length === 1 ? 'goes' : 'go'} to the trash, and can be put back from there. Their comments and places in albums go with them.`, 'Move to the trash',
    () => each(list, v => api('POST', `/api/videos/${v.id}/trash`), () => { toast(`${count(list.length)} moved to the trash.`); setTimeout(redo, 300) }))
  const same = groups.filter(g => g.same), spare = same.flatMap(extra)
  const card = (g, v, i) => h('article', {}, h('a', { class: 'shot', href: link(v), 'aria-label': `Watch “${v.title}”` }, v.picture ? h('img', { src: `/media/${v.id}/picture.jpg?v=${v.picture}`, alt: '', loading: 'lazy' }) : '', v.result ? h('span', { class: 'time' }, clock(v.result.duration)) : ''),
    h('h3', {}, h('a', { href: link(v) }, v.title)), h('p', {}, v.result ? [`${v.result.width} × ${v.result.height}`, v.result.bitrate ? rate(v.result.bitrate) : '', size(v.result.size)].filter(Boolean).join(' · ') : 'Not converted'),
    h('p', { class: 'quiet' }, [v.source ? `from ${v.source.video} ${qualityName(v.source)}` : '', `${v.ownerName || v.owner}, ${ago(v.added)}`, !!v.hidden !== hidden ? (v.hidden ? 'in the hidden section' : 'not hidden') : ''].filter(Boolean).join(' · ')),
    h('div', { class: 'row' }, g.list.some(o => o !== v && mine(o)) && v.result ? h('button', { class: i ? '' : 'main', onclick: () => drop(g.list.filter(o => o !== v && mine(o)), `Keep only “${v.title}”?`) }, 'Keep only this') : ''))
  view.replaceChildren(h('div', { class: 'storage doubles' }, h('h1', {}, hidden ? 'Duplicates of hidden videos' : 'Duplicates'),
    h('p', { class: 'quiet' }, groups.length ? 'The one with the largest picture comes first. Nothing is deleted unless you choose it.' : 'No video is here twice.', x.later ? ` ${count(x.later)} can’t be compared yet: their timeline pictures are still to be made.` : ''),
    spare.length > 1 ? h('div', { class: 'buttons' }, h('button', { onclick: () => drop(spare, `Keep one of each, and move ${count(spare.length)} to the trash?`) }, `Keep one of each exact copy (frees about ${size(bytes(spare))})…`)) : '',
    groups.map(g => h('section', { class: 'panel' }, h('div', { class: 'bargroup' }, h('h2', {}, g.same ? 'Exactly the same file' : 'Looks like the same film'), g.same ? '' : h('button', { class: 'small', onclick: () => { different.add(g); redo() } }, 'They’re different')), h('div', { class: 'twins' }, g.list.map((v, i) => card(g, v, i)))))))
}

// ---- what didn't play
export function troublePanel() {
  const box = h('div', { hidden: true })
  api('GET', '/api/trouble').then(list => {
    if (!list.length) return
    box.hidden = false
    box.append(h('section', { class: 'panel' }, h('h2', {}, 'Videos that didn’t play'), h('p', { class: 'quiet' }, 'The last times a player gave up, with what it tried. It helps to find out why.'),
      list.map(t => h('details', {}, h('summary', {}, `${t.title ? `“${t.title}”` : 'A deleted video'}: ${t.what}`, h('span', { class: 'hint' }, ` ${t.who}, ${new Date(t.when).toLocaleString(undefined, { dateStyle: 'medium', timeStyle: 'short' })}`)), h('pre', { class: 'steps' }, [t.browser, ...t.steps].join('\n'))))))
  }).catch(() => {})
  return box
}

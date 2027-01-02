// The statistics: what's watched, how much and how often. Never by whom: the server doesn't tell.
import { h } from './player.js'
import { api, attempt, count, size, ago, videos, link } from './app.js'

const periods = [['7', 'Last 7 days'], ['30', 'Last 30 days'], ['365', 'Last year']]
let period = '30'
const MOST = 20 // rows, until all are asked for

// lasted says how long, in the largest unit that fits.
const lasted = s => s >= 3600 ? (s / 3600).toFixed(s >= 36000 ? 0 : 1) + ' h' : s >= 60 ? Math.round(s / 60) + ' min' : Math.round(s) + ' s'
const noon = day => new Date(day + 'T12:00')
const short = d => d.toLocaleDateString(undefined, { day: 'numeric', month: 'short' })

// inWeeks puts seven days in one column, the last one ending today.
function inWeeks(days) {
  const out = []
  for (let end = days.length; end > 0; end -= 7) {
    const part = days.slice(Math.max(0, end - 7), end)
    out.unshift({ day: part[0].day, until: part.at(-1).day, seconds: part.reduce((n, d) => n + (d.seconds || 0), 0), views: part.reduce((n, d) => n + (d.views || 0), 0) })
  }
  return out
}

// scale chooses round steps for the axis: minutes for little, else hours.
function scale(top) {
  const unit = top > 5400 ? 3600 : 60, most = Math.max(top / unit, unit === 60 ? 10 : 2)
  const step = [1, 2, 5, 10, 15, 20, 30, 50, 100, 200, 500, 1000].find(s => most / s <= 4) || Math.ceil(most / 4)
  const n = Math.ceil(most / step)
  return { ticks: Array.from({ length: n + 1 }, (_, i) => i * step), max: n * step * unit, name: unit === 3600 ? 'h' : 'min' }
}

function chart(days, since) {
  // A year begins where the counting did, with eight weeks at least.
  const weekly = days.length > 60, list = weekly ? inWeeks(days).filter((d, i, all) => noon(d.until) >= since || i >= all.length - 8) : days, { ticks, max, name } = scale(Math.max(...list.map(d => d.seconds || 0)))
  const label = d => d.until && d.until !== d.day ? `${short(noon(d.day))} – ${short(noon(d.until))}` : noon(d.day).toLocaleDateString(undefined, { weekday: 'short', day: 'numeric', month: 'short' })
  const says = d => `${lasted(d.seconds || 0)}, ${d.views || 0} ${d.views === 1 ? 'view' : 'views'}`
  const tip = h('div', { class: 'tip', hidden: true })
  const show = (e, d, i) => {
    tip.replaceChildren(h('b', {}, lasted(d.seconds || 0)), h('span', {}, `${d.views || 0} ${d.views === 1 ? 'view' : 'views'}`), h('span', { class: 'hint' }, label(d)))
    tip.hidden = false
    const at = (i + 0.5) / list.length * 100
    tip.style.left = at + '%'; tip.style.translate = `${-Math.round(at)}% 0`
  }
  const hide = () => { tip.hidden = true }
  const every = Math.ceil(list.length / (innerWidth < 600 ? 4 : 8)), last = list.length - 1
  const column = (d, i) => {
    const fill = h('i'); fill.style.height = (d.seconds || 0) / max * 100 + '%'
    return h('div', { class: 'column', onpointerenter: e => show(e, d, i), onpointerdown: e => show(e, d, i) }, fill)
  }
  const lines = ticks.map(t => { const e = h('span', {}, h('em', {}, t === ticks.at(-1) ? `${t} ${name}` : String(t))); e.style.bottom = t / ticks.at(-1) * 100 + '%'; return e })
  const plot = h('div', { class: 'plot', role: 'img', 'aria-label': `Time watched per ${weekly ? 'week' : 'day'}. The numbers are in the table below.`, onpointerleave: hide }, lines, h('div', { class: 'columns' }, list.map(column)), tip)
  const under = h('div', { class: 'under', 'aria-hidden': 'true' }, list.map((d, i) => { if ((last - i) % every) return ''; const e = h('span', {}, short(noon(d.until || d.day))); e.style.left = (i + 0.5) / list.length * 100 + '%'; return e }))
  const some = list.filter(d => d.seconds || d.views).reverse()
  return [h('h2', {}, `Time watched per ${weekly ? 'week' : 'day'}`), h('div', { class: 'chart' }, plot, under),
    some.length ? h('details', {}, h('summary', {}, 'As a table'), table([weekly ? 'Week' : 'Day', 'Watched', 'Views'], some.map(d => h('tr', {}, h('th', { scope: 'row' }, label(d)), h('td', {}, lasted(d.seconds || 0)), h('td', {}, String(d.views || 0)))))) : '']
}

const table = (heads, body) => h('div', { class: 'tablebox' }, h('table', {}, h('thead', {}, h('tr', {}, heads.map(t => h('th', { scope: 'col' }, t)))), h('tbody', {}, body)))

// some shows the first rows, and the others when asked.
function some(heads, rows) {
  const box = h('div', {}, table(heads, rows.slice(0, MOST)))
  if (rows.length > MOST) box.append(h('div', { class: 'buttons' }, h('button', { onclick: () => box.replaceChildren(table(heads, rows)) }, `Show all ${rows.length}`)))
  return box
}

const bytes = v => (v.result?.size || 0) + (v.hasSource ? v.source?.size || 0 : 0) + (v.streams?.status === 'ready' ? v.streams.size || 0 : 0) + (v.original?.size || 0)

export async function statisticsPage(view, hidden) {
  document.title = hidden ? 'Reelhouse' : 'Statistics · Reelhouse'
  const at = location.hash, asked = period
  if (!view.querySelector('.statistics')) view.replaceChildren(h('p', { class: 'quiet' }, 'Counting…'))
  const x = await attempt(() => api('GET', `/api/statistics?days=${asked}${hidden ? '&hidden=1' : ''}`))
  if (!x || location.hash !== at || asked !== period) return
  const list = x.videos.map(s => ({ views: 0, links: 0, finished: 0, seconds: 0, ...s, v: videos.get(s.id) })).filter(s => s.v)
  const seen = list.filter(s => s.views || s.links).sort((a, b) => b.views + b.links - a.views - a.links || b.seconds - a.seconds)
  const never = list.filter(s => !s.before).sort((a, b) => bytes(b.v) - bytes(a.v))
  const all = x.days.reduce((n, d) => ({ seconds: n.seconds + (d.seconds || 0), views: n.views + (d.views || 0), links: n.links + (d.links || 0) }), { seconds: 0, views: 0, links: 0 })
  const since = new Date(x.since), young = noon(x.days[0].day) < since
  const title = s => h('th', { scope: 'row' }, h('a', { href: link(s.v) }, s.v.title))
  const tile = (name, value) => h('div', {}, h('span', { class: 'hint' }, name), h('b', {}, value))
  const pick = h('select', { 'aria-label': 'Period', onchange: e => { period = e.target.value; statisticsPage(view, hidden) } }, periods.map(([n, t]) => h('option', { value: n, selected: n === period }, t)))
  view.replaceChildren(h('div', { class: 'storage statistics' }, h('div', { class: 'bargroup' }, h('h1', {}, hidden ? 'Statistics of hidden videos' : 'Statistics'), pick),
    h('p', { class: 'quiet' }, `How much is watched, not by whom.${young ? ` Counting began on ${since.toLocaleDateString(undefined, { dateStyle: 'long' })}.` : ''}`),
    h('div', { class: 'tiles' }, tile('Time watched', lasted(all.seconds)), tile('Views', String(all.views)), tile('Videos watched', String(seen.length)), all.links ? tile('Plays through links', String(all.links)) : ''),
    h('section', { class: 'panel' }, all.seconds ? chart(x.days, since) : [h('h2', {}, 'Time watched'), h('p', { class: 'quiet' }, 'Nothing was watched in this period yet.')]),
    seen.length ? h('section', { class: 'panel' }, h('h2', {}, 'Most watched'), some(['Video', 'Views', 'People', 'Finished', 'Time'], seen.map(s => h('tr', {}, title(s), h('td', {}, String(s.views), s.links ? [h('br'), h('span', { class: 'hint' }, `+ ${s.links} by link`)] : ''), h('td', {}, String(s.people)), h('td', {}, s.views ? String(s.finished) : '–'), h('td', {}, s.seconds ? lasted(s.seconds) : '–')))),
      h('p', { class: 'hint' }, 'Ten seconds or more is a view, and going on later belongs to the same one. Finished is how often it was watched to the end. Plays by link are only counted, not timed.')) : '',
    never.length ? h('section', { class: 'panel' }, h('h2', {}, `Never watched: ${count(never.length)}, ${size(never.reduce((n, s) => n + bytes(s.v), 0))}`), h('p', { class: 'quiet' }, `The largest first. Before ${since.toLocaleDateString(undefined, { dateStyle: 'medium' })} only the last time of each person was kept, so an older video may have been watched after all.`),
      some(['Video', 'Size', 'Added'], never.map(s => h('tr', {}, title(s), h('td', {}, size(bytes(s.v))), h('td', {}, ago(s.v.added)))))) : ''))
}

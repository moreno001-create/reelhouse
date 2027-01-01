// Stats for nerds: how the video that's open is being played, on top of it.
import { h, rate, clock } from './player.js'

const mb = n => n >= 1e6 ? (n / 1e6).toFixed(1) + ' MB' : Math.round(n / 1e3) + ' kB'
const size = (w, hh, fps) => w ? `${w}×${hh}${fps ? '@' + Math.round(fps) : ''}` : ''
// The names people know, for what a list of qualities calls avc1.640028 and mp4a.40.2.
const known = { avc1: 'H.264', avc3: 'H.264', hvc1: 'HEVC', hev1: 'HEVC', av01: 'AV1', vp09: 'VP9', mp4a: 'AAC' }
const codec = c => c ? `${known[c.split('.')[0]] || ''} (${c})`.trim() : ''
const about = i => [i.video && [i.video, i.profile, i.hdr].filter(Boolean).join(' '), size(i.width, i.height, i.fps), i.audio, i.bitrate && rate(i.bitrate), i.size && mb(i.size)].filter(Boolean).join(', ')

// Stats is the panel. It belongs to one player, and follows it from video to video.
export class Stats {
  constructor(player) {
    this.player = player
    this.rows = h('dl')
    this.panel = h('div', { class: 'stats', role: 'region', 'aria-label': 'Stats for nerds', hidden: true },
      h('button', { type: 'button', class: 'shut', 'aria-label': 'Close the stats', onclick: () => this.toggle() }, '✕'), this.rows)
    this.lines = {}
    this.got = 0 // bytes that came in since the last look
  }

  get open() { return !this.panel.hidden }

  toggle() {
    this.panel.hidden = this.open
    clearInterval(this.timer)
    if (this.open) { this.got = 0; this.look(); this.timer = setInterval(() => this.look(), 500) }
  }

  stop() { clearInterval(this.timer); this.panel.hidden = true }

  // arrived is called with every piece hls.js downloads.
  arrived(bytes) { this.got += bytes }

  // fresh is for another video: its numbers start over.
  fresh() { this.got = 0; for (const l of Object.values(this.lines)) if (l.past) l.past.length = 0 }

  // say writes one line. past draws how a number went over the last minute; a line without words isn't shown.
  say(name, words, past) {
    let l = this.lines[name]
    if (!l) {
      l = this.lines[name] = { words: h('span') }
      if (past !== undefined) { l.past = []; l.graph = h('canvas', { width: 120, height: 14, 'aria-hidden': 'true' }) }
      l.dt = h('dt', {}, name); l.dd = h('dd', {}, l.graph, l.words)
      this.rows.append(l.dt, l.dd)
    }
    l.dt.hidden = l.dd.hidden = !words
    if (l.words.textContent !== words) l.words.textContent = words
    if (!l.past || !words) return
    l.past.push(past)
    if (l.past.length > 120) l.past.shift()
    const c = l.graph.getContext('2d'), top = Math.max(...l.past) || 1
    c.clearRect(0, 0, 120, 14)
    c.fillStyle = '#f3c25b'
    l.past.forEach((n, i) => { const high = Math.round(n / top * 14); c.fillRect(120 - l.past.length + i, 14 - high, 1, high) })
  }

  look() {
    const { video, hls, v } = this.player
    if (!v) return
    const s = v.streams?.status === 'ready' ? v.streams : null, r = v.result || {}
    // The quality that's shown, by its size: hls.js may already have another one ready.
    const shown = q => q.width === video.videoWidth && q.height === video.videoHeight
    const level = hls && (hls.levels.find(shown) || hls.levels[hls.currentLevel]), original = this.player.original && v.original, streaming = !!hls || /\/hls\//.test(video.currentSrc)
    const seen = video.getVideoPlaybackQuality?.()
    const best = s?.qualities.length && streaming ? s.qualities.reduce((a, b) => b.width * b.height > a.width * a.height ? b : a) : original || r
    let ahead = 0
    for (let i = 0; i < video.buffered.length; i++) if (video.buffered.start(i) <= video.currentTime + 0.1 && video.buffered.end(i) > video.currentTime) ahead = video.buffered.end(i) - video.currentTime
    const now = s && streaming && s.qualities.find(q => level ? level.url[0].endsWith('/' + q.file) : shown(q))

    this.say('Video', v.id)
    this.say('Player', `${video.clientWidth}×${video.clientHeight}` + (devicePixelRatio !== 1 ? ` (×${Number(devicePixelRatio.toFixed(2))} pixels)` : ''))
    this.say('Frames', seen ? `${seen.droppedVideoFrames} dropped of ${seen.totalVideoFrames}` : '')
    this.say('Now / best', [size(video.videoWidth, video.videoHeight, level?.frameRate || r.fps), size(best.width, best.height, r.fps)].filter(Boolean).join(' / '))
    this.say('Playing', original ? 'The original quality (MP4)' : !streaming ? 'The whole file (MP4)' : hls ? 'Streaming (HLS, hls.js)' : 'Streaming (HLS, by the browser)')
    this.say('Codecs', level?.videoCodec ? [codec(level.videoCodec), r.audio && codec(level.audioCodec)].filter(Boolean).join(' / ') : original ? [`${original.video} (${original.type.match(/"(.*)"/)?.[1]})`, original.hdr, r.audio].filter(Boolean).join(' / ') : [[r.video, r.profile].filter(Boolean).join(' '), r.audio].filter(Boolean).join(' / '))
    this.say('Bitrate', now?.bitrate ? rate(now.bitrate) : !streaming && (original || r).bitrate ? rate((original || r).bitrate) : '')
    this.say('Volume', !r.audio ? 'No sound' : video.muted ? 'Muted' : Math.round(video.volume * 100) + '%')
    this.say('Speed', video.playbackRate !== 1 ? video.playbackRate + '×' : '')
    const fast = hls?.bandwidthEstimate
    this.say('Connection', fast > 0 ? rate(fast) : '', fast || 0)
    this.say('Network', hls ? mb(this.got) : '', this.got)
    this.say('Buffer', ahead.toFixed(1) + ' s', ahead)
    this.say('Place', `${clock(video.currentTime)} of ${clock(video.duration || r.duration)}`)
    this.say('Uploaded as', v.source ? about(v.source) : '')
    this.say('Converted to', v.result ? about(r) : '')
    this.got = 0
  }
}

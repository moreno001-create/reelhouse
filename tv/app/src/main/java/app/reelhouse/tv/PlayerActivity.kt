package app.reelhouse.tv

import android.app.Activity
import android.app.AlertDialog
import android.graphics.Color
import android.graphics.drawable.GradientDrawable
import android.media.MediaCodecList
import android.media.MediaFormat
import android.net.Uri
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.os.SystemClock
import android.view.Gravity
import android.view.KeyEvent
import android.view.View
import android.view.WindowManager
import android.widget.FrameLayout
import android.widget.LinearLayout
import android.widget.TextView
import androidx.annotation.OptIn
import androidx.media3.common.AudioAttributes
import androidx.media3.common.C
import androidx.media3.common.MediaItem
import androidx.media3.common.MimeTypes
import androidx.media3.common.PlaybackException
import androidx.media3.common.Player
import androidx.media3.common.TrackSelectionOverride
import androidx.media3.common.util.UnstableApi
import androidx.media3.datasource.DefaultHttpDataSource
import androidx.media3.exoplayer.ExoPlayer
import androidx.media3.exoplayer.source.DefaultMediaSourceFactory
import androidx.media3.ui.PlayerView
import java.util.Locale
import kotlin.math.abs

/** Plays a video, and the ones after it. The remote: OK pauses, left and right jump, down goes to the buttons. */
@OptIn(UnstableApi::class)
class PlayerActivity : Activity() {
    private enum class From { ORIGINAL, STREAM, FILE }

    private val main = Handler(Looper.getMainLooper())
    private lateinit var player: ExoPlayer
    private lateinit var video: Video
    private var queue = listOf<Video>()
    private var from = From.STREAM
    private var tried = mutableSetOf<From>()
    private var quality = 0 // the height someone chose, 0 for what the connection takes
    private var words: String? = null // the language of the subtitles

    private lateinit var root: FrameLayout // has the focus when no button does: else Android gives it to the first one
    private lateinit var controls: LinearLayout
    private lateinit var screen: PlayerView
    private lateinit var title: TextView
    private lateinit var time: TextView
    private lateinit var bar: FrameLayout
    private lateinit var told: TextView
    private lateinit var skip: TextView
    private lateinit var nextButton: TextView
    private lateinit var wordsButton: TextView
    private lateinit var buttons: LinearLayout

    private var watched = 0.0
    private var playingSince = 0L
    private var noted = 0L
    private var seekTo = -1L
    private var nextIn = 0

    override fun onCreate(saved: Bundle?) {
        super.onCreate(saved)
        Server.open(this)
        val lib = Server.library
        val first = lib?.byId?.get(saved?.getString("id") ?: intent.getStringExtra("id"))
        if (lib == null || first == null) return finish()
        queue = (intent.getStringArrayExtra("queue") ?: emptyArray()).mapNotNull { lib.byId[it] }
        words = getPreferences(MODE_PRIVATE).getString("words", null)
        window.addFlags(WindowManager.LayoutParams.FLAG_KEEP_SCREEN_ON)
        val http = DefaultHttpDataSource.Factory().setDefaultRequestProperties(mapOf("Authorization" to "Bearer " + Server.key))
        player = ExoPlayer.Builder(this).setMediaSourceFactory(DefaultMediaSourceFactory(http))
            .setAudioAttributes(AudioAttributes.Builder().setUsage(C.USAGE_MEDIA).setContentType(C.AUDIO_CONTENT_TYPE_MOVIE).build(), true).build()
        player.addListener(object : Player.Listener {
            override fun onIsPlayingChanged(on: Boolean) { count(); if (!on) note() else told.visibility = View.GONE; update() }
            override fun onPlaybackStateChanged(state: Int) { if (state == Player.STATE_ENDED) ended() }
            override fun onPlayerError(e: PlaybackException) = failed(e)
        })
        look()
        open(first, intent.getBooleanExtra("start", false) && saved == null)
        main.post(tick)
    }

    override fun onSaveInstanceState(out: Bundle) { super.onSaveInstanceState(out); if (::video.isInitialized) out.putString("id", video.id) }

    // ---- the screen

    private fun look() {
        title = text("", 22f, bold = true)
        time = text("", 15f)
        bar = FrameLayout(this).apply {
            background = round(0x66FFFFFF, 3)
            addView(View(context).apply { background = round(0x88FFFFFF.toInt(), 3) }, FrameLayout.LayoutParams(0, FILL))
            addView(View(context).apply { background = round(ACCENT, 3) }, FrameLayout.LayoutParams(0, FILL))
        }
        wordsButton = button("Subtitles") { chooseWords() }
        nextButton = button("Next video") { next()?.let { note(); open(it, false) } }
        buttons = row(button("From the beginning") { player.seekTo(0); player.play(); show(false) }, wordsButton, button("Quality") { chooseQuality() }, button("Speed") { chooseSpeed() }, nextButton, gap = 10)
        controls = column(title, bar, time, buttons, gap = 10).apply {
            setPadding(dp(48), dp(60), dp(48), dp(32))
            background = GradientDrawable(GradientDrawable.Orientation.BOTTOM_TOP, intArrayOf(0xE6000000.toInt(), Color.TRANSPARENT))
            visibility = View.GONE
        }
        (bar.layoutParams as LinearLayout.LayoutParams).apply { width = FILL; height = dp(6) }
        told = text("", 18f).apply { background = round(0xE6162532.toInt()); setPadding(dp(20), dp(14), dp(20), dp(14)); visibility = View.GONE }
        skip = button("Skip the opening") { video.intro?.let { seek((it.second * 1000).toLong()) } }.apply { visibility = View.GONE }
        root = FrameLayout(this).apply {
            isFocusable = true; isFocusableInTouchMode = true; defaultFocusHighlightEnabled = false
            setBackgroundColor(Color.BLACK)
            screen = PlayerView(context).apply { useController = false; player = this@PlayerActivity.player; isFocusable = false; setShowBuffering(PlayerView.SHOW_BUFFERING_WHEN_PLAYING) }
            addView(screen, FrameLayout.LayoutParams(FILL, FILL))
            addView(controls, FrameLayout.LayoutParams(FILL, WRAP, Gravity.BOTTOM))
            addView(skip, FrameLayout.LayoutParams(WRAP, WRAP, Gravity.BOTTOM or Gravity.END).apply { setMargins(0, 0, dp(48), dp(40)) })
            addView(told, FrameLayout.LayoutParams(WRAP, WRAP, Gravity.CENTER))
        }
        setContentView(root)
        root.requestFocus()
    }

    private val hide = Runnable { if (player.isPlaying) show(false) }

    private fun show(on: Boolean, focus: Boolean = false) {
        main.removeCallbacks(hide)
        if (!on) root.requestFocus()
        controls.visibility = if (on) View.VISIBLE else View.GONE
        if (on) { if (focus) buttons.getChildAt(0).requestFocus(); main.postDelayed(hide, if (focus) 8000 else 4000) }
        update()
    }

    private fun update() {
        val at = if (seekTo >= 0) seekTo else player.currentPosition
        val of = player.duration.takeIf { it != C.TIME_UNSET && it > 0 } ?: (video.duration * 1000).toLong()
        // The subtitles go above the controls.
        screen.subtitleView?.translationY = if (controls.visibility == View.VISIBLE) dp(60) - controls.height.toFloat() else 0f
        if (controls.visibility == View.VISIBLE) {
            val w = bar.width
            fun part(i: Int, ms: Long) { bar.getChildAt(i).apply { val n = if (of > 0) (w * ms.coerceIn(0, of) / of).toInt() else 0; if (layoutParams.width != n) { layoutParams.width = n; requestLayout() } } }
            part(0, player.bufferedPosition); part(1, at)
            val now = player.videoSize.let { s -> size(s.width, s.height) }
            time.text = listOf((if (player.playWhenReady) "" else "Paused  ") + clock(at / 1000.0) + " / " + clock(of / 1000.0), now, if (from == From.ORIGINAL) "Original" else "").filter { it.isNotEmpty() }.joinToString("   ·   ")
        }
        val intro = video.intro
        val offer = intro != null && at / 1000.0 >= intro.first && at / 1000.0 < intro.second - 2 && controls.visibility != View.VISIBLE
        if (offer != (skip.visibility == View.VISIBLE)) { if (!offer && skip.hasFocus()) root.requestFocus(); skip.visibility = if (offer) View.VISIBLE else View.GONE; if (offer) skip.requestFocus() }
    }

    private val tick = object : Runnable {
        override fun run() {
            count()
            if (SystemClock.elapsedRealtime() - noted > 10_000 && player.isPlaying) note()
            update()
            main.postDelayed(this, 500)
        }
    }

    // ---- what plays

    private fun open(v: Video, start: Boolean) {
        video = v; watched = 0.0; tried.clear(); quality = 0; seekTo = -1; stopNext()
        title.text = v.title
        nextButton.visibility = if (next() == null) View.GONE else View.VISIBLE
        wordsButton.visibility = if (v.words.isEmpty()) View.GONE else View.VISIBLE
        val p = Server.library?.places?.get(v.id)
        play(if (v.streams != null) From.STREAM else From.FILE, if (start || p == null || p.done) 0 else (p.at * 1000).toLong())
        player.play()
        show(true)
    }

    private fun play(what: From, at: Long) {
        from = what; tried.add(what)
        val item = MediaItem.Builder().setUri(when (what) { From.ORIGINAL -> video.originalUrl; From.STREAM -> video.streamUrl; From.FILE -> video.fileUrl })
            .setSubtitleConfigurations(video.words.map { w ->
                MediaItem.SubtitleConfiguration.Builder(Uri.parse(video.url(w.path))).setMimeType(MimeTypes.TEXT_VTT).setLanguage(w.lang).setLabel(name(w.lang)).setId(w.lang).build()
            }).build()
        applyWords()
        player.trackSelectionParameters = player.trackSelectionParameters.buildUpon().clearOverridesOfType(C.TRACK_TYPE_VIDEO).build()
        player.setMediaItem(item, at)
        player.prepare()
    }

    private fun next() = queue.getOrNull(queue.indexOfFirst { it.id == video.id } + 1)?.takeIf { queue.any { q -> q.id == video.id } }

    private fun failed(e: PlaybackException) {
        val at = player.currentPosition
        note()
        // Something else of the same video may still play: a stream is made anew, or the TV can't show the original.
        val other = when {
            e.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_FAILED || e.errorCode == PlaybackException.ERROR_CODE_IO_NETWORK_CONNECTION_TIMEOUT -> null
            From.STREAM !in tried && video.streams != null -> From.STREAM
            From.FILE !in tried -> From.FILE
            else -> null
        }
        if (other != null) { play(other, at); return }
        tell(if (e.errorCode in 2000..2999) "The video can't be reached. Press OK to try again." else "This TV can't play the video. Press OK to try again.")
    }

    private fun tell(s: String) { told.text = s; told.visibility = View.VISIBLE }

    private fun ended() {
        count(); note()
        val n = next() ?: return finish()
        nextIn = 8
        main.post(object : Runnable {
            override fun run() {
                if (nextIn <= 0) return
                tell("Next: ${n.title}\nin $nextIn s. OK plays it now, Back stops.")
                main.postDelayed({ if (nextIn > 0 && --nextIn == 0) open(n, false) else run() }, 1000)
            }
        })
    }

    private fun stopNext() { nextIn = 0; told.visibility = View.GONE }

    // ---- how far it is

    private fun count() {
        val now = SystemClock.elapsedRealtime()
        if (playingSince > 0) watched += (now - playingSince) / 1000.0
        playingSince = if (player.isPlaying) now else 0
    }

    private fun note() {
        if (!::video.isInitialized) return
        noted = SystemClock.elapsedRealtime()
        val at = player.currentPosition / 1000.0
        if (watched < 1 && player.playbackState != Player.STATE_ENDED) return
        Server.place(video.id, at, watched)
        watched = 0.0
    }

    // ---- the remote

    private val jump = Runnable { if (seekTo >= 0) { val to = seekTo; seekTo = -1; player.seekTo(to); show(true) } }

    private fun seek(ms: Long) { seekTo = -1; player.seekTo(ms); show(true) }

    /** Jumps add up while a key is held, in bigger steps, and the video follows when it's let go. */
    private fun move(way: Int, held: Int) {
        val of = player.duration.takeIf { it != C.TIME_UNSET } ?: return
        val step = if (held < 8) 10_000L else if (held < 25) 30_000L else 120_000L
        seekTo = ((if (seekTo >= 0) seekTo else player.currentPosition) + way * step).coerceIn(0, (of - 1000).coerceAtLeast(0))
        main.removeCallbacks(jump); main.postDelayed(jump, 450)
        show(true)
    }

    private fun press() {
        when {
            nextIn > 0 -> next()?.let { open(it, false) }
            player.playerError != null -> { tell("Trying again…"); tried.clear(); tried.add(from); player.prepare(); player.play() }
            player.isPlaying || player.playWhenReady -> { player.pause(); show(true) }
            else -> { player.play(); show(true) }
        }
    }

    override fun dispatchKeyEvent(e: KeyEvent): Boolean {
        if (!::video.isInitialized) return super.dispatchKeyEvent(e)
        val chosen = buttons.hasFocus() || skip.hasFocus()
        val down = e.action == KeyEvent.ACTION_DOWN
        when (e.keyCode) {
            KeyEvent.KEYCODE_DPAD_CENTER, KeyEvent.KEYCODE_ENTER, KeyEvent.KEYCODE_NUMPAD_ENTER -> if (!chosen || nextIn > 0) { if (down && e.repeatCount == 0) press(); return true }
            KeyEvent.KEYCODE_MEDIA_PLAY_PAUSE, KeyEvent.KEYCODE_SPACE -> { if (down && e.repeatCount == 0) press(); return true }
            KeyEvent.KEYCODE_MEDIA_PLAY -> { if (down) { player.play(); show(true) }; return true }
            KeyEvent.KEYCODE_MEDIA_PAUSE, KeyEvent.KEYCODE_MEDIA_STOP -> { if (down) { player.pause(); show(true) }; return true }
            KeyEvent.KEYCODE_MEDIA_NEXT -> { if (down) next()?.let { note(); open(it, false) }; return true }
            KeyEvent.KEYCODE_MEDIA_FAST_FORWARD, KeyEvent.KEYCODE_MEDIA_REWIND -> { if (down) move(if (e.keyCode == KeyEvent.KEYCODE_MEDIA_REWIND) -1 else 1, e.repeatCount); return true }
            KeyEvent.KEYCODE_DPAD_LEFT, KeyEvent.KEYCODE_DPAD_RIGHT -> if (!buttons.hasFocus()) { if (down) move(if (e.keyCode == KeyEvent.KEYCODE_DPAD_LEFT) -1 else 1, e.repeatCount); return true }
            KeyEvent.KEYCODE_DPAD_DOWN, KeyEvent.KEYCODE_MENU -> if (!buttons.hasFocus()) { if (down) show(true, true); return true }
            KeyEvent.KEYCODE_DPAD_UP -> { if (down) { root.requestFocus(); show(true) }; return true }
        }
        if (down && buttons.hasFocus()) { main.removeCallbacks(hide); main.postDelayed(hide, 8000) }
        return super.dispatchKeyEvent(e)
    }

    @Deprecated("The app targets a version that still uses it")
    override fun onBackPressed() {
        when {
            nextIn > 0 -> finish()
            controls.visibility == View.VISIBLE && player.isPlaying -> show(false)
            else -> finish()
        }
    }

    // ---- choices

    private fun choose(name: String, items: List<String>, now: Int, done: (Int) -> Unit) {
        main.removeCallbacks(hide)
        AlertDialog.Builder(this).setTitle(name).setSingleChoiceItems(items.toTypedArray(), now) { d, i -> d.dismiss(); done(i) }
            .setOnDismissListener { show(true, true) }.show().window?.setBackgroundDrawable(round(CARD, 12))
    }

    private fun name(lang: String) = if (lang == "und") "On" else Locale.forLanguageTag(lang).getDisplayLanguage(Locale.getDefault()).replaceFirstChar { it.uppercase() }.ifEmpty { "Subtitles" }

    private fun applyWords() {
        val lang = words?.takeIf { w -> video.words.any { it.lang == w } }
        player.trackSelectionParameters = player.trackSelectionParameters.buildUpon().setTrackTypeDisabled(C.TRACK_TYPE_TEXT, lang == null).setPreferredTextLanguage(lang).setSelectUndeterminedTextLanguage(lang == "und").build()
    }

    private fun chooseWords() = choose("Subtitles", listOf("Off") + video.words.map { name(it.lang) }, video.words.indexOfFirst { it.lang == words } + 1) { i ->
        words = if (i == 0) null else video.words[i - 1].lang
        getPreferences(MODE_PRIVATE).edit().putString("words", words).apply()
        applyWords()
    }

    private fun chooseSpeed() {
        val speeds = listOf(0.5f, 0.75f, 1f, 1.25f, 1.5f, 2f)
        choose("Speed", speeds.map { if (it == 1f) "Normal" else "$it×" }, speeds.indexOfFirst { abs(it - player.playbackParameters.speed) < .01 }) { player.setPlaybackSpeed(speeds[it]) }
    }

    private fun chooseQuality() {
        val at = player.currentPosition
        val groups = player.currentTracks.groups.filter { it.type == C.TRACK_TYPE_VIDEO }
        val tracks = if (from != From.STREAM) emptyList() else groups.flatMap { g -> (0 until g.length).filter { g.isTrackSupported(it) }.map { g to it } }
            .map { (g, i) -> Triple(g.getTrackFormat(i).let { minOf(it.width, it.height) }, g, i) }.sortedByDescending { it.first }
        val items = mutableListOf<Pair<String, () -> Unit>>()
        var now = 0
        if (video.streams != null) items += "Automatic" to {
            quality = 0
            if (from != From.STREAM) play(From.STREAM, at)
            else player.trackSelectionParameters = player.trackSelectionParameters.buildUpon().clearOverridesOfType(C.TRACK_TYPE_VIDEO).build()
        }
        for ((h, g, i) in tracks) {
            if (quality == h) now = items.size
            items += g.getTrackFormat(i).let { size(it.width, it.height) } to { quality = h; player.trackSelectionParameters = player.trackSelectionParameters.buildUpon().setOverrideForType(TrackSelectionOverride(g.mediaTrackGroup, i)).build() }
        }
        if (video.streams == null) { if (from == From.FILE) now = items.size; items += video.size to { play(From.FILE, at) } }
        if (playsOriginal()) { if (from == From.ORIGINAL) now = items.size; items += "Original (${video.originalName})" to { tried.clear(); play(From.ORIGINAL, at) } }
        choose("Quality", items.map { it.first }, now) { if (it != now) items[it].second() }
    }

    /** Whether this TV has a decoder for the original, at its size. */
    private fun playsOriginal(): Boolean {
        val type = video.originalType ?: return false
        val mime = if ("av01" in type) MediaFormat.MIMETYPE_VIDEO_AV1 else if ("hvc1" in type || "hev1" in type) MediaFormat.MIMETYPE_VIDEO_HEVC else return false
        return MediaCodecList(MediaCodecList.REGULAR_CODECS).codecInfos.any { c ->
            !c.isEncoder && mime in c.supportedTypes && c.getCapabilitiesForType(mime).videoCapabilities?.let { it.isSizeSupported(video.originalWidth, video.originalHeight) || it.isSizeSupported(video.originalHeight, video.originalWidth) } == true
        }
    }

    override fun onStop() {
        super.onStop()
        if (!::player.isInitialized) return
        count(); player.pause(); note(); stopNext()
    }

    override fun onDestroy() {
        main.removeCallbacksAndMessages(null)
        if (::player.isInitialized) player.release()
        super.onDestroy()
    }
}

package app.reelhouse.tv

import android.content.Context
import android.content.SharedPreferences
import android.os.Handler
import android.os.Looper
import org.json.JSONArray
import org.json.JSONObject
import java.io.IOException
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.Executors
import kotlin.math.abs

class Problem(val code: Int, message: String) : IOException(message)

data class Words(val lang: String, val path: String)
data class Mark(val at: Double, val title: String)
data class Place(val at: Double, val of: Double, val done: Boolean, val at_: String)

class Video(j: JSONObject) {
    val id: String = j.getString("id")
    val title: String = j.optString("title")
    val description: String = j.optString("description")
    val picture = j.optInt("picture")
    private val result = j.optJSONObject("result") ?: JSONObject()
    val duration = result.optDouble("duration", 0.0)
    val size = size(result.optInt("width"), result.optInt("height"))
    val streams: String? = j.optJSONObject("streams")?.takeIf { it.optString("status") == "ready" }?.optString("version")?.ifEmpty { null }
    private val original = j.optJSONObject("original")
    val originalType: String? = original?.optString("type")
    val originalName = original?.let { o ->
        listOf(size(o.optInt("width"), o.optInt("height")), o.optString("video"), o.optString("hdr")).filter { it.isNotEmpty() }.joinToString(" ")
    } ?: ""
    val originalWidth = original?.optInt("width") ?: 0
    val originalHeight = original?.optInt("height") ?: 0
    private val originalVersion = original?.optString("version") ?: ""
    val words: List<Words> = j.optJSONObject("subs")?.takeIf { it.optString("status") == "ready" }?.let { s ->
        listOf(Words(s.optString("lang").ifEmpty { "und" }, "subtitles.vtt?v=" + s.optString("version"))) + s.optJSONArray("others").objects()
            .filter { it.optString("status") == "ready" }.map { Words(it.optString("lang"), "words/" + it.optString("lang") + "?v=" + it.optString("version")) }
    } ?: emptyList()
    val intro: Pair<Double, Double>? = j.optJSONObject("intro")?.let { it.optDouble("from", 0.0) to it.optDouble("to", 0.0) }?.takeIf { it.second > it.first }

    fun url(path: String) = Server.address + "/open/tv/media/$id/$path"
    val pictureUrl get() = url("picture.jpg?v=$picture")
    val originalUrl get() = url("original.mp4?v=$originalVersion")
    val fileUrl get() = url("video.mp4")
    val streamUrl get() = url("hls/$streams/master.m3u8")
}

class Album(j: JSONObject) {
    val title: String = j.optString("title")
    val videos: List<String> = j.optJSONArray("videos").let { a -> if (a == null) emptyList() else List(a.length()) { a.getString(it) } }
}

class Library(j: JSONObject) {
    val videos = j.getJSONArray("videos").objects().map { Video(it) }
    val byId = videos.associateBy { it.id }
    val albums = j.getJSONArray("albums").objects().map { Album(it) }
    val places = j.getJSONObject("places").let { p -> p.keys().asSequence().associateWith { id -> p.getJSONObject(id).let { Place(it.optDouble("at", 0.0), it.optDouble("of", 0.0), it.optBoolean("done"), it.optString("when")) } } }
}

fun JSONArray?.objects(): List<JSONObject> = if (this == null) emptyList() else List(length()) { getJSONObject(it) }
/** What a picture's size is called. A widescreen film has no black bars in it, so 1920×800 is 1080p by its width. */
fun size(width: Int, height: Int): String {
    val usual = listOf(240, 360, 480, 720, 1080, 1440, 2160)
    val short = minOf(width, height)
    val lines = if (short in usual) short else maxOf(short, maxOf(width, height) * 9 / 16).let { n -> usual.find { abs(it - n) <= it * 3 / 100 } ?: n }
    return if (lines >= 2000) "4K" else if (lines > 0) "${lines}p" else ""
}
fun clock(seconds: Double): String {
    val s = (seconds + .25).toLong().coerceAtLeast(0)
    return if (s >= 3600) "%d:%02d:%02d".format(s / 3600, s / 60 % 60, s % 60) else "%d:%02d".format(s / 60, s % 60)
}

/** The Reelhouse server: its address and this TV's key, and asking it things. */
object Server {
    private lateinit var prefs: SharedPreferences
    private val work = Executors.newFixedThreadPool(3)
    private val notes = Executors.newSingleThreadExecutor() // places arrive in order
    private val main = Handler(Looper.getMainLooper())
    var library: Library? = null

    fun open(c: Context) { if (!::prefs.isInitialized) prefs = c.applicationContext.getSharedPreferences("server", Context.MODE_PRIVATE) }

    var address: String
        get() = prefs.getString("address", null) ?: BuildConfig.ADDRESS
        set(v) = prefs.edit().putString("address", v).apply()
    var key: String
        get() = prefs.getString("key", "")!!
        set(v) = prefs.edit().putString("key", v).apply()

    /** What someone typed, as an address: https unless they say otherwise. */
    fun tidy(typed: String): String {
        val t = typed.trim().trimEnd('/')
        return if (t.isEmpty() || t.contains("://")) t else "https://$t"
    }

    private fun ask(method: String, path: String, body: JSONObject?): Pair<Int, String> {
        val c = URL(address + path).openConnection() as HttpURLConnection
        try {
            c.requestMethod = method
            c.connectTimeout = 10_000
            c.readTimeout = 20_000
            c.instanceFollowRedirects = false
            if (key.isNotEmpty()) c.setRequestProperty("Authorization", "Bearer $key")
            if (body != null) {
                c.doOutput = true
                c.setRequestProperty("Content-Type", "application/json")
                c.outputStream.use { it.write(body.toString().toByteArray()) }
            }
            val code = c.responseCode
            val text = (if (code >= 400) c.errorStream else c.inputStream)?.bufferedReader()?.use { it.readText() } ?: ""
            if (code >= 300) {
                val said = runCatching { JSONObject(text).getString("error") }.getOrNull()
                throw Problem(code, said ?: if (code < 500) "There's no Reelhouse with TV support at this address." else "Reelhouse isn't answering now ($code).")
            }
            return code to text
        } finally { c.disconnect() }
    }

    fun <T> call(method: String, path: String, body: JSONObject? = null, read: (Int, String) -> T, done: (Result<T>) -> Unit) {
        work.execute {
            val r = runCatching { val (code, text) = ask(method, path, body); read(code, text) }
            main.post { done(r) }
        }
    }

    fun load(done: (Result<Library>) -> Unit) = call("GET", "/open/tv/all", null, { _, t -> Library(JSONObject(t)) }) { r ->
        r.onSuccess { library = it }
        done(r)
    }

    fun place(id: String, at: Double, watched: Double, forget: Boolean = false, done: () -> Unit = {}) = notes.execute {
        runCatching { ask("POST", "/open/tv/media/$id/place", JSONObject().put("at", at).put("watched", watched).put("forget", forget)) }
        main.post(done)
    }

    fun why(e: Throwable) = if (e is Problem) e.message!! else "Reelhouse can't be reached. Is the TV online?"
}

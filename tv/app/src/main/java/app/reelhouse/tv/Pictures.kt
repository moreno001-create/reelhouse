package app.reelhouse.tv

import android.graphics.Bitmap
import android.graphics.BitmapFactory
import android.os.Handler
import android.os.Looper
import android.util.LruCache
import android.widget.ImageView
import java.io.File
import java.net.HttpURLConnection
import java.net.URL
import java.util.concurrent.Executors

/** Loads the videos' pictures, and keeps them: in memory, and as files in the app's cache. */
object Pictures {
    private val work = Executors.newFixedThreadPool(4)
    private val main = Handler(Looper.getMainLooper())
    private val memory = object : LruCache<String, Bitmap>(24 shl 20) { override fun sizeOf(k: String, b: Bitmap) = b.byteCount }

    fun show(view: ImageView, v: Video) {
        val name = "${v.id}-${v.picture}"
        view.tag = name
        view.setImageBitmap(memory.get(name))
        if (v.picture == 0 || view.drawable != null && memory.get(name) != null) return
        val url = v.pictureUrl
        val folder = File(view.context.cacheDir, "pictures")
        work.execute {
            if (view.tag != name) return@execute // scrolled away already
            val b = runCatching { load(File(folder, name), url) }.getOrNull() ?: return@execute
            memory.put(name, b)
            main.post { if (view.tag == name) view.setImageBitmap(b) }
        }
    }

    private fun load(f: File, url: String): Bitmap? {
        if (!f.exists()) {
            val c = URL(url).openConnection() as HttpURLConnection
            try {
                c.connectTimeout = 10_000
                c.readTimeout = 20_000
                c.instanceFollowRedirects = false
                c.setRequestProperty("Authorization", "Bearer " + Server.key)
                if (c.responseCode != 200) return null
                f.parentFile!!.mkdirs()
                val part = File.createTempFile("part", null, f.parentFile)
                part.outputStream().use { out -> c.inputStream.use { it.copyTo(out) } }
                part.renameTo(f)
            } finally { c.disconnect() }
        }
        val o = BitmapFactory.Options().apply { inJustDecodeBounds = true }
        BitmapFactory.decodeFile(f.path, o)
        var n = 1
        while (o.outWidth / (n * 2) >= 400) n *= 2
        return BitmapFactory.decodeFile(f.path, BitmapFactory.Options().apply { inSampleSize = n; inPreferredConfig = Bitmap.Config.RGB_565 })
    }

    /** Nothing of the videos stays on a TV that's sent away. */
    fun forget(folder: File) { memory.evictAll(); work.execute { File(folder, "pictures").deleteRecursively() } }
}

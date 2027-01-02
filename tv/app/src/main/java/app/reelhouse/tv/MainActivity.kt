package app.reelhouse.tv

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.graphics.Outline
import android.os.Build
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.provider.Settings
import android.text.Editable
import android.text.InputType
import android.text.TextUtils
import android.text.TextWatcher
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.view.ViewOutlineProvider
import android.view.inputmethod.EditorInfo
import android.widget.EditText
import android.widget.FrameLayout
import android.widget.ImageView
import android.widget.LinearLayout
import android.widget.TextView
import androidx.recyclerview.widget.LinearLayoutManager
import androidx.recyclerview.widget.RecyclerView
import org.json.JSONObject

/** One row on the screen: its name, or none when it goes on from the row above. */
class Shelf(val name: String, val videos: List<Video>, val queue: List<Video> = videos)

class MainActivity : Activity() {
    private val main = Handler(Looper.getMainLooper())
    private var screen = ""
    private var shown = "" // what the shelves were made from
    private var search: EditText? = null
    private var shelves: RecyclerView? = null
    private var turn = 0 // a later screen ends what an earlier one waits for

    override fun onCreate(saved: Bundle?) {
        super.onCreate(saved)
        Server.open(this)
    }

    override fun onStart() { super.onStart(); start() }
    override fun onStop() { super.onStop(); main.removeCallbacksAndMessages(null); turn++ }

    private fun start() = when {
        Server.address.isEmpty() -> askAddress()
        Server.key.isEmpty() -> connect()
        else -> home()
    }

    private fun put(name: String, v: View) { screen = name; turn++; main.removeCallbacksAndMessages(null); setContentView(v) }

    private fun middle(vararg views: View) = FrameLayout(this).apply {
        addView(column(*views, gap = 16), FrameLayout.LayoutParams(dp(620), WRAP, Gravity.CENTER))
    }

    private fun field(hint: String, type: Int) = EditText(this).apply {
        this.hint = hint; inputType = type; textSize = 18f; setTextColor(TEXT); setHintTextColor(SOFT); isSingleLine = true
        imeOptions = EditorInfo.IME_ACTION_DONE or EditorInfo.IME_FLAG_NO_EXTRACT_UI
        background = round(CARD, line = LINE); setPadding(dp(16), dp(10), dp(16), dp(10))
        setOnFocusChangeListener { v, on -> v.background = round(CARD, line = if (on) ACCENT else LINE) }
    }

    // ---- connecting

    private fun askAddress() {
        val address = field("reelhouse.home.example.com", InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI).apply { setText(Server.address.removePrefix("https://")) }
        val go = button("Next") {
            val a = Server.tidy(address.text.toString())
            if (a.isNotEmpty()) { Server.address = a; connect() }
        }
        address.setOnEditorActionListener { _, _, _ -> go.performClick(); true }
        put("address", middle(text("Where is your Reelhouse?", 26f, bold = true), text("The address you open it with in a browser.", color = SOFT), address, go))
        (address.layoutParams as LinearLayout.LayoutParams).width = FILL
        address.requestFocus()
    }

    private fun connect() {
        val code = text("…", 54f, ACCENT, true).apply { letterSpacing = .2f }
        val said = text("", 15f, SOFT)
        val again = button("New code") { connect() }
        put("connect", middle(text("Connect this TV", 26f, bold = true),
            text("On your phone or computer, open Reelhouse, choose Connect a TV in its menu, and type in:", 17f),
            code, said, row(again, button("Other address") { askAddress() }, gap = 12)))
        again.requestFocus()
        val mine = turn
        val name = Settings.Global.getString(contentResolver, "device_name") ?: Build.MODEL
        Server.call("POST", "/open/tv/ask", JSONObject().put("name", name), { _, t -> JSONObject(t) }) { r ->
            if (mine != turn) return@call
            r.onFailure { code.text = "–"; said.text = Server.why(it) }
            r.onSuccess {
                val c = it.getString("code")
                code.text = c.take(3) + " " + c.drop(3)
                said.text = Server.address.substringAfter("://")
                waitForIt(it.getString("secret"), mine, said)
            }
        }
    }

    private fun waitForIt(secret: String, mine: Int, said: TextView) {
        main.postDelayed({
            Server.call("POST", "/open/tv/wait", JSONObject().put("secret", secret), { code, t -> if (code == 200) JSONObject(t).getString("key") else "" }) { r ->
                // A key that came is kept, whatever is on the screen now: it's told only once.
                r.getOrNull()?.takeIf { it.isNotEmpty() }?.let { Server.key = it; if (mine == turn) home(); return@call }
                if (mine != turn) return@call
                val e = r.exceptionOrNull()
                if (e is Problem && e.code == 410) connect()
                else { said.text = if (e != null) Server.why(e) else Server.address.substringAfter("://"); waitForIt(secret, mine, said) }
            }
        }, 2500)
    }

    private fun sentAway() {
        Server.key = ""; Server.library = null; shown = ""
        Pictures.forget(cacheDir)
        connect()
    }

    // ---- the videos

    private fun home() {
        if (screen != "home") {
            val find = field("Search", InputType.TYPE_CLASS_TEXT).apply { isFocusable = false } // until there are videos: else it has the focus first, and the keyboard opens
            find.addTextChangedListener(object : TextWatcher {
                override fun afterTextChanged(e: Editable?) = fill(true)
                override fun beforeTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
                override fun onTextChanged(s: CharSequence?, a: Int, b: Int, c: Int) {}
            })
            val list = RecyclerView(this).apply {
                layoutManager = LinearLayoutManager(this@MainActivity)
                itemAnimator = null; clipToPadding = false; clipChildren = false
                setPadding(0, dp(4), 0, dp(40))
            }
            search = find; shelves = list; shown = ""
            val bar = row(ImageView(this).apply { setImageResource(R.mipmap.icon) }, text("Reelhouse", 20f, bold = true), View(this), find, button("This TV") { aboutTv() }, gap = 12)
            (bar.getChildAt(0).layoutParams as LinearLayout.LayoutParams).apply { width = dp(34); height = dp(34) }
            (bar.getChildAt(2).layoutParams as LinearLayout.LayoutParams).apply { width = 0; height = 1; weight = 1f }
            (find.layoutParams as LinearLayout.LayoutParams).width = dp(260)
            bar.setPadding(dp(48), dp(22), dp(48), dp(8))
            put("home", LinearLayout(this).apply {
                orientation = LinearLayout.VERTICAL
                addView(bar, LinearLayout.LayoutParams(FILL, WRAP))
                addView(list, LinearLayout.LayoutParams(FILL, 0, 1f))
            })
        }
        fill(false)
        refresh()
    }

    private fun refresh() {
        val mine = turn
        Server.load { r ->
            if (mine != turn) return@load
            r.onSuccess { fill(false) }
            r.onFailure {
                if (it is Problem && it.code == 401) sentAway()
                else if (Server.library == null) say(Server.why(it), true)
            }
        }
    }

    private fun say(what: String, retry: Boolean) {
        val again = button("Try again") { screen = ""; home() }
        if (!retry) { shelves?.adapter = Shelves(listOf(Shelf(what, emptyList()))); return }
        put("said", middle(text(what, 20f), row(again, button("Other address") { Server.key = ""; askAddress() }, gap = 12)))
        again.requestFocus()
    }

    private fun fill(typed: Boolean) {
        val lib = Server.library ?: return
        val list = shelves ?: return
        val words = search?.text?.toString()?.trim()?.lowercase()?.split(Regex("\\s+"))?.filter { it.isNotEmpty() } ?: emptyList()
        val rows = if (words.isEmpty()) all(lib) else {
            val inAlbum = lib.albums.flatMap { a -> a.videos.map { it to a.title } }.groupBy({ it.first }, { it.second })
            val found = lib.videos.filter { v -> (v.title + " " + v.description + " " + (inAlbum[v.id]?.joinToString(" ") ?: "")).lowercase().let { t -> words.all { it in t } } }
            if (found.isEmpty()) listOf(Shelf("Nothing found", emptyList())) else grid(if (found.size == 1) "1 video" else "${found.size} videos", found)
        }
        // Only when something changed, so the remote's place on the screen stays.
        val now = rows.joinToString("|") { s -> s.name + s.videos.joinToString { "${it.id},${it.title},${it.picture},${lib.places[it.id]?.at}" } }
        if (now == shown) return
        val first = shown.isEmpty()
        shown = now
        val keep = list.layoutManager!!.onSaveInstanceState()
        val at = list.focusedChild?.let { row -> list.getChildAdapterPosition(row) to (row.findFocus()?.tag as? Video)?.id }
        list.adapter = Shelves(rows)
        if (typed) return
        if (!first) list.layoutManager!!.onRestoreInstanceState(keep)
        if (first) search?.apply { isFocusable = true; isFocusableInTouchMode = true }
        if (first || at != null) list.post { focusOn(list, at?.first ?: 0, at?.second) }
    }

    private fun focusOn(list: RecyclerView, row: Int, id: String?) {
        val inner = (list.findViewHolderForAdapterPosition(row) ?: list.findViewHolderForAdapterPosition(0))?.itemView?.findViewWithTag<RecyclerView>("videos") ?: return
        val i = (inner.adapter as Cards).shelf.videos.indexOfFirst { it.id == id }.coerceAtLeast(0)
        inner.scrollToPosition(i)
        inner.post { inner.findViewHolderForAdapterPosition(i)?.itemView?.requestFocus() }
    }

    private fun all(lib: Library): List<Shelf> {
        if (lib.videos.isEmpty()) return listOf(Shelf("No videos yet. Videos for accounts or chosen people only, and hidden ones, don't show on a TV.", emptyList()))
        val going = lib.places.filter { !it.value.done && it.value.at > 5 }.entries.sortedByDescending { it.value.at_ }.mapNotNull { lib.byId[it.key] }
        val newest = lib.videos.take(15)
        return listOfNotNull(Shelf("Continue watching", going).takeIf { going.isNotEmpty() }, Shelf("Newest", newest, lib.videos)) +
            lib.albums.map { a -> Shelf(a.title, a.videos.mapNotNull { lib.byId[it] }) }.filter { it.videos.isNotEmpty() } +
            if (lib.videos.size > newest.size) grid("All videos", lib.videos.sortedBy { it.title.lowercase() }) else emptyList()
    }

    private fun grid(name: String, videos: List<Video>) = videos.chunked(4).mapIndexed { i, c -> Shelf(if (i == 0) name else "", c, videos) }

    private fun play(v: Video, queue: List<Video>, fromStart: Boolean = false) = startActivity(Intent(this, PlayerActivity::class.java)
        .putExtra("id", v.id).putExtra("start", fromStart).putExtra("queue", queue.map { it.id }.dropWhile { it != v.id }.take(200).toTypedArray()))

    private fun options(v: Video, queue: List<Video>) {
        val started = Server.library?.places?.containsKey(v.id) == true
        val items = listOfNotNull("Play from the beginning", "Forget how far it was watched".takeIf { started })
        AlertDialog.Builder(this).setTitle(v.title).setItems(items.toTypedArray()) { _, i ->
            if (i == 0) play(v, queue, true) else Server.place(v.id, 0.0, 0.0, true) { refresh() }
        }.show()
    }

    private fun aboutTv() {
        AlertDialog.Builder(this).setTitle("This TV")
            .setMessage("Connected to ${Server.address.substringAfter("://")}. It shows the videos that everyone may watch.\n\nTo take away its access, choose Connect a TV in Reelhouse's menu on your phone or computer.\n\nVersion ${BuildConfig.VERSION_NAME}")
            .setPositiveButton("Close", null).setNegativeButton("Connect again") { _, _ -> sentAway() }.show()
    }

    @Deprecated("The app targets a version that still uses it")
    override fun onBackPressed() {
        val find = search
        when {
            screen == "home" && !find?.text.isNullOrEmpty() -> { find!!.setText(""); find.requestFocus() }
            screen == "home" && shelves?.let { it.hasFocus() && it.canScrollVertically(-1) } == true -> { shelves!!.scrollToPosition(0); shelves!!.post { focusOn(shelves!!, 0, null) } }
            else -> @Suppress("DEPRECATION") super.onBackPressed()
        }
    }

    // ---- rows and cards

    private class Holder(v: View) : RecyclerView.ViewHolder(v)

    private inner class Shelves(val rows: List<Shelf>) : RecyclerView.Adapter<Holder>() {
        override fun getItemCount() = rows.size
        override fun onCreateViewHolder(p: ViewGroup, type: Int): Holder {
            val videos = RecyclerView(this@MainActivity).apply {
                tag = "videos"; layoutManager = LinearLayoutManager(context, RecyclerView.HORIZONTAL, false)
                itemAnimator = null; clipToPadding = false; clipChildren = false; isFocusable = false
                setPadding(dp(42), dp(6), dp(42), dp(6))
            }
            return Holder(LinearLayout(this@MainActivity).apply {
                orientation = LinearLayout.VERTICAL; clipChildren = false; layoutParams = RecyclerView.LayoutParams(FILL, WRAP)
                addView(text("", 18f, bold = true).apply { setPadding(dp(48), dp(12), dp(48), dp(2)) })
                addView(videos, LinearLayout.LayoutParams(FILL, WRAP))
            })
        }
        override fun onBindViewHolder(h: Holder, i: Int) {
            val g = h.itemView as ViewGroup
            (g.getChildAt(0) as TextView).apply { text = rows[i].name; visibility = if (rows[i].name.isEmpty()) View.GONE else View.VISIBLE }
            (g.getChildAt(1) as RecyclerView).apply { adapter = Cards(rows[i]); visibility = if (rows[i].videos.isEmpty()) View.GONE else View.VISIBLE }
        }
    }

    private inner class Cards(val shelf: Shelf) : RecyclerView.Adapter<Holder>() {
        override fun getItemCount() = shelf.videos.size
        override fun onCreateViewHolder(p: ViewGroup, type: Int): Holder {
            val c = this@MainActivity
            val picture = ImageView(c).apply { scaleType = ImageView.ScaleType.CENTER_CROP }
            val long = text("", 12f).apply { background = round(0xCC000000.toInt(), 4); setPadding(dp(5), dp(1), dp(5), dp(1)) }
            val done = View(c).apply { setBackgroundColor(ACCENT) }
            val box = FrameLayout(c).apply {
                background = round(CARD); clipToOutline = true
                outlineProvider = object : ViewOutlineProvider() { override fun getOutline(v: View, o: Outline) = o.setRoundRect(0, 0, v.width, v.height, dp(8).toFloat()) }
                addView(picture, FrameLayout.LayoutParams(FILL, FILL))
                addView(long, FrameLayout.LayoutParams(WRAP, WRAP, Gravity.BOTTOM or Gravity.END).apply { setMargins(0, 0, dp(6), dp(8)) })
                addView(done, FrameLayout.LayoutParams(0, dp(4), Gravity.BOTTOM))
            }
            val title = text("", 14f).apply { maxLines = 2; minLines = 2; ellipsize = TextUtils.TruncateAt.END; setPadding(dp(2), dp(5), dp(2), 0) }
            return Holder(LinearLayout(c).apply {
                orientation = LinearLayout.VERTICAL; isFocusable = true; isClickable = true
                setPadding(dp(4), dp(4), dp(4), dp(4))
                addView(box, LinearLayout.LayoutParams(FILL, dp(114)))
                addView(title, LinearLayout.LayoutParams(FILL, WRAP))
                layoutParams = RecyclerView.LayoutParams(dp(210), WRAP).apply { leftMargin = dp(2); rightMargin = dp(6) }
                setOnFocusChangeListener { v, on ->
                    v.background = if (on) round(ACCENT, 11) else null
                    title.setTextColor(if (on) DARK else TEXT)
                    v.animate().scaleX(if (on) 1.05f else 1f).scaleY(if (on) 1.05f else 1f).setDuration(120)
                    v.elevation = if (on) dp(6).toFloat() else 0f
                }
            })
        }
        override fun onBindViewHolder(h: Holder, i: Int) {
            val v = shelf.videos[i]
            val g = h.itemView as ViewGroup
            val box = g.getChildAt(0) as FrameLayout
            Pictures.show(box.getChildAt(0) as ImageView, v)
            (box.getChildAt(1) as TextView).text = listOf(v.size.takeIf { it == "4K" } ?: "", clock(v.duration)).filter { it.isNotEmpty() }.joinToString(" · ")
            val p = Server.library?.places?.get(v.id)
            val part = if (p == null || p.of <= 0) 0.0 else if (p.done) 1.0 else p.at / p.of
            (box.getChildAt(2).layoutParams as FrameLayout.LayoutParams).width = (dp(202) * part).toInt()
            box.getChildAt(2).requestLayout()
            (g.getChildAt(1) as TextView).text = v.title
            g.tag = v
            g.contentDescription = v.title + ", " + clock(v.duration)
            g.setOnClickListener { play(v, shelf.queue) }
            g.setOnLongClickListener { options(v, shelf.queue); true }
        }
    }
}

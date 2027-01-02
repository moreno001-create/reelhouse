package app.reelhouse.tv

import android.content.Context
import android.content.res.ColorStateList
import android.graphics.Color
import android.graphics.Typeface
import android.graphics.drawable.GradientDrawable
import android.graphics.drawable.StateListDrawable
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.LinearLayout
import android.widget.TextView

val CARD = Color.parseColor("#162532")
val LINE = Color.parseColor("#28394A")
val TEXT = Color.parseColor("#E8EEF3")
val SOFT = Color.parseColor("#9DB0C0")
val ACCENT = Color.parseColor("#F3C25B")
val DARK = Color.parseColor("#17263A")
const val FILL = ViewGroup.LayoutParams.MATCH_PARENT
const val WRAP = ViewGroup.LayoutParams.WRAP_CONTENT

fun Context.dp(n: Int) = (n * resources.displayMetrics.density).toInt()

fun Context.round(color: Int, radius: Int = 8, line: Int = 0) = GradientDrawable().apply {
    setColor(color); cornerRadius = dp(radius).toFloat(); if (line != 0) setStroke(dp(1), line)
}

fun Context.text(s: String, sp: Float = 16f, color: Int = TEXT, bold: Boolean = false) = TextView(this).apply {
    text = s; textSize = sp; setTextColor(color); if (bold) typeface = Typeface.DEFAULT_BOLD
}

fun Context.button(s: String, press: (View) -> Unit) = text(s, 15f).apply {
    isFocusable = true; isClickable = true; gravity = Gravity.CENTER
    setPadding(dp(18), dp(9), dp(18), dp(9))
    background = StateListDrawable().apply { addState(intArrayOf(android.R.attr.state_focused), round(ACCENT)); addState(intArrayOf(), round(CARD, line = LINE)) }
    setTextColor(ColorStateList(arrayOf(intArrayOf(android.R.attr.state_focused), intArrayOf()), intArrayOf(DARK, TEXT)))
    setOnClickListener(press)
}

fun Context.column(vararg views: View, gap: Int = 0) = LinearLayout(this).apply {
    orientation = LinearLayout.VERTICAL
    views.forEachIndexed { i, v -> addView(v, LinearLayout.LayoutParams(WRAP, WRAP).apply { if (i > 0) topMargin = dp(gap) }) }
}

fun Context.row(vararg views: View, gap: Int = 0) = LinearLayout(this).apply {
    gravity = Gravity.CENTER_VERTICAL
    views.forEachIndexed { i, v -> addView(v, LinearLayout.LayoutParams(WRAP, WRAP).apply { if (i > 0) leftMargin = dp(gap) }) }
}

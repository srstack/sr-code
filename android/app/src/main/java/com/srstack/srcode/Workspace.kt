package com.srstack.srcode

import android.annotation.SuppressLint
import android.app.Activity
import android.view.View
import android.widget.FrameLayout
import android.widget.LinearLayout

// Use the app's window after insets. The same unfolded display can host a
// narrow single-pane window in split-screen mode.
internal const val TWO_PANE_DP = 600

// Reserve most of the window for the conversation, even at large font scales.
internal fun draftLines(available: Int, lineHeight: Int): Int =
    (available / lineHeight.coerceAtLeast(1) / 5).coerceIn(1, 5)

internal fun listWidthDp(width: Int): Int =
    if (width < TWO_PANE_DP) 0 else (width * 40 / 100).coerceIn(280, 360).coerceAtMost(width - 352)

// Keep the list available on small inner displays, but open the chat at
// full width when the two panes would crowd the text.
internal fun defaultSplit(width: Int, fontScale: Float): Boolean {
    val list = listWidthDp(width)
    return list >= 280 && width - list - 1 >= 416 * fontScale.coerceAtLeast(1f)
}

@SuppressLint("ViewConstructor") // Constructed with a live sidebar, never inflated from XML.
internal class Workspace(private val host: Activity, private val sidebar: LinearLayout, newChat: () -> Unit) : LinearLayout(host) {
    private var splitOverride: Boolean? = null
    private var split = false
    private var onPaneChange: ((Boolean, Boolean) -> Unit)? = null
    private val divider = View(host).apply { setBackgroundColor(host.edge) }
    private val detail = FrameLayout(host)
    private val prompt = with(host) {
        vertical(24, 12).apply {
            gravity = android.view.Gravity.CENTER
            addView(icon(R.drawable.sr_mark, null), dp(54), dp(54))
            space(18)
            addView(label("Select a session", 20f, ink, true).apply { gravity = android.view.Gravity.CENTER })
            space(18)
            addView(action("New chat", false, newChat), WRAP, WRAP)
        }
    }

    init {
        detail.setBackgroundColor(host.paper)
        orientation = HORIZONTAL
        addView(sidebar, MATCH, MATCH)
        addView(divider, host.dp(1), MATCH)
        stretch(detail, MATCH)
        show(null)
    }

    fun toggleSidebar() {
        splitOverride = !split
        requestLayout()
    }

    fun show(chat: View?, onChange: ((Boolean, Boolean) -> Unit)? = null) {
        onPaneChange = onChange
        splitOverride = null
        detail.removeAllViews()
        detail.addView(chat ?: prompt, MATCH, MATCH)
        requestLayout()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val width = MeasureSpec.getSize(widthMeasureSpec) - paddingLeft - paddingRight
        val widthDp = (width / resources.displayMetrics.density).toInt()
        val rail = listWidthDp(widthDp)
        if (rail == 0) splitOverride = null
        val wide = rail > 0 && (splitOverride ?: defaultSplit(widthDp, resources.configuration.fontScale))
        split = wide
        onPaneChange?.invoke(rail > 0, wide)
        val hasChat = detail.getChildAt(0) !== prompt
        sidebar.visibility = if (wide || !hasChat) VISIBLE else GONE
        sidebar.layoutParams.width = if (wide) host.dp(rail) else MATCH
        divider.visibility = if (wide) VISIBLE else GONE
        detail.visibility = if (wide || hasChat) VISIBLE else GONE
        super.onMeasure(widthMeasureSpec, heightMeasureSpec)
    }
}

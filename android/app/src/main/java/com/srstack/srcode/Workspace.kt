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
    if (width < TWO_PANE_DP) 0 else (width * 37 / 100).coerceIn(248, 352)

@SuppressLint("ViewConstructor") // Constructed with a live sidebar, never inflated from XML.
internal class Workspace(private val host: Activity, private val sidebar: LinearLayout) : LinearLayout(host) {
    private val divider = View(host).apply { setBackgroundColor(host.edge) }
    private val detail = FrameLayout(host)
    private val prompt = with(host) {
        vertical(24, 12).apply {
            gravity = android.view.Gravity.CENTER
            addView(icon(R.drawable.sr_mark, null), dp(54), dp(54))
            space(18)
            addView(label("Select a session", 20f, ink, true).apply { gravity = android.view.Gravity.CENTER })
            space(6)
            addView(label("Choose a conversation or start a new one.", 14f, muted).apply {
                gravity = android.view.Gravity.CENTER
            })
        }
    }

    init {
        orientation = HORIZONTAL
        addView(sidebar, MATCH, MATCH)
        addView(divider, host.dp(1), MATCH)
        stretch(detail, MATCH)
        show(null)
    }

    fun show(chat: View?) {
        detail.removeAllViews()
        detail.addView(chat ?: prompt, MATCH, MATCH)
        requestLayout()
    }

    override fun onMeasure(widthMeasureSpec: Int, heightMeasureSpec: Int) {
        val width = MeasureSpec.getSize(widthMeasureSpec) - paddingLeft - paddingRight
        val rail = listWidthDp((width / resources.displayMetrics.density).toInt())
        val wide = rail > 0
        val hasChat = detail.getChildAt(0) !== prompt
        sidebar.visibility = if (wide || !hasChat) VISIBLE else GONE
        sidebar.layoutParams.width = if (wide) host.dp(rail) else MATCH
        divider.visibility = if (wide) VISIBLE else GONE
        detail.visibility = if (wide || hasChat) VISIBLE else GONE
        super.onMeasure(widthMeasureSpec, heightMeasureSpec)
    }
}

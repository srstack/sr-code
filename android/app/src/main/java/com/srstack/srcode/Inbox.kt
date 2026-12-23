package com.srstack.srcode

import android.annotation.SuppressLint
import android.app.Activity
import android.graphics.Color
import android.view.Gravity
import android.view.MotionEvent
import android.view.View
import android.view.ViewConfiguration
import android.widget.FrameLayout
import android.widget.HorizontalScrollView
import android.widget.LinearLayout
import java.time.Instant
import java.time.LocalDate
import java.time.ZoneId
import java.time.format.DateTimeFormatter
import kotlin.math.abs

private val clockFormat = DateTimeFormatter.ofPattern("HH:mm")
private val dateFormat = DateTimeFormatter.ofPattern("MMM d", java.util.Locale.ENGLISH)

internal fun chatTime(millis: Long, today: LocalDate = LocalDate.now(), zone: ZoneId = ZoneId.systemDefault()): String {
    if (millis <= 0) return ""
    val time = Instant.ofEpochMilli(millis).atZone(zone)
    return when (time.toLocalDate()) {
        today -> clockFormat.format(time)
        today.minusDays(1) -> "Yesterday"
        else -> if (time.year == today.year) dateFormat.format(time) else time.toLocalDate().toString()
    }
}

internal fun draftLabel(text: String, photos: Int): String {
    val line = text.trim().lineSequence().first().take(120)
    return when {
        line.isNotEmpty() -> "Draft · $line"
        photos > 0 -> "Draft · $photos " + if (photos == 1) "image" else "images"
        else -> ""
    }
}

// Derive a snippet only from an already opened transcript. Never put hidden
// tool data, reasoning or attachment paths into the conversation list.
internal fun TurnItem.snippet(): String {
    if (role != "assistant" && role != "user") return ""
    val (body, files) = splitUploads(content.ifBlank { parts.lastOrNull { it.type == "text" && !it.isActivity }?.content.orEmpty() })
    val text = body.lineSequence().map { it.trim() }.firstOrNull { it.isNotBlank() }?.take(140)
        ?: if (files.isNotEmpty()) "Attachment" else return ""
    if (role == "user") return "You · $text"
    if (text.startsWith("```") || text.startsWith("~~~")) return "Code"
    return inlineText(text.removePrefix("> ").replaceFirst(Regex("^#{1,6} +"), "")).plain()
}

internal fun shouldSwipe(dx: Float, dy: Float, slop: Int) = abs(dx) > slop && abs(dx) > 1.5f * abs(dy)

// Keep the scroller and its buttons alive across polls, including at large font scales.
@SuppressLint("ViewConstructor")
internal class InboxFilters(private val host: Activity, select: (SessionFilter) -> Unit) : HorizontalScrollView(host) {
    private val row = host.horizontal()
    private val buttons = SessionFilter.entries.filterNot { it == SessionFilter.Archived }.associateWith { filter ->
        host.label("", 13f, host.muted, true).apply {
            gravity = Gravity.CENTER
            minHeight = host.dp(40)
            setPadding(host.dp(9), 0, host.dp(9), 0)
            setOnClickListener { select(filter) }
            row.addView(this, LinearLayout.LayoutParams(WRAP, WRAP, 1f).apply { marginEnd = host.dp(4) })
        }
    }
    private var selected: SessionFilter? = null
    init {
        isFillViewport = true
        isHorizontalScrollBarEnabled = false
        row.setPadding(host.dp(10), host.dp(6), host.dp(6), host.dp(12))
        addView(row, WRAP, WRAP)
    }

    fun bind(active: SessionFilter, sessions: List<SessionItem>) = with(host) {
        for ((filter, button) in buttons) {
            val count = sessions.count { it.matches(filter, "") }
            val caption = if (count == 0) filter.name else "${filter.name} $count"
            if (button.text != caption) button.text = caption
            val chosen = active == filter
            if (selected == null || button.isSelected != chosen) {
                button.isSelected = chosen
                button.setTextColor(if (chosen) paper else muted)
                button.background = ripple(if (chosen) ink else paper, 20)
            }
        }
        if (selected != active) {
            selected = active
            val button = buttons[active] ?: return@with
            post {
                val inset = dp(12)
                if (button.left < scrollX + inset) scrollTo(button.left - inset, 0)
                else if (button.right > scrollX + width - inset) scrollTo(button.right - width + inset, 0)
            }
        }
    }
}

// Only reveal a button. A gesture never sends a mutation or deletes a session.
@SuppressLint("ViewConstructor")
internal class InboxRow(private val host: Activity) : FrameLayout(host) {
    private val widthPx = host.dp(92)
    private val slop = ViewConfiguration.get(host).scaledTouchSlop
    private val action = host.label("", 14f, Color.WHITE, true).apply {
        gravity = Gravity.CENTER
        background = host.ripple(BLUE, 0)
        isFocusable = false
        visibility = INVISIBLE
    }
    private val front = host.horizontal()
    private val line = host.dividerLine()
    private val avatar = FrameLayout(host)
    private val mark = View(host)
    private val subject = host.label("", 16f, host.ink, true).apply {
        maxLines = 2
        ellipsize = android.text.TextUtils.TruncateAt.END
    }
    private val time = host.label("", 12f, host.muted).single()
    private val preview = host.label("", 13f, host.muted).single()
    private val more = host.icon(R.drawable.ic_more).apply {
        background = host.ripple(Color.TRANSPARENT, 20)
        setPadding(host.dp(10), host.dp(10), host.dp(10), host.dp(10))
        isFocusable = false
    }
    private val disclosure = branchToggle()
    private val automationToggle = branchToggle()
    private fun branchToggle() = host.label("", 13f, host.accent, true).apply {
        gravity = Gravity.CENTER_VERTICAL
        minimumHeight = host.dp(40)
        background = host.ripple(Color.TRANSPARENT)
    }
    private var subagent = false
    private var agent: String? = null
    private var startX = 0f
    private var startY = 0f
    private var startOffset = 0f
    private var dragging = false
    var onReveal: () -> Unit = {}

    init {
        addView(action, LayoutParams(widthPx, MATCH, Gravity.END))
        addView(front, MATCH, WRAP)
        addView(line, LayoutParams(MATCH, 1, Gravity.BOTTOM).apply {
            marginStart = host.dp(64)
            marginEnd = host.dp(14)
        })
        with(host) {
            front.apply {
                minimumHeight = dp(74)
                setPadding(dp(12), dp(6), dp(2), dp(6))
                addView(avatar, dp(38), dp(38))
                space(10)
                stretch(vertical().apply {
                    addView(subject)
                    space(5)
                    addView(preview)
                    addView(automationToggle)
                    addView(disclosure)
                })
                space(5)
                addView(vertical().apply {
                    gravity = Gravity.END
                    time.setPadding(0, dp(6), dp(10), 0)
                    addView(time, WRAP, WRAP)
                    addView(more, dp(44), dp(40))
                })
            }
        }
    }

    fun bind(row: SessionRow.Chat, selected: Boolean, draft: String, snippet: String, last: Boolean, options: () -> Unit,
             archive: () -> Unit, toggleRuns: () -> Unit, toggleChildren: () -> Unit) = with(host) {
        val item = row.session
        subagent = item.subagent
        if (tag != item.id || subagent) close()
        setPadding(0, 0, 0, if (last) dp(12) else 0)
        line.visibility = if (last || selected) GONE else VISIBLE
        front.setPaddingRelative(dp(14 + 14 * row.depth.coerceAtMost(3)), dp(8), dp(2), dp(8))
        more.visibility = if (subagent) GONE else VISIBLE
        automationToggle.visibility = if (row.runCount > 0) VISIBLE else GONE
        if (row.runCount > 0) {
            val label = if (row.runCount == 1) "1 automation" else "${row.runCount} automations"
            automationToggle.text = getString(R.string.subagent_toggle, if (row.runsExpanded) "▾" else "▸", label)
            automationToggle.contentDescription = (if (row.runsExpanded) "Hide " else "Show ") + label
            automationToggle.setOnClickListener { toggleRuns() }
        }
        disclosure.visibility = if (row.childCount > 0) VISIBLE else GONE
        if (row.childCount > 0) {
            val label = if (row.childCount == 1) "1 subagent" else "${row.childCount} subagents"
            disclosure.text = getString(R.string.subagent_toggle, if (row.expanded) "▾" else "▸", label)
            disclosure.contentDescription = (if (row.expanded) "Hide " else "Show ") + label
            disclosure.setOnClickListener { toggleChildren() }
        }
        tag = item.id
        isActivated = selected
        front.background = groupSurface(if (selected) soft else paper, top = false, bottom = last)
        if (agent != item.backend) {
            agent = item.backend
            avatar.removeAllViews()
            avatar.addView(agentIcon(item.backend).apply {
                background = round(Color.WHITE, 12, edge)
                setPadding(dp(6), dp(6), dp(6), dp(6))
            }, MATCH, MATCH)
            avatar.addView(mark, LayoutParams(dp(14), dp(14), Gravity.END or Gravity.BOTTOM))
        }
        val tint = when {
            item.review -> color(R.color.amber)
            item.running -> color(R.color.green)
            item.unread -> accent
            else -> muted
        }
        mark.visibility = if (item.review || item.running || item.unread) VISIBLE else GONE
        mark.background = round(tint, 7, paper)
        subject.text = sessionTitle(item)
        time.text = chatTime(item.activityAt)
        time.setTextColor(muted)
        val name = agentDisplayName(item.backend)
        preview.text = when {
            draft.isNotEmpty() -> draft
            subagent -> "Subagent · $name"
            item.automation && !item.review -> "Automation · ${item.stateLabel} · $name"
            item.review -> "Review needed · $name"
            item.running -> "Running · $name"
            item.unread -> "Unread · $name"
            snippet.isNotBlank() -> snippet
            else -> if (item.model.isBlank()) name else "$name · ${item.model}"
        }
        preview.setTextColor(if (draft.isNotEmpty()) color(R.color.amber) else tint)
        more.contentDescription = "Session options for ${subject.text}, ${item.stateLabel}"
        more.setOnClickListener { options() }
        action.text = if (item.archived) "Restore" else "Archive"
        action.setOnClickListener { close(); archive() }
    }

    fun close() {
        front.translationX = 0f
        action.visibility = INVISIBLE
        dragging = false
    }

    override fun dispatchTouchEvent(event: MotionEvent): Boolean {
        if (subagent) return super.dispatchTouchEvent(event)
        when (event.actionMasked) {
            MotionEvent.ACTION_DOWN -> {
                startX = event.x
                startY = event.y
                startOffset = front.translationX
                dragging = false
            }
            MotionEvent.ACTION_MOVE -> {
                val dx = event.x - startX
                if (!dragging && (dx < 0 || startOffset < 0) && shouldSwipe(dx, event.y - startY, slop)) {
                    dragging = true
                    parent.requestDisallowInterceptTouchEvent(true)
                    val cancel = MotionEvent.obtain(event)
                    cancel.action = MotionEvent.ACTION_CANCEL
                    super.dispatchTouchEvent(cancel)
                    cancel.recycle()
                    onReveal()
                    action.visibility = VISIBLE
                }
                if (dragging) {
                    front.translationX = (startOffset + dx).coerceIn(-widthPx.toFloat(), 0f)
                    return true
                }
            }
            MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                if (dragging) {
                    dragging = false
                    if (event.actionMasked == MotionEvent.ACTION_UP && front.translationX <= -widthPx / 2f) {
                        front.translationX = -widthPx.toFloat()
                    } else close()
                    return true
                }
            }
        }
        return super.dispatchTouchEvent(event)
    }
}

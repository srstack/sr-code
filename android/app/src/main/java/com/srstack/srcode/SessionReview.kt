package com.srstack.srcode

import android.app.Activity
import android.app.Dialog
import android.content.ClipData
import android.content.ClipboardManager
import android.graphics.Typeface
import android.view.View
import android.view.ViewGroup
import android.view.inputmethod.EditorInfo
import android.widget.BaseAdapter
import android.widget.HorizontalScrollView

data class ReviewItem(
    val turn: Int, val kind: String, val title: String, val excerpt: String, val text: String,
    val fork: String = "", val clipped: Boolean = false,
)
data class ReviewPage(val count: Int, val completed: Int, val live: Boolean, val items: List<ReviewItem>)

private val sections = linkedMapOf("messages" to "Search all", "plan" to "Plan", "files" to "Files", "failures" to "Failures")

internal fun Activity.reviewChoices(select: (String) -> Unit) = HorizontalScrollView(this).apply {
    isHorizontalScrollBarEnabled = false
    addView(horizontal().apply {
        for ((key, name) in sections) {
            addView(action(name, false) { select(key) }.apply { setPadding(dp(10), dp(6), dp(10), dp(6)) })
            space(6)
        }
    })
}

internal fun ReviewPage.caption(scope: String, offset: Int, filtered: Boolean): String = when {
    count == 0 && filtered -> "No matches"
    count == 0 -> when (scope) {
        "plan" -> "No checklist reported by this agent"
        "files" -> "No file edits recorded"
        "failures" -> "No failed tools recorded"
        else -> "No messages recorded"
    }
    scope == "plan" -> (if (live) "Current turn" else "Latest recorded plan") + " · $completed of $count done"
    else -> "${offset + 1}–${offset + items.size} of $count · Newest first"
}

internal fun Activity.sessionReview(
    api: ApiClient, session: String, initial: String, term: String,
    writable: () -> Boolean, branch: (String) -> Unit, add: (ReviewItem) -> Unit,
): Dialog = sheet("Session review", scroll = false) { dialog ->
    var scope = initial
    var generation = 0
    var rows = emptyList<ReviewItem>()
    var detail: Dialog? = null
    // The parent can be closed by workspace navigation on a foldable.
    dialog.window?.decorView?.addOnAttachStateChangeListener(object : View.OnAttachStateChangeListener {
        override fun onViewAttachedToWindow(v: View) = Unit
        override fun onViewDetachedFromWindow(v: View) { detail?.dismiss() }
    })
    val results = readerList()
    val info = label("", 14f, muted)
    val field = input("Search the entire conversation").apply {
        setText(term)
        imeOptions = EditorInfo.IME_ACTION_SEARCH
        filters = arrayOf(android.text.InputFilter.LengthFilter(256))
    }
    val adapter = object : BaseAdapter() {
        override fun getCount() = rows.size
        override fun getItem(position: Int) = rows[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
            val item = getItem(position)
            return vertical(4, 10).apply {
                val title = item.title + if (item.turn > 0 && item.kind != "file") " · #${item.turn}" else ""
                val tint = when (item.kind) {
                    "done" -> color(R.color.green)
                    "failure" -> color(R.color.danger)
                    "pending" -> muted
                    else -> accent
                }
                addView(label(title, 14f, tint, true).apply { maxLines = 3 })
                space(4)
                addView(label(item.excerpt, 16f).apply { maxLines = 4 })
            }
        }
    }
    results.adapter = adapter
    results.setOnItemClickListener { _, _, position, _ ->
        val item = rows[position]
        detail = sheet("Details") { child ->
            addView(horizontal().apply {
                stretch(action("Copy", false) {
                    getSystemService(ClipboardManager::class.java).setPrimaryClip(ClipData.newPlainText(item.title, item.text))
                    toast("Copied")
                })
                if (writable()) {
                    space(8)
                    stretch(action(if (item.kind == "user") "Reuse text" else "Quote") {
                        child.dismiss()
                        dialog.dismiss()
                        add(item)
                    })
                }
            })
            if (item.fork.isNotEmpty() && writable()) {
                space(8)
                addView(action("Fork from this reply", false) {
                    child.dismiss()
                    dialog.dismiss()
                    branch(item.fork)
                })
            }
            if (item.clipped) addView(label("Showing an excerpt", 14f, muted))
            space(16)
            addView(label(item.title, 16f, ink, true))
            space(12)
            if (item.kind == "assistant") addView(replyView(item.text))
            else addView(label(item.text, 16f).apply {
                if (item.kind == "file" || item.kind == "failure") typeface = Typeface.MONOSPACE
                setLineSpacing(0f, 1.3f)
                setTextIsSelectable(true)
            })
        }
    }
    val pages = horizontal()
    fun load(at: Int) {
        val current = ++generation
        val tab = scope
        val query = field.text.toString().trim()
        rows = emptyList()
        adapter.notifyDataSetChanged()
        pages.removeAllViews()
        val section = sections.getValue(tab)
        val placeholder = if (tab == "messages") "Search the entire conversation" else "Filter $section"
        field.hint = placeholder
        fun showStatus(message: String) {
            val description = "$section · $message"
            info.text = description
        }
        showStatus("Reading conversation…")
        background({ api.sessionReview(session, tab, query, at) }, { data ->
            if (!dialog.isShowing || generation != current) return@background
            if (at > 0 && data.items.isEmpty()) { load(0); return@background }
            rows = data.items
            showStatus(data.caption(tab, at, query.isNotEmpty()))
            adapter.notifyDataSetChanged()
            results.setSelection(0)
            if (at > 0) pages.stretch(action("Previous", false) { load(maxOf(0, at - 30)) })
            if (at + rows.size < data.count) pages.stretch(action("Next", false) { load(at + rows.size) })
        }, {
            if (dialog.isShowing && generation == current) showStatus("Could not read this conversation. Tap Search to retry.")
        })
    }
    addView(reviewChoices { next ->
        if (scope != next) field.setText("")
        scope = next
        load(0)
    })
    space(10)
    addView(horizontal().apply {
        stretch(field)
        space(6)
        addView(action("Search", false) { load(0) })
    })
    field.setOnEditorActionListener { _, action, _ ->
        if (action == EditorInfo.IME_ACTION_SEARCH) { load(0); true } else false
    }
    space(10)
    addView(info)
    addView(results)
    addView(pages)
    load(0)
}

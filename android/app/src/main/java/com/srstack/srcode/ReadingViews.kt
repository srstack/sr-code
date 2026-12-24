package com.srstack.srcode

import android.app.Activity
import android.app.Dialog
import android.graphics.Typeface
import android.view.ActionMode
import android.view.Menu
import android.view.MenuItem
import android.view.View
import android.view.ViewGroup
import android.view.ViewTreeObserver
import android.widget.BaseAdapter
import android.widget.LinearLayout
import android.widget.ListView
import android.widget.TextView

// Leave Android's native Copy and Select All actions in place.
internal fun View.enableQuotes(allowed: () -> Boolean, quote: (String) -> Unit) {
    if (this is ViewGroup) {
        for (i in 0 until childCount) getChildAt(i).enableQuotes(allowed, quote)
    } else if (this is TextView && isTextSelectable) {
        customSelectionActionModeCallback = object : ActionMode.Callback {
            private var action: MenuItem? = null

            override fun onCreateActionMode(mode: ActionMode, menu: Menu): Boolean {
                if (allowed()) action = menu.add("Quote").apply { setShowAsAction(MenuItem.SHOW_AS_ACTION_IF_ROOM) }
                return true
            }

            override fun onPrepareActionMode(mode: ActionMode, menu: Menu) = false
            override fun onDestroyActionMode(mode: ActionMode) { action = null }
            override fun onActionItemClicked(mode: ActionMode, item: MenuItem): Boolean {
                if (item !== action) return false
                val start = minOf(selectionStart, selectionEnd)
                val end = maxOf(selectionStart, selectionEnd)
                if (start >= 0 && end > start && allowed()) {
                    val selection = text.substring(start, end)
                    mode.finish()
                    quote(selection)
                }
                return true
            }
        }
    }
}

internal fun Activity.readerList() = ListView(this).apply {
    divider = null
    layoutParams = LinearLayout.LayoutParams(MATCH, dp(380), 1f)
}

internal fun Activity.searchMessages(turns: List<TurnItem>, review: (String, String) -> Unit, jump: (Int, String) -> Unit): Dialog {
    val messages = turns.map { it.searchText() }
    return sheet("Find in conversation", scroll = false) { dialog ->
        val results = readerList()
        val info = label("", 14f, muted)
        var term = ""
        var hits = emptyList<Pair<Int, String>>()
        val adapter = object : BaseAdapter() {
            override fun getCount() = hits.size
            override fun getItem(position: Int) = hits[position]
            override fun getItemId(position: Int) = getItem(position).first.toLong()
            override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
                val (index, excerpt) = getItem(position)
                val turn = turns[index]
                val role = if (turn.role == "user") "You" else "Reply"
                return vertical(4, 10).apply {
                    addView(label(if (turn.time > 0) "$role · " + chatTime(turn.time) else role, 13f, accent, true))
                    space(4)
                    addView(label(excerpt, 16f))
                }
            }
        }
        results.adapter = adapter
        results.setOnItemClickListener { _, _, position, _ ->
            dialog.dismiss()
            jump(hits[position].first, term)
        }
        fun filter(query: String) {
            term = query.trim()
            val outline = term.isEmpty()
            hits = turns.indices.reversed().mapNotNull { i ->
                if (outline && turns[i].role != "user") null
                else searchExcerpt(messages[i], query)?.let { i to it }
            }
            info.text = when {
                outline -> "Recent prompts · Newest first"
                hits.isEmpty() -> "No matching messages"
                else -> "Matching messages · " + hits.size
            }
            adapter.notifyDataSetChanged()
            results.setSelection(0)
        }
        addView(searchBox("Search loaded messages", ::filter))
        space(8)
        addView(reviewChoices { scope ->
            dialog.dismiss()
            review(scope, if (scope == "messages") term else "")
        })
        space(12)
        addView(info)
        addView(results)
        filter("")
    }
}

// After ListView lays out a long message, use the actual wrapped text layout
// to reveal the matching line. Markdown syntax may only exist in the source.
private fun View.matchTop(term: String): Int? {
    if (visibility != View.VISIBLE) return null
    if (this is TextView && isTextSelectable) {
        val at = text.indexOf(term, ignoreCase = true)
        val lines = layout ?: return null
        if (at >= 0) return totalPaddingTop + lines.getLineTop(lines.getLineForOffset(at))
    } else if (this is ViewGroup) {
        for (i in 0 until childCount) {
            val child = getChildAt(i)
            child.matchTop(term)?.let { return child.top + it - scrollY }
        }
    }
    return null
}

internal fun ListView.revealMessage(position: Int, term: String) {
    setSelectionFromTop(position, 0)
    if (term.isEmpty()) return
    viewTreeObserver.addOnPreDrawListener(object : ViewTreeObserver.OnPreDrawListener {
        override fun onPreDraw(): Boolean {
            viewTreeObserver.removeOnPreDrawListener(this)
            val row = getChildAt(position - firstVisiblePosition) ?: return true
            val y = row.matchTop(term) ?: return true
            if (row.top + y < height * 3 / 4) return true
            setSelectionFromTop(position, height / 3 - y)
            return false
        }
    })
}

internal fun Activity.reviewChanges(patches: List<RecordedPatch>, writable: Boolean, quote: (String) -> Unit): Dialog {
    val rows = patches.flatMap { it.rows() }
    val selected = sortedSetOf<Int>()
    return sheet("Review changes", scroll = false) { dialog ->
        val results = readerList()
        val add = action("Add to draft") {
            if (selected.isNotEmpty()) {
                dialog.dismiss()
                quote(reviewQuote(selected.map { rows[it] }))
            }
        }
        add.available(false)
        val adapter = object : BaseAdapter() {
            override fun getCount() = rows.size
            override fun getItem(position: Int) = rows[position]
            override fun getItemId(position: Int) = position.toLong()
            override fun areAllItemsEnabled() = false
            override fun isEnabled(position: Int) = writable && rows[position].ref.isNotEmpty()
            override fun getView(position: Int, convertView: View?, parent: ViewGroup): View {
                val row = getItem(position)
                val picked = position in selected
                val tint = when {
                    row.heading -> ink
                    row.ref.isEmpty() -> muted
                    row.text.startsWith('+') -> color(R.color.green)
                    else -> color(R.color.danger)
                }
                return vertical(10, if (row.ref.isEmpty() && !row.heading) 4 else 10).apply {
                    if (picked || row.heading) background = round(if (picked) soft else color(R.color.canvas), 10)
                    if (row.ref.isNotEmpty()) {
                        addView(label((if (picked) "✓  " else "") + row.ref, 13f, if (picked) accent else tint, true))
                        space(3)
                    }
                    addView(label(row.text, 15f, tint, row.heading).apply {
                        if (!row.heading) typeface = Typeface.MONOSPACE
                        setLineSpacing(0f, 1.15f)
                    })
                }
            }
        }
        results.adapter = adapter
        results.setOnItemClickListener { _, _, position, _ ->
            if (!selected.add(position)) selected.remove(position)
            add.available(selected.isNotEmpty())
            add.text = if (selected.isEmpty()) "Add to draft" else "Add to draft (" + selected.size + ")"
            adapter.notifyDataSetChanged()
        }
        val selectable = writable && rows.any { it.ref.isNotEmpty() }
        addView(label(if (selectable) "Select changed lines to quote in your draft" else "Recorded patches", 14f, muted))
        space(10)
        addView(results)
        if (selectable) {
            space(12)
            addView(add)
        }
    }
}

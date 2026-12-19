package com.srstack.srcode

import android.app.Activity
import android.app.AlertDialog
import android.content.Intent
import android.graphics.Color
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.text.format.DateUtils
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.*

class MainActivity : Activity() {
    private lateinit var store: ServerStore
    private var server: ServerConfig? = null
    private var sessions = emptyList<SessionItem>()
    private var filter = SessionFilter.All
    private val adapter = SessionAdapter()
    private lateinit var query: EditText
    private lateinit var status: TextView
    private lateinit var tabs: LinearLayout
    private lateinit var create: TextView
    private val handler = Handler(Looper.getMainLooper())
    private var generation = 0
    private var active = false
    private var loading = false
    private val refresh = Runnable { load() }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        store = ServerStore(this)
        showServer(store.current())
    }

    override fun onResume() {
        super.onResume()
        active = true
        // Sign-in can also finish in a chat or the new-session screen.
        server?.let { current ->
            store.get(current.id)?.takeIf { it.url == current.url }?.let { current.cookie = it.cookie }
        }
        load()
    }

    override fun onPause() {
        active = false
        invalidateRequests()
        super.onPause()
    }

    private fun invalidateRequests() {
        handler.removeCallbacks(refresh)
        generation++
        loading = false
    }

    private fun showServer(current: ServerConfig?) {
        invalidateRequests()
        server = current
        sessions = emptyList()
        filter = SessionFilter.All
        adapter.replace(emptyList())
        if (current == null) {
            welcome()
            return
        }
        val root = vertical(18, 0)
        root.isFocusableInTouchMode = true
        root.space(14)
        root.addView(horizontal().apply {
            addView(icon(R.drawable.sr_mark, null), dp(40), dp(40))
            space(10)
            stretch(vertical().apply {
                addView(horizontal().apply {
                    addView(label("SR Code", 19f, ink, true))
                    space(4)
                    addView(icon(R.drawable.ic_down), dp(16), dp(16))
                })
                addView(label(current.name, 13f, muted).single())
                contentDescription = "Servers, ${current.name}"
                setOnClickListener { servers() }
            })
            addView(iconAction(R.drawable.ic_refresh, "Refresh") { load(true) })
        })
        root.space(22)
        create = action("+  New session") {
            startActivity(Intent(this, NewSessionActivity::class.java).putExtra("server_id", current.id))
        }
        create.available(false)
        root.addView(horizontal().apply {
            stretch(heading("Sessions"))
            addView(create)
        })
        root.space(14)
        query = searchBox("Search sessions, agents or folders") { applyFilter() }
        root.addView(query)
        root.space(12)
        tabs = horizontal()
        root.addView(HorizontalScrollView(this).apply {
            isHorizontalScrollBarEnabled = false
            addView(tabs)
        })
        status = label("", 14f, muted).apply {
            gravity = Gravity.CENTER
            setPadding(0, dp(14), 0, dp(10))
        }
        root.addView(status)
        root.stretch(ListView(this).apply {
            divider = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            dividerHeight = dp(10)
            selector = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            setPadding(0, dp(14), 0, dp(18))
            clipToPadding = false
            adapter = this@MainActivity.adapter
            setOnItemClickListener { _, _, i, _ ->
                val session = this@MainActivity.adapter.getItem(i)
                startActivity(Intent(this@MainActivity, ChatActivity::class.java)
                    .putExtra("server_id", current.id).putExtra("session_id", session.id)
                    .putExtra("title", sessionTitle(session)).putExtra("backend", session.backend)
                    .putExtra("read_only", session.readOnly))
            }
        })
        showScreen(root)
        applyFilter()
        if (active) load()
    }

    private fun load(manual: Boolean = false) {
        val current = server ?: return
        if (loading || !active) return
        handler.removeCallbacks(refresh)
        loading = true
        val ticket = generation
        if (manual || sessions.isEmpty()) notice("Updating sessions…")
        val api = ApiClient(current)
        background({
            val all = api.sessions()
            val pending = api.interactions().map { it.sessionId }.toSet()
            all.map { if (it.id in pending) it.copy(pending = true) else it }
        }, { items ->
            if (ticket != generation) return@background
            loading = false
            create.available(true)
            sessions = items
            applyFilter()
            handler.postDelayed(refresh, 10000)
        }, { error ->
            if (ticket != generation) return@background
            loading = false
            if (error is ApiException && error.status == 401) {
                sessions = emptyList()
                create.available(false)
                applyFilter()
                notice("Sign in to continue · Tap refresh to retry")
                handleApiError(error, current, store) { load() }
            } else {
                notice(error.message ?: "Unable to connect")
                handler.postDelayed(refresh, 20000)
            }
        })
    }

    private fun notice(message: String) {
        status.text = message
        status.visibility = if (message.isEmpty()) View.GONE else View.VISIBLE
    }

    private fun applyFilter() {
        tabs.removeAllViews()
        SessionFilter.entries.forEach { item ->
            val count = sessions.count { it.matches(item, "") }
            val selected = item == filter
            val title = if (count > 0) "$item  $count" else item.name
            tabs.addView(label(title, 13f, if (selected) accent else muted, true).apply {
                isSelected = selected
                gravity = Gravity.CENTER
                minHeight = dp(38)
                setPadding(dp(11), 0, dp(11), 0)
                background = ripple(if (selected) soft else Color.TRANSPARENT, 18)
                setOnClickListener { filter = item; applyFilter() }
            })
            tabs.space(3)
        }
        val visible = sessions.filter { it.matches(filter, query.text.toString()) }
        adapter.replace(visible)
        notice(when {
            visible.isNotEmpty() -> ""
            query.text.isNotEmpty() -> "No matches. Try a different search."
            filter == SessionFilter.All -> "Start a new session to see it here."
            filter == SessionFilter.Review -> "Nothing needs your attention."
            else -> "No ${filter.name.lowercase()} sessions."
        })
    }

    private fun welcome() {
        val content = vertical(26, 36).apply {
            gravity = Gravity.CENTER_VERTICAL
            isFocusableInTouchMode = true
            addView(icon(R.drawable.sr_mark, null), dp(68), dp(68))
            space(24)
            addView(heading("Connect to SR Code"))
            space(10)
            addView(label("Choose the server that runs your coding agents.", 16f, muted))
            space(32)
            addView(label("Server address", 14f, ink, true))
            space(8)
            val url = serverInput(getString(R.string.default_server))
            addView(url)
            space(18)
            addView(action("Connect") { saveServer(null, "", url) {} })
        }
        showScreen(ScrollView(this).apply { isFillViewport = true; addView(content) })
    }

    private fun serverInput(value: String) = input("https://server.example.com").apply {
        inputType = InputType.TYPE_CLASS_TEXT or InputType.TYPE_TEXT_VARIATION_URI
        setText(value)
    }

    private fun servers() = sheet("Servers") { dialog ->
        store.list().forEach { item ->
            val selected = item.id == server?.id
            addView(horizontal().apply {
                setPadding(dp(12), dp(14), dp(12), dp(14))
                background = ripple(if (selected) soft else paper)
                addView(icon(R.drawable.ic_server, if (selected) accent else muted), dp(22), dp(22))
                space(12)
                stretch(vertical().apply {
                    addView(label(item.name, 16f, ink, true).single())
                    space(3)
                    addView(label(item.url, 13f, muted))
                })
                if (selected) addView(icon(R.drawable.ic_check, accent), dp(22), dp(22))
                setOnClickListener { dialog.dismiss(); store.select(item.id); showServer(item) }
            })
        }
        space(14)
        addView(action("Add server") { dialog.dismiss(); editServer(null) })
        space(10)
        addView(action("Edit current server", false) { dialog.dismiss(); editServer(server) })
    }

    private fun editServer(item: ServerConfig?) {
        sheet(if (item == null) "Add server" else "Edit server") { dialog ->
            val name = input("Name (optional)").apply { setText(item?.name.orEmpty()) }
            val url = serverInput(item?.url.orEmpty())
            addView(name)
            space(10)
            addView(url)
            space(14)
            addView(action("Save and connect") { saveServer(item, name.text.toString(), url) { dialog.dismiss() } })
            if (item != null) {
                space(10)
                addView(action("Remove from device", false) {
                    AlertDialog.Builder(this@MainActivity).setTitle("Remove ${item.name}?")
                        .setMessage("This also removes its saved login from this device.")
                        .setPositiveButton("Remove") { _, _ ->
                            store.delete(item.id)
                            dialog.dismiss()
                            showServer(store.current())
                        }.setNegativeButton("Cancel", null).show()
                }.apply { setTextColor(color(R.color.danger)) })
            }
        }
    }

    private fun saveServer(item: ServerConfig?, name: String, field: EditText, done: () -> Unit) {
        val url = try { normalizeBaseUrl(field.text.toString()) } catch (e: IllegalArgumentException) {
            field.error = e.message
            return
        }
        fun save() {
            val title = name.ifBlank { java.net.URI(url).host }
            if (item == null) store.add(title, url) else store.update(item.id, title, url)
            done()
            showServer(store.current())
        }
        if (url.startsWith("https://")) save() else AlertDialog.Builder(this)
            .setTitle("Unencrypted connection")
            .setMessage("Sign-in details and messages can be intercepted on HTTP. Only continue on a trusted network.\n\n$url")
            .setPositiveButton("Connect") { _, _ -> save() }.setNegativeButton("Cancel", null).show()
    }

    private inner class Row : LinearLayout(this@MainActivity) {
        val top = horizontal()
        val title = label("", 17f, ink, true).apply { maxLines = 2; ellipsize = android.text.TextUtils.TruncateAt.END }
        val folder = label("", 13f, muted).single()
        val age = label("", 12f, muted)
        init {
            orientation = VERTICAL
            background = ripple(paper, 18, edge)
            setPadding(dp(16), dp(12), dp(16), dp(15))
            addView(top)
            space(8)
            addView(title)
            space(10)
            addView(horizontal().apply {
                addView(icon(R.drawable.ic_folder), dp(16), dp(16))
                space(6)
                stretch(folder)
                addView(age)
            })
        }

        fun bind(item: SessionItem) {
            val tint = when {
                item.review -> color(R.color.amber)
                item.running -> color(R.color.green)
                item.unread -> accent
                else -> muted
            }
            top.removeAllViews()
            top.addView(agentIcon(item.backend), dp(32), dp(32))
            top.space(6)
            top.stretch(label(agentDisplayName(item.backend), 14f, ink, true).single())
            top.addView(label("●  ${item.stateLabel}", 12f, tint, true).apply {
                background = round((tint and 0xffffff) or 0x16000000, 14)
                setPadding(dp(10), dp(5), dp(10), dp(5))
            })
            title.text = sessionTitle(item)
            folder.text = listOf(item.cwd.trimEnd('/').substringAfterLast('/'), if (item.autoApprove) "Auto" else "Ask")
                .filter { it.isNotBlank() }.joinToString("  ·  ")
            age.text = if (item.updatedAt <= 0) "" else DateUtils.getRelativeTimeSpanString(
                item.updatedAt, System.currentTimeMillis(), DateUtils.MINUTE_IN_MILLIS, DateUtils.FORMAT_ABBREV_RELATIVE)
        }
    }

    private inner class SessionAdapter : BaseAdapter() {
        private var items = emptyList<SessionItem>()
        fun replace(value: List<SessionItem>) {
            if (items == value) return
            items = value
            notifyDataSetChanged()
        }
        override fun getCount() = items.size
        override fun getItem(position: Int) = items[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View =
            (convertView as? Row ?: Row()).apply { bind(getItem(position)) }
    }
}

package com.srstack.srcode

import android.app.AlertDialog
import android.app.Dialog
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

class MainActivity : ComposerActivity() {
    private var workspace: Workspace? = null
    private var chat: ChatPane? = null
    private var login: Dialog? = null
    private val drafts = mutableMapOf<String, Bundle>()
    private val sending = mutableSetOf<String>()
    private val back by lazy {
        if (android.os.Build.VERSION.SDK_INT >= 33) android.window.OnBackInvokedCallback { closeChat() } else null
    }
    private companion object { const val NEW_SESSION = 22 }

    private lateinit var store: ServerStore
    private var server: ServerConfig? = null
    private var sessions = emptyList<SessionItem>()
    private var labels = emptyMap<String, String>()
    private var workspacePins = emptyList<String>()
    private lateinit var sessionList: ListView
    private val collapsed = mutableSetOf<String>()
    private val filteredCollapsed = mutableSetOf<String>()
    private val hiddenGroups get() =
        if (filter == SessionFilter.All && query.text.isBlank()) collapsed else filteredCollapsed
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
        val current = store.current()
        showServer(current)
        if (current != null && current.id == savedInstanceState?.getString("server") &&
            current.url == savedInstanceState.getString("url")) {
            filter = SessionFilter.entries.firstOrNull { it.name == savedInstanceState.getString("filter") }
                ?: SessionFilter.All
            collapsed.addAll(savedInstanceState.getStringArrayList("collapsed").orEmpty())
            query.setText(savedInstanceState.getString("query"))
            filteredCollapsed.addAll(savedInstanceState.getStringArrayList("filteredCollapsed").orEmpty())
            savedInstanceState.getBundle("target")?.let { openChat(it, savedInstanceState.getBundle("composer")) }
        }
    }

    override fun onResume() {
        super.onResume()
        active = true
        // Sign-in can also finish in a chat or the new-session screen.
        server?.let { current ->
            store.get(current.id)?.takeIf { it.url == current.url }?.let { current.cookie = it.cookie }
        }
        load()
        chat?.resume()
    }

    override fun onSaveInstanceState(out: Bundle) {
        super.onSaveInstanceState(out)
        val current = server ?: return
        out.putString("server", current.id)
        out.putString("url", current.url)
        out.putString("query", query.text.toString())
        out.putString("filter", filter.name)
        out.putStringArrayList("collapsed", ArrayList(collapsed))
        out.putStringArrayList("filteredCollapsed", ArrayList(filteredCollapsed))
        chat?.let {
            out.putBundle("target", it.target)
            out.putBundle("composer", it.saveDraft())
        }
    }

    override fun onPause() {
        active = false
        chat?.pause()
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
        closeChat()
        login?.dismiss()
        drafts.clear()
        sending.clear()
        workspace = null
        server = current
        sessions = emptyList()
        filter = SessionFilter.All
        labels = emptyMap()
        collapsed.clear()
        filteredCollapsed.clear()
        adapter.replace(emptyList())
        if (current == null) {
            welcome()
            return
        }
        workspacePins = store.workspacePins(current.id)
        val root = vertical(14, 0)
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
        create = action("+  New session") { newSession() }
        create.available(false)
        root.addView(horizontal().apply {
            val title = heading("Sessions").single()
            stretch(title)
            addView(create)
            addOnLayoutChangeListener { _, left, _, right, _, _, _, _, _ ->
                val compact = right - left < dp(310)
                val text = if (compact) "+  New" else "+  New session"
                if (text != create.text.toString()) create.text = text
                create.contentDescription = "New session"
            }
        })
        root.space(14)
        query = searchBox("Search sessions or folders") {
            filteredCollapsed.clear()
            applyFilter()
        }
        root.addView(query)
        root.space(12)
        tabs = horizontal().apply { background = round(paper, 14, edge) }
        root.addView(tabs)
        status = label("", 14f, muted).apply {
            gravity = Gravity.CENTER
            setPadding(0, dp(14), 0, dp(10))
        }
        root.addView(status)
        sessionList = ListView(this).apply {
            divider = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            dividerHeight = dp(6)
            selector = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            setPadding(0, dp(4), 0, dp(18))
            clipToPadding = false
            adapter = this@MainActivity.adapter
            setOnItemClickListener { _, _, i, _ ->
                when (val row = this@MainActivity.adapter.getItem(i)) {
                    is SessionRow.Header -> toggleGroup(row)
                    is SessionRow.Chat -> openChat(Bundle().apply {
                        putString("session_id", row.session.id)
                        putString("title", sessionTitle(row.session))
                        putString("backend", row.session.backend)
                        putBoolean("read_only", row.session.readOnly)
                    })
                }
            }
        }
        root.stretch(sessionList)
        workspace = Workspace(this, root).also { showScreen(it) }
        applyFilter()
        if (active) load()
    }

    private fun toggleGroup(row: SessionRow.Header) {
        if (row.collapsed) hiddenGroups.remove(row.cwd) else hiddenGroups.add(row.cwd)
        updateRows()
    }

    private fun toggleWorkspacePin(cwd: String) {
        val current = server ?: return
        workspacePins = togglePin(workspacePins, cwd)
        store.saveWorkspacePins(current.id, workspacePins)
        updateRows()
        if (cwd in workspacePins) sessionList.setSelection(0)
    }

    private fun newSession(cwd: String? = null) {
        val current = server ?: return
        if (!create.isEnabled) return
        startActivityForResult(Intent(this, NewSessionActivity::class.java)
            .putExtra("server_id", current.id).putExtra("workspace", cwd), NEW_SESSION)
    }

    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        if (requestCode == NEW_SESSION && resultCode == RESULT_OK && data != null &&
            data.getStringExtra("server_id") == server?.id) {
            filter = SessionFilter.All
            data.getStringExtra("workspace")?.let { collapsed.remove(it) }
            query.text.clear()
            data.extras?.let { openChat(it) }
        }
    }

    private fun openChat(target: Bundle, restored: Bundle? = null) {
        val current = server ?: return
        val id = target.getString("session_id") ?: return
        if (id == chat?.sessionId) return
        closeChat()
        val draft = restored ?: drafts.remove(id)
        selectImage(draft?.getString("image")?.let(android.net.Uri::parse))
        val pane = ChatPane(this, current, target, draft)
        chat = pane
        pane.onAttachmentChanged()
        workspace?.show(pane.view)
        adapter.notifyDataSetChanged()
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.registerOnBackInvokedCallback(0, requireNotNull(back))
        }
        if (active) pane.resume()
    }

    internal fun closeChat() {
        val pane = chat ?: return
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.unregisterOnBackInvokedCallback(requireNotNull(back))
        }
        val draft = pane.saveDraft()
        if (!draft.getString("draft").isNullOrEmpty() || draft.getString("image") != null) {
            drafts[pane.sessionId] = draft
        }
        pane.close()
        chat = null
        selectImage(null)
        workspace?.show(null)
        adapter.notifyDataSetChanged()
    }

    @Suppress("DEPRECATION", "OVERRIDE_DEPRECATION")
    override fun onBackPressed() {
        if (chat != null) closeChat() else super.onBackPressed()
    }

    override fun onAttachmentChanged() {
        chat?.onAttachmentChanged()
    }

    internal fun isSending(id: String) = id in sending

    // A send can finish while a different session is on screen. Only clear the
    // submitted draft, never an edit made since or a different server's data.
    internal fun sendMessage(current: ServerConfig, id: String, text: String, image: PickedImage?, after: String) {
        if (current !== server || !sending.add(id)) return
        onAttachmentChanged()
        background({ ApiClient(current).send(id, text.trim(), after, image) }, { queued ->
            if (server !== current) return@background
            sending.remove(id)
            val visible = chat?.takeIf { it.sessionId == id }
            if (visible != null) {
                visible.sent(text, image)
            } else drafts[id]?.let { draft ->
                if (draft.getString("draft") == text) draft.remove("draft")
                if (draft.getString("image") == image?.uri?.toString()) draft.remove("image")
            }
            if (queued) toast("Message queued")
            load()
        }, { error ->
            if (server !== current) return@background
            sending.remove(id)
            onAttachmentChanged()
            chatError(error)
        })
    }

    internal fun chatError(error: Exception) {
        val current = server ?: return
        if (login?.isShowing == true) return
        login = handleApiError(error, current, store) {
            load()
            chat?.resume()
        }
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
            val paths = items.mapTo(linkedSetOf()) { it.cwd }
            if (paths != labels.keys) labels = workspaceLabels(paths)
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
                chatError(error)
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
            val tint = if (selected) accent else muted
            tabs.stretch(vertical(0, 6).apply {
                isSelected = selected
                gravity = Gravity.CENTER
                minimumHeight = dp(50)
                background = ripple(if (selected) soft else Color.TRANSPARENT, 14)
                addView(label(count.toString(), 16f, tint, true).apply { gravity = Gravity.CENTER })
                space(2)
                addView(label(item.name, 12f, tint, selected).apply {
                    gravity = Gravity.CENTER
                    maxLines = 1
                    setAutoSizeTextTypeUniformWithConfiguration(10, 12, 1, android.util.TypedValue.COMPLEX_UNIT_SP)
                }, MATCH, dp(18))
                setOnClickListener {
                    if (filter != item) filteredCollapsed.clear()
                    filter = item
                    applyFilter()
                }
            })
        }
        updateRows()
    }

    private fun updateRows() {
        val visible = sessionRows(sessions, labels, filter, query.text.toString(), hiddenGroups, workspacePins)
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
        showScreen(ScrollView(this).apply {
            isFillViewport = true
            addView(content)
            addOnLayoutChangeListener { _, left, _, right, _, _, _, _, _ ->
                val inset = maxOf(dp(26), (right - left - dp(420)) / 2)
                content.setPadding(inset, dp(36), inset, dp(36))
            }
        })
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
                setOnClickListener {
                    dialog.dismiss()
                    if (!selected) {
                        store.select(item.id)
                        showServer(item)
                    }
                }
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

    private inner class GroupRow : LinearLayout(this@MainActivity) {
        private val arrow = icon(R.drawable.ic_down)
        private val name = label("", 15f, ink, true).single().apply {
            ellipsize = android.text.TextUtils.TruncateAt.START
        }
        private val count = label("", 13f, muted, true)
        private val pin = icon(R.drawable.ic_pin).apply {
            setPadding(dp(12), dp(12), dp(12), dp(12))
            isFocusable = false
        }
        private val add = label("+", 23f, accent).apply {
            gravity = Gravity.CENTER
            background = ripple(Color.TRANSPARENT, 16)
            isFocusable = false
        }

        init {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            background = ripple(Color.TRANSPARENT, 12)
            addView(arrow, dp(18), dp(18))
            space(6)
            addView(icon(R.drawable.ic_folder, accent), dp(18), dp(18))
            space(8)
            stretch(name)
            space(6)
            addView(count)
            addView(pin, dp(44), dp(44))
            addView(add, dp(44), dp(44))
        }

        fun bind(item: SessionRow.Header) {
            arrow.rotation = if (item.collapsed) -90f else 0f
            name.text = item.label
            tooltipText = item.cwd.ifBlank { item.label }
            count.text = "%d".format(item.count)
            val verb = if (item.collapsed) "Expand" else "Collapse"
            val unit = if (item.count == 1) "session" else "sessions"
            contentDescription = "$verb ${item.label}, ${count.text} $unit"
            setOnClickListener { toggleGroup(item) }
            val pinLabel = if (item.pinned) "Unpin workspace" else "Pin workspace"
            pin.contentDescription = "$pinLabel ${item.label}"
            pin.tooltipText = pinLabel
            pin.isSelected = item.pinned
            pin.setColorFilter(if (item.pinned) accent else muted)
            pin.background = ripple(if (item.pinned) soft else Color.TRANSPARENT, 16)
            pin.setOnClickListener { toggleWorkspacePin(item.cwd) }
            add.visibility = if (item.cwd.isBlank()) View.GONE else View.VISIBLE
            add.contentDescription = "New session in ${item.label}"
            add.setOnClickListener { newSession(item.cwd) }
        }
    }

    private inner class Row : LinearLayout(this@MainActivity) {
        private val top = horizontal()
        private val title = label("", 16f, ink, true).apply {
            maxLines = 2
            ellipsize = android.text.TextUtils.TruncateAt.END
        }
        private val mode = label("", 12f, muted).single()
        private val age = label("", 12f, muted)
        init {
            orientation = VERTICAL
            setPadding(dp(12), dp(9), dp(12), dp(10))
            addView(top)
            space(5)
            addView(title)
            space(6)
            addView(horizontal().apply {
                stretch(mode)
                addView(age)
            })
        }

        fun bind(item: SessionItem) {
            isActivated = chat?.sessionId == item.id
            background = if (isActivated) ripple(soft, 18, accent) else ripple(paper, 18, edge)
            val tint = when {
                item.review -> color(R.color.amber)
                item.running -> color(R.color.green)
                item.unread -> accent
                else -> muted
            }
            top.removeAllViews()
            top.addView(agentIcon(item.backend), dp(28), dp(28))
            top.space(6)
            val agent = if (item.backend == "dsh") "DeepSeek" else agentDisplayName(item.backend)
            top.stretch(label(agent, 14f, ink, true).single())
            top.space(4)
            top.addView(label("●  ${item.stateLabel}", 12f, tint, true).apply {
                background = round((tint and 0xffffff) or 0x16000000, 14)
                setPadding(dp(10), dp(5), dp(10), dp(5))
            })
            title.text = sessionTitle(item)
            mode.text = when {
                item.readOnly -> "Read only"
                item.autoApprove -> "Auto-approve"
                else -> "Ask first"
            }
            age.text = if (item.updatedAt <= 0) "" else DateUtils.getRelativeTimeSpanString(
                item.updatedAt, System.currentTimeMillis(), DateUtils.MINUTE_IN_MILLIS, DateUtils.FORMAT_ABBREV_RELATIVE)
        }
    }

    private inner class SessionAdapter : BaseAdapter() {
        private var items = emptyList<SessionRow>()
        fun replace(value: List<SessionRow>) {
            if (items == value) return
            items = value
            notifyDataSetChanged()
        }
        override fun getCount() = items.size
        override fun getItem(position: Int) = items[position]
        override fun getItemId(position: Int) = position.toLong()
        override fun getViewTypeCount() = 2
        override fun getItemViewType(position: Int) = if (getItem(position) is SessionRow.Header) 0 else 1
        override fun getView(position: Int, convertView: View?, parent: ViewGroup): View =
            when (val row = getItem(position)) {
                is SessionRow.Header -> (convertView as? GroupRow ?: GroupRow()).apply { bind(row) }
                is SessionRow.Chat -> (convertView as? Row ?: Row()).apply { bind(row.session) }
            }
    }
}

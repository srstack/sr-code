package com.srstack.srcode

import android.app.AlertDialog
import android.app.Dialog
import android.content.Intent
import android.graphics.Color
import android.os.Bundle
import android.os.Handler
import android.os.Looper
import android.text.InputType
import android.view.inputmethod.InputMethodManager
import android.view.Gravity
import android.view.View
import android.view.ViewGroup
import android.widget.*

class MainActivity : ComposerActivity() {
    private var workspace: Workspace? = null
    private var chat: ChatPane? = null
    private var login: Dialog? = null
    private val drafts = mutableMapOf<String, Bundle>()
    private val failedSends = mutableSetOf<String>()
    private val sending = mutableMapOf<String, String>()
    private val back by lazy {
        if (android.os.Build.VERSION.SDK_INT >= 33) android.window.OnBackInvokedCallback { closeChat() } else null
    }
    private companion object {
        const val NEW_SESSION = 22
        const val EXPORT_MARKDOWN = 23
    }
    private var exportId: String? = null
    private var exportServer: String? = null
    internal fun exportConversation(id: String) {
        exportId = id
        exportServer = server?.id
        val intent = Intent(Intent.ACTION_CREATE_DOCUMENT).apply {
            addCategory(Intent.CATEGORY_OPENABLE)
            type = "text/markdown"
            putExtra(Intent.EXTRA_TITLE, "sr-code-conversation.md")
        }
        try { startActivityForResult(intent, EXPORT_MARKDOWN) }
        catch (_: android.content.ActivityNotFoundException) { toast("No document picker available") }
    }

    private lateinit var store: ServerStore
    private var server: ServerConfig? = null
    private var sessions = emptyList<SessionItem>()
    private var labels = emptyMap<String, String>()
    private var workspacePins = emptyList<String>()
    private lateinit var sessionList: ListView
    private val expandedAgents = mutableSetOf<String>()
    private val expandedRuns = mutableSetOf<String>()
    private val collapsed = mutableSetOf<String>()
    private val filteredCollapsed = mutableSetOf<String>()
    private var automationsExpanded = false
    private var filteredAutomationsCollapsed = false
    private val unfiltered get() = filter == SessionFilter.All && query.text.isBlank()
    private val hiddenGroups get() = if (unfiltered) collapsed else filteredCollapsed
    private var filter = SessionFilter.All
    private val adapter = SessionAdapter()
    private lateinit var query: EditText
    private lateinit var status: TextView
    private lateinit var tabs: InboxFilters
    private lateinit var archiveFilter: TextView
    private lateinit var create: TextView
    private lateinit var search: LinearLayout
    private var revealed: InboxRow? = null
    private val snippets = mutableMapOf<String, Pair<Long, String>>()
    private val handler = Handler(Looper.getMainLooper())
    private var generation = 0
    private var active = false
    private var loading = false
    private val refresh = Runnable { load() }

    override fun onCreate(savedInstanceState: Bundle?) {
        super.onCreate(savedInstanceState)
        exportId = savedInstanceState?.getString("exportId")
        exportServer = savedInstanceState?.getString("exportServer")
        store = ServerStore(this)
        val current = store.current()
        showServer(current)
        if (current != null && current.id == savedInstanceState?.getString("server") &&
            current.url == savedInstanceState.getString("url")) {
            filter = SessionFilter.entries.firstOrNull { it.name == savedInstanceState.getString("filter") }
                ?: SessionFilter.All
            collapsed.addAll(savedInstanceState.getStringArrayList("collapsed").orEmpty())
            query.setText(savedInstanceState.getString("query"))
            if (query.text.isNotEmpty()) search.visibility = View.VISIBLE
            filteredCollapsed.addAll(savedInstanceState.getStringArrayList("filteredCollapsed").orEmpty())
            expandedAgents.addAll(savedInstanceState.getStringArrayList("expandedAgents").orEmpty())
            expandedRuns.addAll(savedInstanceState.getStringArrayList("expandedRuns").orEmpty())
            automationsExpanded = savedInstanceState.getBoolean("automationsExpanded")
            filteredAutomationsCollapsed = savedInstanceState.getBoolean("filteredAutomationsCollapsed")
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
        out.putString("exportId", exportId)
        out.putString("exportServer", exportServer)
        val current = server ?: return
        out.putString("server", current.id)
        out.putString("url", current.url)
        out.putString("query", query.text.toString())
        out.putString("filter", filter.name)
        out.putStringArrayList("expandedAgents", ArrayList(expandedAgents))
        out.putStringArrayList("expandedRuns", ArrayList(expandedRuns))
        out.putBoolean("automationsExpanded", automationsExpanded)
        out.putBoolean("filteredAutomationsCollapsed", filteredAutomationsCollapsed)
        out.putStringArrayList("collapsed", ArrayList(collapsed))
        out.putStringArrayList("filteredCollapsed", ArrayList(filteredCollapsed))
        chat?.let {
            out.putBundle("target", it.target)
            out.putBundle("composer", it.saveDraft())
        }
    }

    override fun onDestroy() {
        chat?.close()
        super.onDestroy()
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
        snippets.clear()
        revealed = null
        sending.clear()
        failedSends.clear()
        workspace = null
        server = current
        sessions = emptyList()
        filter = SessionFilter.All
        labels = emptyMap()
        expandedAgents.clear()
        expandedRuns.clear()
        collapsed.clear()
        filteredCollapsed.clear()
        automationsExpanded = false
        filteredAutomationsCollapsed = false
        adapter.replace(emptyList())
        if (current == null) {
            welcome()
            return
        }
        workspacePins = store.workspacePins(current.id)
        val root = vertical().apply {
            isFocusableInTouchMode = true
            setBackgroundColor(color(R.color.canvas))
        }
        create = action("New chat") { newSession() }.apply {
            background = ripple(BLUE, 28)
            setPadding(dp(10), dp(10), dp(10), dp(10))
            val pen = getDrawable(R.drawable.ic_compose)?.mutate()?.apply {
                setTint(Color.WHITE)
                setBounds(0, 0, dp(20), dp(20))
            }
            setCompoundDrawablesRelative(pen, null, null, null)
            compoundDrawablePadding = dp(9)
        }
        create.available(false)
        val logo = icon(R.drawable.sr_mark, null)
        val toolbar = horizontal().apply {
            setPadding(dp(18), dp(14), dp(10), dp(8))
            stretch(horizontal().apply {
                addView(logo, dp(36), dp(36))
                space(10)
                stretch(vertical().apply {
                    addView(label("SR Code", 20f, ink, true).single())
                    space(2)
                    addView(label(current.name + " ▾", 13f, muted).single())
                })
                minimumHeight = dp(48)
                background = ripple(Color.TRANSPARENT)
                contentDescription = "Servers, ${current.name}"
                setOnClickListener { servers() }
            })
            addView(toolbarButton(R.drawable.ic_folder, "Jump to workspace") { jumpToWorkspace() }, dp(44), dp(44))
            addView(toolbarButton(R.drawable.ic_search, "Search sessions") {
                search.visibility = View.VISIBLE
                query.requestFocus()
                query.post { getSystemService(InputMethodManager::class.java).showSoftInput(query, 0) }
            }, dp(44), dp(44))
        }
        toolbar.addOnLayoutChangeListener { _, l, _, r, _, _, _, _, _ ->
            logo.visibility = if (r - l < dp(286)) View.GONE else View.VISIBLE
        }
        root.addView(toolbar)
        query = searchBox("Search chats or folders") {
            filteredCollapsed.clear()
            filteredAutomationsCollapsed = false
            applyFilter()
        }
        search = horizontal().apply {
            visibility = View.GONE
            setPadding(dp(12), dp(4), dp(4), dp(8))
            stretch(query)
            addView(iconAction(R.drawable.ic_close, "Close search") {
                query.text.clear()
                dismissKeyboard()
                visibility = View.GONE
            }.apply { background = ripple(Color.TRANSPARENT) })
        }
        root.addView(search)
        tabs = InboxFilters(this, ::selectFilter)
        root.addView(tabs)
        status = label("", 14f, muted).apply {
            gravity = Gravity.CENTER
            setPadding(dp(16), dp(14), dp(16), dp(10))
        }
        root.addView(status)
        sessionList = ListView(this).apply {
            scrollBarStyle = View.SCROLLBARS_OUTSIDE_OVERLAY
            divider = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            dividerHeight = 0
            selector = android.graphics.drawable.ColorDrawable(Color.TRANSPARENT)
            setPadding(dp(12), 0, dp(12), dp(4))
            clipToPadding = false
            adapter = this@MainActivity.adapter
            setOnScrollListener(object : AbsListView.OnScrollListener {
                override fun onScrollStateChanged(view: AbsListView, state: Int) {
                    if (state != AbsListView.OnScrollListener.SCROLL_STATE_IDLE) revealed?.close()
                }
                override fun onScroll(view: AbsListView, first: Int, count: Int, total: Int) = Unit
            })
        }
        root.stretch(sessionList)
        archiveFilter = action("Archived", false) {
            selectFilter(if (filter == SessionFilter.Archived) SessionFilter.All else SessionFilter.Archived)
        }.apply {
            setPadding(dp(6), dp(8), dp(6), dp(8))
            val archive = getDrawable(R.drawable.ic_archive)?.mutate()?.apply {
                setTint(muted)
                setBounds(0, 0, dp(19), dp(19))
            }
            setCompoundDrawablesRelative(archive, null, null, null)
            compoundDrawablePadding = dp(6)
        }
        root.addView(dividerLine(), MATCH, 1)
        root.addView(horizontal().apply {
            setPadding(dp(10), dp(10), dp(12), dp(10))
            stretch(archiveFilter)
            space(8)
            stretch(create)
        })
        workspace = Workspace(this, root) { newSession() }.also { showScreen(it) }
        applyFilter()
        if (active) load()
    }

    private fun dismissKeyboard() {
        currentFocus?.let {
            getSystemService(InputMethodManager::class.java).hideSoftInputFromWindow(it.windowToken, 0)
            it.clearFocus()
        }
    }

    fun openSession(item: SessionItem) {
        dismissKeyboard()
        revealed?.close()
        openChat(Bundle().apply {
            putString("session_id", item.id)
            putString("title", sessionTitle(item))
            putString("backend", item.backend)
            putBoolean("read_only", item.readOnly)
        })
    }

    internal fun readReceipt(id: String, stamp: String) {
        if (sessions.none { it.id == id && it.unreadAt == stamp }) return
        sessions = sessions.map { if (it.id == id) it.copy(unreadAt = "") else it }
        applyFilter()
        invalidateRequests()
        load()
    }

    internal fun rememberSnippet(item: SessionItem, last: TurnItem?) {
        val value = item.activityAt to last?.snippet().orEmpty()
        if (snippets.put(item.id, value) != value) adapter.notifyDataSetChanged()
    }

    internal fun toggleArchive(item: SessionItem) {
        val current = server ?: return
        val api = ApiClient(current)
        background({
            api.archive(item.id, !item.archived)
            if (item.archived && api.sessionInfo(item.id).archived) {
                throw java.io.IOException("This session is still archived in ${agentDisplayName(item.backend)}.")
            }
        }, {
            if (server !== current) return@background
            sessions = sessions.map { if (it.id == item.id) it.copy(archived = !item.archived) else it }
            applyFilter()
            toast(if (item.archived) "Session restored" else "Session archived")
            if (active) chat?.takeIf { it.sessionId == item.id }?.resume()
            invalidateRequests()
            load()
        }, { if (server === current) chatError(it) })
    }

    private fun toggleBranch(expanded: MutableSet<String>, id: String) {
        if (!expanded.add(id)) expanded.remove(id)
        updateRows()
    }

    private fun jumpToWorkspace() {
        val groups = adapter.headers()
        if (groups.isEmpty()) return toast("No workspaces in this view")
        sheet("Jump to workspace") { dialog ->
            val choices = vertical()
            fun show(term: String) {
                choices.removeAllViews()
                for (row in groups) {
                    if (!row.cwd.contains(term, true) && !row.label.contains(term, true)) continue
                    choices.addView(horizontal().apply {
                        minimumHeight = dp(54)
                        background = ripple(Color.TRANSPARENT)
                        addView(icon(if (row.pinned) R.drawable.ic_pin else R.drawable.ic_folder, accent), dp(20), dp(20))
                        space(12)
                        stretch(label(row.label, 16f, ink, true))
                        addView(label(row.count.toString(), 14f, muted))
                        setOnClickListener {
                            dialog.dismiss()
                            val current = adapter.headers().find { it.cwd == row.cwd && it.automation == row.automation }
                            if (current != null) {
                                if (current.collapsed) toggleGroup(current)
                                sessionList.setSelectionFromTop(adapter.position(current), 0)
                            }
                        }
                    })
                }
                if (choices.childCount == 0) choices.addView(label("No matches", 14f, muted))
            }
            if (groups.size > 5) {
                addView(searchBox("Find workspace", ::show))
                space(10)
            }
            addView(choices)
            show("")
        }
    }

    private fun toggleGroup(row: SessionRow.Header) {
        if (row.automation) {
            if (unfiltered) automationsExpanded = row.collapsed
            else filteredAutomationsCollapsed = !row.collapsed
        } else if (row.collapsed) hiddenGroups.remove(row.cwd) else hiddenGroups.add(row.cwd)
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
        if (requestCode == EXPORT_MARKDOWN) {
            val id = exportId ?: return
            exportId = null
            val current = server?.takeIf { it.id == exportServer } ?: return
            val uri = data?.data?.takeIf { resultCode == RESULT_OK && it.scheme == "content" } ?: return
            background({
                val output = contentResolver.openOutputStream(uri) ?: throw java.io.IOException("Cannot open document")
                output.use { ApiClient(current).exportMarkdown(id, it) }
            }, { toast("Markdown saved") }, ::chatError)
            return
        }
        if (requestCode == NEW_SESSION && resultCode == RESULT_OK && data != null &&
            data.getStringExtra("server_id") == server?.id) {
            filter = SessionFilter.All
            data.getStringExtra("workspace")?.let { collapsed.remove(it) }
            query.text.clear()
            search.visibility = View.GONE
            data.extras?.let { openChat(it) }
        }
    }

    private fun openChat(target: Bundle, restored: Bundle? = null) {
        val current = server ?: return
        val id = target.getString("session_id") ?: return
        if (id == chat?.sessionId) return
        closeChat()
        val draft = restored ?: drafts.remove(id)
        restoreImages(draft)
        val pane = ChatPane(this, current, target, draft)
        chat = pane
        pane.onAttachmentChanged()
        workspace?.show(pane.view, pane::setPaneMode)
        adapter.notifyDataSetChanged()
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.registerOnBackInvokedCallback(0, requireNotNull(back))
        }
        if (active) pane.resume()
    }

    internal fun toggleSidebar() { workspace?.toggleSidebar() }

    internal fun closeChat() {
        val pane = chat ?: return
        if (android.os.Build.VERSION.SDK_INT >= 33) {
            onBackInvokedDispatcher.unregisterOnBackInvokedCallback(requireNotNull(back))
        }
        dismissKeyboard()
        val draft = pane.saveDraft()
        if (!draft.getString("draft").isNullOrEmpty() || !draft.getStringArrayList("images").isNullOrEmpty()) {
            drafts[pane.sessionId] = draft
        }
        if (pane.sessionId !in drafts) failedSends.remove(pane.sessionId)
        pane.close()
        chat = null
        setImages(emptyList())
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

    internal fun sendFailed(id: String) = id in failedSends
    internal fun sendStatus(id: String) = sending[id]

    // A send can finish while a different session is on screen. Only clear the
    // submitted draft, never an edit made since or a different server's data.
    internal fun sendMessage(current: ServerConfig, id: String, text: String, images: List<PickedImage>, after: String, insert: Boolean, model: String) {
        if (current !== server || id in sending) return
        failedSends.remove(id)
        sending[id] = "Sending…"
        onAttachmentChanged()
        background({
            ApiClient(current).send(id, text.trim(), after, images, insert, model) { index ->
                runOnUiThread {
                    if (current === server && id in sending) {
                        sending[id] = "Uploading image $index of ${images.size}…"
                        if (chat?.sessionId == id) onAttachmentChanged()
                    }
                }
            }
        }, { result ->
            if (server !== current) return@background
            sending.remove(id)
            val visible = chat?.takeIf { it.sessionId == id }
            if (result is SendResult.Blocked) {
                visible?.blocked(result.state)
                if (visible == null) toast("Check the message queue. Your draft was kept.")
                return@background
            }
            if (visible != null) {
                visible.sent(text, images, result.state, model)
            } else drafts[id]?.let { draft ->
                if (draft.getString("draft") == text) draft.remove("draft")
                draft.getStringArrayList("images")?.removeAll(images.map { it.uri.toString() }.toSet())
            }
            adapter.notifyDataSetChanged()
            if (insert) toast("Inserted into current turn")
            else if (result is SendResult.Accepted && result.queued) toast("Message queued")
            load()
        }, { error ->
            if (server !== current) return@background
            sending.remove(id)
            failedSends.add(id)
            chat?.takeIf { it.sessionId == id }?.refreshDelivery()
            adapter.notifyDataSetChanged()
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
            val all = api.sessions(includeChildrenAndArchived = true)
            val pending = api.interactions().map { it.sessionId }.toSet()
            all.map { if (it.id in pending) it.copy(pending = true) else it }
        }, { items ->
            if (ticket != generation) return@background
            loading = false
            create.available(true)
            val paths = items.filterNot { it.subagent || it.automation }.mapTo(linkedSetOf()) { it.cwd }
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
                notice("Sign in to continue · Tap to retry")
                status.setOnClickListener { load(true) }
                chatError(error)
            } else {
                notice("Couldn’t refresh sessions · Tap to retry")
                status.setOnClickListener { load(true) }
                handler.postDelayed(refresh, 20000)
            }
        })
    }

    internal fun selectVariant(id: String, model: String) {
        chat?.takeIf { it.sessionId == id }?.selectVariant(model)
    }

    internal fun sessionOptions(item: SessionItem, inChat: Boolean = false) {
        val current = server ?: return
        sessionActions(current, item, inChat) { deleted ->
            if (server !== current) return@sessionActions
            if (deleted) {
                if (chat?.sessionId == item.id) closeChat()
                drafts.remove(item.id)
                failedSends.remove(item.id)
                snippets.remove(item.id)
                sessions = sessions.filterNot { it.id == item.id }
                applyFilter()
                toast("Session deleted")
            } else if (active) {
                chat?.takeIf { it.sessionId == item.id }?.resume()
            }
            invalidateRequests()
            load()
        }
    }

    private fun notice(message: String) {
        status.setOnClickListener(null)
        status.isClickable = false
        status.text = message
        status.visibility = if (message.isEmpty()) View.GONE else View.VISIBLE
    }

    private fun selectFilter(next: SessionFilter) {
        if (filter != next) {
            filteredCollapsed.clear()
            filteredAutomationsCollapsed = false
            filter = next
            applyFilter()
        }
        sessionList.setSelection(0)
    }

    private fun applyFilter() {
        tabs.bind(filter, sessions)
        val archived = filter == SessionFilter.Archived
        archiveFilter.isSelected = archived
        archiveFilter.background = ripple(if (archived) soft else Color.TRANSPARENT, 24)
        archiveFilter.setTextColor(if (archived) accent else muted)
        archiveFilter.compoundDrawablesRelative[0]?.setTint(archiveFilter.currentTextColor)
        updateRows()
    }

    private fun updateRows() {
        val visible = sessionRows(sessions, labels, filter, query.text.toString(), hiddenGroups, workspacePins,
            expandedAgents, expandedRuns, if (unfiltered) automationsExpanded else !filteredAutomationsCollapsed)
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
        space(10)
        addView(action("Refresh sessions", false) { dialog.dismiss(); load(true) }.apply {
            val refreshIcon = getDrawable(R.drawable.ic_refresh)?.mutate()?.apply { setTint(accent) }
            setCompoundDrawablesRelativeWithIntrinsicBounds(refreshIcon, null, null, null)
            compoundDrawablePadding = dp(8)
        })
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
        private val count = label("", 12f, muted, true)
        private val pin = icon(R.drawable.ic_pin).apply {
            setPadding(dp(12), dp(12), dp(12), dp(12))
            isFocusable = false
        }
        private val add = icon(R.drawable.ic_plus, ink).apply {
            setPadding(dp(11), dp(11), dp(11), dp(11))
            background = ripple(Color.TRANSPARENT, 16)
            isFocusable = false
        }

        init {
            orientation = HORIZONTAL
            gravity = Gravity.CENTER_VERTICAL
            addView(arrow, dp(18), dp(18))
            space(6)
            stretch(name)
            space(6)
            addView(count)
            addView(pin, dp(44), dp(44))
            addView(add, dp(44), dp(44))
        }

        fun bind(item: SessionRow.Header) {
            val gap = if (item.collapsed) dp(20) else 0
            val shape = groupSurface(paper, top = true, bottom = item.collapsed)
            background = android.graphics.drawable.InsetDrawable(shape, 0, 0, 0, gap)
            minimumHeight = dp(56) + gap
            setPadding(dp(14), 0, dp(4), gap)
            arrow.rotation = if (item.collapsed) -90f else 0f
            name.text = item.label
            tooltipText = item.cwd.ifBlank { item.label }
            count.text = "%d".format(item.count)
            count.visibility = if (item.collapsed) View.VISIBLE else View.GONE
            val verb = if (item.collapsed) "Expand" else "Collapse"
            val unit = if (item.count == 1) "session" else "sessions"
            contentDescription = "$verb ${item.label}, ${count.text} $unit"
            setOnClickListener { toggleGroup(item) }
            pin.visibility = if (item.automation) View.GONE else View.VISIBLE
            count.setPadding(0, 0, if (item.automation) dp(12) else 0, 0)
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

    private inner class SessionAdapter : BaseAdapter() {
        private var items = emptyList<SessionRow>()
        fun headers() = items.filterIsInstance<SessionRow.Header>()
        fun position(header: SessionRow.Header) = items.indexOfFirst {
            it is SessionRow.Header && it.cwd == header.cwd && it.automation == header.automation
        }.coerceAtLeast(0)

        fun replace(value: List<SessionRow>) {
            if (items == value) return
            // A poll may move a row. Only close its action if its position or
            // identity changed, never for an unchanged background refresh.
            val openId = revealed?.tag
            if (openId != null) {
                val index = items.indexOfFirst { it is SessionRow.Chat && it.session.id == openId }
                if (index < 0 || items[index] != value.getOrNull(index)) revealed?.close()
            }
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
                is SessionRow.Chat -> (convertView as? InboxRow ?: InboxRow(this@MainActivity)).apply {
                    val item = row.session
                    val draft = drafts[item.id]
                    val hint = sending[item.id] ?: if (sendFailed(item.id)) "Not sent · Open to retry" else draftLabel(draft?.getString("draft").orEmpty(),
                        draft?.getStringArrayList("images")?.size ?: 0)
                    val snippet = snippets[item.id]?.takeIf { it.first == item.activityAt }?.second.orEmpty()
                    bind(row, chat?.sessionId == item.id, hint, snippet, items.getOrNull(position + 1) !is SessionRow.Chat,
                        { sessionOptions(item) }, { toggleArchive(item) },
                        { toggleBranch(expandedRuns, item.id) }, { toggleBranch(expandedAgents, item.id) })
                    setOnClickListener { openSession(item) }
                    setOnLongClickListener { if (item.subagent) false else { sessionOptions(item); true } }
                    onReveal = {
                        if (revealed !== this) revealed?.close()
                        revealed = this
                    }
                }
            }
    }
}

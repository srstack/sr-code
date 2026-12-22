package com.srstack.srcode

import android.content.Intent
import android.os.Bundle
import android.view.View
import android.widget.*

class NewSessionActivity : ComposerActivity() {
    private lateinit var server: ServerConfig
    private lateinit var store: ServerStore
    private lateinit var settings: LinearLayout
    private lateinit var prompt: EditText
    private lateinit var create: TextView
    private lateinit var custom: EditText
    private lateinit var approval: Switch
    private lateinit var catalog: ModelCatalog
    private var folders = emptyList<String>()
    private var workspace = ""
    private var backend = ""
    private var model = "default"
    private var effort = ""
    private val choices get() = catalog.models[backend].orEmpty().filter { it.id != "default" }
    private val selected get() = choices.firstOrNull { it.id == model }

    override fun onCreate(state: Bundle?) {
        super.onCreate(state)
        store = ServerStore(this)
        server = store.get(intent.getStringExtra("server_id").orEmpty()) ?: return finish()
        val root = vertical(14, 10)
        root.isFocusableInTouchMode = true
        root.addView(bar("New chat"))
        root.space(12)
        prompt = input("Message your agent…", true).apply {
            minLines = 2
            maxLines = 5
            setText(state?.getString("task"))
        }
        custom = input("Absolute path or ~/project").apply { setText(state?.getString("path")) }
        approval = Switch(this).apply {
            isChecked = state?.getBoolean("auto") ?: true
            contentDescription = "Auto-approve tool calls"
        }
        settings = vertical()
        settings.addView(label("Loading agents…", 15f, muted))
        val task = vertical().apply {
            addView(attachmentRow)
            addView(horizontal().apply {
                background = round(paper, 20, edge)
                setPadding(dp(4), dp(5), dp(6), dp(5))
                addView(pick)
                prompt.background = null
                prompt.setOnFocusChangeListener(null)
                prompt.setPadding(dp(10), dp(10), dp(6), dp(10))
                stretch(prompt)
            })
        }
        val controls = vertical().apply {
            addView(settings)
            space(12)
            addView(horizontal().apply {
                background = round(paper, 16, edge)
                setPadding(dp(16), dp(15), dp(16), dp(15))
                stretch(vertical().apply {
                    addView(label("Auto-approve", 16f, ink, true))
                    space(4)
                    addView(label("Allow commands and file edits without asking.", 13f, muted))
                })
                space(10)
                addView(approval)
                setOnClickListener { approval.toggle() }
            })
            space(16)
        }
        val options = ScrollView(this).apply { addView(controls) }
        val editor = ScrollView(this).apply { addView(task) }
        val content = vertical().apply {
            stretch(options)
            addView(editor)
        }
        root.stretch(content)
        root.addOnLayoutChangeListener { _, left, _, right, _, _, _, _, _ ->
            val wide = right - left - root.paddingLeft - root.paddingRight >= dp(TWO_PANE_DP)
            val direction = if (wide) LinearLayout.HORIZONTAL else LinearLayout.VERTICAL
            if (content.orientation != direction) {
                content.orientation = direction
                options.layoutParams = if (wide) LinearLayout.LayoutParams(0, MATCH, 1f)
                    else LinearLayout.LayoutParams(MATCH, 0, 1f)
                editor.layoutParams = if (wide) LinearLayout.LayoutParams(0, MATCH, 1f)
                    else LinearLayout.LayoutParams(MATCH, WRAP)
                controls.setPaddingRelative(0, 0, if (wide) dp(10) else 0, 0)
                task.setPaddingRelative(if (wide) dp(10) else 0, 0, 0, 0)
                prompt.maxLines = if (wide) 12 else 5
                prompt.minLines = if (wide) 8 else 2
            }
        }
        root.space(10)
        create = action("Send message") { submit() }
        create.available(false)
        root.addView(create)
        showScreen(root)
        load(state)
    }

    private fun load(state: Bundle?) {
        val api = ApiClient(server)
        background({ api.models() to api.sessions() }, { (data, sessions) ->
            catalog = data
            val pins = store.workspacePins(server.id).withIndex().associate { it.value to it.index }
            folders = sessions.filterNot { it.automation }.sortedWith(recentSessions).map { it.cwd }.filter { it.isNotBlank() }
                .distinct().sortedBy { pins[it] ?: Int.MAX_VALUE }
            workspace = state?.getString("workspace") ?: intent.getStringExtra("workspace")
                ?: folders.firstOrNull().orEmpty()
            if (data.backends.isEmpty()) {
                settings.removeAllViews()
                settings.addView(label("No agents available on this server.", 15f, muted))
                return@background
            }
            val recent = getPreferences(MODE_PRIVATE).getString(server.id, null)
            backend = (state?.getString("backend") ?: recent)?.takeIf { it in data.backends } ?: data.backends.first()
            model = state?.getString("model")?.takeIf { id -> choices.any { it.id == id } } ?: defaultModel()
            effort = state?.getString("effort")?.takeIf { it in selected?.efforts.orEmpty() }.orEmpty()
            render()
            create.available(true)
        }, { error ->
            settings.removeAllViews()
            settings.addView(action("Retry loading agents", false) { load(state) })
            handleApiError(error, server, store) { load(state) }
        })
    }

    private fun defaultModel(): String {
        val id = catalog.defaults[backend]
        return choices.find { it.id == id }?.id ?: if (backend == "codex") choices.firstOrNull()?.id ?: "default" else "default"
    }

    private fun row(title: String, value: String, agent: Boolean = false, click: () -> Unit) {
        settings.addView(horizontal().apply {
            background = ripple(paper, 14, edge)
            setPadding(dp(15), dp(13), dp(14), dp(13))
            if (agent) {
                addView(agentIcon(backend), dp(34), dp(34))
                space(12)
            }
            stretch(vertical().apply {
                addView(label(title, 13f, muted))
                space(3)
                addView(label(value, 16f, ink, true).apply {
                    if (title == "Workspace") {
                        single()
                        ellipsize = android.text.TextUtils.TruncateAt.START
                    }
                })
            })
            space(6)
            addView(icon(R.drawable.ic_next), dp(17), dp(17))
            setOnClickListener { click() }
        })
        settings.space(8)
    }

    private fun render() {
        settings.removeAllViews()
        prompt.hint = "Message ${agentDisplayName(backend)}"
        row("Workspace", workspace.ifBlank { "Custom path" }) {
            choose("Workspace", folders.map { it to it } + ("" to "Custom path…"), workspace) { workspace = it }
        }
        if (workspace.isEmpty()) {
            settings.addView(custom)
            settings.space(8)
        }
        row("Agent", agentDisplayName(backend), true) {
            choose("Agent", catalog.backends.map { it to agentDisplayName(it) }, backend, true) {
                if (backend != it) {
                    backend = it
                    model = defaultModel()
                    effort = ""
                }
            }
        }
        val planners = choices.mapNotNull { opt -> opt.planner(backend)?.let { opt.id to it } }
        val planner = selected?.planner(backend)
        row("Model", if (planner != null) "Orchestrator" else selected?.label ?: "Agent default") {
            val options = mutableListOf("default" to "Agent default")
            choices.forEach { opt ->
                if (opt.planner(backend) == null) options.add(opt.id to opt.label)
                else if (opt.id == planners.first().first) options.add(opt.id to "Orchestrator")
            }
            choose("Model", options, if (planner == null) model else planners.first().first) {
                model = it
                effort = ""
            }
        }
        if (planner != null) row("Planner", planner) {
            choose("Planner", planners, model) { model = it; effort = "" }
        }
        val levels = selected?.efforts.orEmpty()
        if (levels.isNotEmpty()) {
            val auto = selected?.defaultEffort?.takeIf { it.isNotBlank() }?.let { "Auto ($it)" } ?: "Auto"
            row("Reasoning", effort.ifBlank { auto }) {
                choose("Reasoning", listOf("" to auto) + levels.map { it to it }, effort) { effort = it }
            }
        }
    }

    private fun choose(title: String, items: List<Pair<String, String>>, current: String,
                       agents: Boolean = false, select: (String) -> Unit) {
        sheet(title) { dialog ->
            val list = vertical()
            fun filter(text: String) {
                list.removeAllViews()
                items.filter { it.first.contains(text, true) || it.second.contains(text, true) || it.first.isEmpty() }
                    .forEach { (id, name) ->
                        list.addView(horizontal().apply {
                            background = ripple(if (id == current) soft else paper)
                            minimumHeight = dp(52)
                            setPadding(dp(12), dp(10), dp(12), dp(10))
                            if (agents) {
                                addView(agentIcon(id), dp(32), dp(32))
                                space(12)
                            }
                            stretch(label(name, 16f, if (id == current) accent else ink, true))
                            if (id == current) addView(icon(R.drawable.ic_check, accent), dp(20), dp(20))
                            setOnClickListener { select(id); dialog.dismiss(); render() }
                        })
                    }
                if (list.childCount == 0) list.addView(label("No matches", 15f, muted))
            }
            if (items.size > 5 || title == "Workspace") {
                addView(searchBox("Search ${title.lowercase()}", ::filter))
                space(10)
            }
            addView(list)
            filter("")
        }
    }

    private fun submit() {
        val cwd = workspace.ifEmpty { custom.text.toString().trim() }
        val task = prompt.text.toString().trim()
        if (cwd.isBlank()) { custom.error = "Workspace is required"; return }
        val images = attachments
        if (task.isBlank() && images.isEmpty()) { prompt.error = "First task is required"; return }
        create.available(false)
        val createLabel = create.text
        create.text = when (images.size) {
            0 -> "Creating session…"
            1 -> "Uploading image…"
            else -> "Uploading ${images.size} images…"
        }
        val agent = backend
        val auto = approval.isChecked
        val modelId = if (effort.isEmpty()) model else "$model#$effort"
        background({ ApiClient(server).createSession(cwd, task, agent, modelId, auto, images) }, { id ->
            getPreferences(MODE_PRIVATE).edit().putString(server.id, agent).apply()
            setResult(RESULT_OK, Intent().putExtra("server_id", server.id)
                .putExtra("workspace", cwd).putExtra("session_id", id).putExtra("title", task.take(80)).putExtra("backend", agent))
            finish()
        }, { error ->
            create.text = createLabel
            create.available(true)
            handleApiError(error, server, store) { submit() }
        })
    }

    override fun onSaveInstanceState(out: Bundle) {
        super.onSaveInstanceState(out)
        out.putString("task", prompt.text.toString())
        out.putString("path", custom.text.toString())
        out.putBoolean("auto", approval.isChecked)
        if (backend.isEmpty()) return
        out.putString("workspace", workspace)
        out.putString("backend", backend)
        out.putString("model", model)
        out.putString("effort", effort)
    }
}
